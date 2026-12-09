package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/LEV7n/sreda-code/sdk/draft"
)

func (r *Runtime) host(ctx context.Context, s *session, method string, data json.RawMessage) (any, error) {
	// The session, not a caller-supplied ID, determines the owner of every RPC resource.
	r.mu.Lock()
	e := r.entries[s.id]
	allowed := r.sessions[s.id] == s && (e.status.State == "active" || e.status.State == "attaching")
	r.mu.Unlock()
	if !allowed {
		return nil, errors.New("module unavailable")
	}
	require := func(c draft.Contract) error {
		for _, v := range e.spec.Manifest.Requires {
			if v == c {
				return nil
			}
		}
		return fmt.Errorf("undeclared requirement %s", c)
	}
	switch method {
	case "host.capability", "host.command":
		var in draft.Invocation
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, err
		}
		if method == "host.command" {
			if err := require(draft.Commands); err != nil {
				return nil, err
			}
			return r.Command(ctx, in.Contract, in.Data)
		}
		if err := require(in.Contract); err != nil {
			return nil, err
		}
		if in.Contract == draft.Paths {
			return r.paths.Module(s.id)
		}
		if in.Contract == draft.Configuration {
			var request draft.ConfigRequest
			if err := json.Unmarshal(in.Data, &request); err != nil {
				return nil, err
			}
			return r.config.Module(ctx, s.id, request)
		}
		return r.Capability(ctx, in.Contract, in.Data)
	case "host.subscribe", "host.poll", "host.publish":
		if err := require(draft.Events); err != nil {
			return nil, err
		}
	case "host.tempfile", "host.release":
		if err := require(draft.Resources); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unknown host method")
	}
	// Check state again under the mutation lock to exclude detach/EOF races.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[s.id] != s || (e.status.State != "active" && e.status.State != "attaching") {
		return nil, errors.New("module detaching")
	}
	switch method {
	case "host.subscribe":
		var topic draft.Contract
		if err := json.Unmarshal(data, &topic); err != nil {
			return nil, err
		}
		if err := topic.Validate(); err != nil {
			return nil, err
		}
		if len(r.subscriptions) >= 128 {
			return nil, errors.New("subscription limit")
		}
		r.next++
		r.subscriptions[r.next] = &subscription{owner: s.id, topic: topic}
		return draft.Subscription{ID: r.next}, nil
	case "host.poll":
		var in draft.Subscription
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, err
		}
		sub := r.subscriptions[in.ID]
		if sub == nil || sub.owner != s.id {
			return nil, errors.New("subscription not owned")
		}
		n := len(sub.queue)
		if n > 8 {
			n = 8
		}
		out := append([]draft.Event{}, sub.queue[:n]...)
		copy(sub.queue, sub.queue[n:])
		clear(sub.queue[len(sub.queue)-n:])
		sub.queue = sub.queue[:len(sub.queue)-n]
		return out, nil
	case "host.publish":
		if e.status.State != "active" {
			return nil, errors.New("events require active publisher")
		}
		var event draft.Event
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return nil, r.publishLocked(event.Topic, event.Data)
	case "host.tempfile":
		if len(r.resources) >= 128 {
			return nil, errors.New("resource limit")
		}
		f, err := os.CreateTemp(r.dir, "module-*")
		if err != nil {
			return nil, err
		}
		r.next++
		r.resources[r.next] = &resource{owner: s.id, path: f.Name(), file: f}
		return draft.TempResource{ID: r.next, Path: f.Name()}, nil
	case "host.release":
		var in draft.Subscription
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, err
		}
		res := r.resources[in.ID]
		if res == nil {
			return nil, nil
		}
		if res.owner != s.id {
			return nil, errors.New("resource not owned")
		}
		err := closeResource(res)
		if err == nil {
			delete(r.resources, in.ID)
		}
		return nil, err
	}
	return nil, errors.New("unknown host method")
}
func (r *Runtime) Command(ctx context.Context, c draft.Contract, data json.RawMessage) (json.RawMessage, error) {
	return r.invoke(ctx, c, data, false)
}
func (r *Runtime) Capability(ctx context.Context, c draft.Contract, data json.RawMessage) (json.RawMessage, error) {
	if c == draft.Diagnostics {
		return draft.Encode(r.Snapshot()), nil
	}
	if isBuiltin(c) {
		return nil, errors.New("builtin uses dedicated host methods")
	}
	return r.invoke(ctx, c, data, true)
}
func (r *Runtime) invoke(ctx context.Context, c draft.Contract, data json.RawMessage, capability bool) (json.RawMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if len(data) > draft.MaxPayload {
		return nil, errors.New("payload too large")
	}
	r.mu.Lock()
	registry := r.commands
	method := "module.command"
	if capability {
		registry = r.capabilities
		method = "module.capability"
	}
	id := registry[c]
	s := r.sessions[id]
	if s == nil || r.entries[id].status.State != "active" {
		r.mu.Unlock()
		return nil, fmt.Errorf("unavailable contract %s", c)
	}
	if s.inflight == 0 {
		s.idle = make(chan struct{})
	}
	s.inflight++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		s.inflight--
		if s.inflight == 0 {
			close(s.idle)
		}
		r.mu.Unlock()
	}()
	callCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var out json.RawMessage
	err := s.peer.Call(callCtx, method, draft.Invocation{Contract: c, Data: data}, &out)
	return out, err
}
func (r *Runtime) Publish(topic draft.Contract, data json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("runtime closed")
	}
	return r.publishLocked(topic, data)
}
func (r *Runtime) publishLocked(topic draft.Contract, data json.RawMessage) error {
	if err := topic.Validate(); err != nil {
		return err
	}
	if len(data) > 4096 || len(data) > 0 && !json.Valid(data) {
		return errors.New("invalid event payload (maximum 4096 bytes)")
	}
	r.sequence++
	for _, sub := range r.subscriptions {
		if sub.topic != topic || r.entries[sub.owner].status.State != "active" {
			continue
		}
		if len(sub.queue) == draft.QueueSize {
			copy(sub.queue, sub.queue[1:])
			sub.queue = sub.queue[:len(sub.queue)-1]
			r.dropped++
		}
		sub.queue = append(sub.queue, draft.Event{Topic: topic, Sequence: r.sequence, Data: append(json.RawMessage(nil), data...)})
	}
	return nil
}
func (r *Runtime) Snapshot() draft.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := draft.Snapshot{Modules: []draft.ModuleStatus{}, Resources: map[string]map[string]int{}, Commands: len(r.commands), Capabilities: len(r.capabilities), Subscriptions: len(r.subscriptions), DroppedEvents: r.dropped}
	add := func(id, kind string) {
		if out.Resources[id] == nil {
			out.Resources[id] = map[string]int{}
		}
		out.Resources[id][kind]++
	}
	for _, e := range r.entries {
		out.Modules = append(out.Modules, e.status)
	}
	sort.Slice(out.Modules, func(i, j int) bool { return out.Modules[i].ID < out.Modules[j].ID })
	for id, s := range r.sessions {
		out.Processes++
		out.Connections++
		out.Inflight += s.inflight
		add(id, "process")
		add(id, "rpc")
	}
	for _, id := range r.commands {
		add(id, "command")
	}
	for _, id := range r.capabilities {
		add(id, "capability")
	}
	for _, sub := range r.subscriptions {
		add(sub.owner, "subscription")
	}
	for _, res := range r.resources {
		add(res.owner, "tempfile")
	}
	return out
}
