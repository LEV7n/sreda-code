package draft

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
)

type Host struct{ peer *Peer }

func (h *Host) Call(ctx context.Context, c Contract, data any) (json.RawMessage, error) {
	var out json.RawMessage
	err := h.peer.Call(ctx, "host.capability", Invocation{c, Encode(data)}, &out)
	return out, err
}
func (h *Host) Command(ctx context.Context, c Contract, data any) (json.RawMessage, error) {
	var out json.RawMessage
	err := h.peer.Call(ctx, "host.command", Invocation{c, Encode(data)}, &out)
	return out, err
}
func (h *Host) Snapshot(ctx context.Context) (Snapshot, error) {
	var out Snapshot
	err := h.peer.Call(ctx, "host.capability", Invocation{Contract: Diagnostics}, &out)
	return out, err
}
func (h *Host) Subscribe(ctx context.Context, topic Contract) (Subscription, error) {
	var out Subscription
	err := h.peer.Call(ctx, "host.subscribe", topic, &out)
	return out, err
}
func (h *Host) Poll(ctx context.Context, s Subscription) ([]Event, error) {
	var out []Event
	err := h.peer.Call(ctx, "host.poll", s, &out)
	return out, err
}
func (h *Host) Publish(ctx context.Context, topic Contract, data any) error {
	return h.peer.Call(ctx, "host.publish", Event{Topic: topic, Data: Encode(data)}, nil)
}
func (h *Host) TempFile(ctx context.Context) (TempResource, error) {
	var out TempResource
	err := h.peer.Call(ctx, "host.tempfile", nil, &out)
	return out, err
}
func (h *Host) Release(ctx context.Context, id uint64) error {
	return h.peer.Call(ctx, "host.release", Subscription{ID: id}, nil)
}

type Function func(context.Context, json.RawMessage) (any, error)
type Module struct {
	Manifest     Manifest
	Attach       func(context.Context, *Host, json.RawMessage) error
	Detach       func(context.Context) error
	Commands     map[Contract]Function
	Capabilities map[Contract]Function
}

// Serve runs a module on inherited private fd 3. Stdout is never an RPC transport.
func Serve(m Module) error {
	if err := m.Manifest.Validate(); err != nil {
		return err
	}
	file := os.NewFile(3, "sreda-rpc")
	if file == nil {
		return errors.New("missing RPC fd")
	}
	conn, err := net.FileConn(file)
	file.Close()
	if err != nil {
		return err
	}
	var mu sync.Mutex
	state := "new"
	host := &Host{}
	handler := func(ctx context.Context, method string, data json.RawMessage) (any, error) {
		switch method {
		case "module.describe":
			return m.Manifest, nil
		case "module.attach":
			mu.Lock()
			defer mu.Unlock()
			if state != "new" {
				return nil, errors.New("already attached")
			}
			state = "attaching"
			if m.Attach != nil {
				if err := m.Attach(ctx, host, data); err != nil {
					return nil, err
				}
			}
			state = "active"
			return nil, nil
		case "module.detach":
			mu.Lock()
			defer mu.Unlock()
			if state == "detached" {
				return nil, nil
			}
			state = "detached"
			if m.Detach != nil {
				return nil, m.Detach(ctx)
			}
			return nil, nil
		case "module.command", "module.capability":
			mu.Lock()
			active := state == "active"
			mu.Unlock()
			if !active {
				return nil, errors.New("module inactive")
			}
			var in Invocation
			if err := json.Unmarshal(data, &in); err != nil {
				return nil, err
			}
			functions := m.Commands
			if method == "module.capability" {
				functions = m.Capabilities
			}
			fn := functions[in.Contract]
			if fn == nil {
				return nil, errors.New("unknown contract")
			}
			return fn(ctx, in.Data)
		default:
			return nil, errors.New("unknown module method")
		}
	}
	p := NewPeer(conn, handler)
	host.peer = p
	p.Start()
	<-p.Done()
	p.Wait()
	return nil
}
