// Package testkit contains ordinary out-of-process modules using only the draft SDK.
package testkit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/LEV7n/sreda-code/sdk/draft"
)

var HelloTopic = draft.Contract{Name: "hello.greeting", Version: draft.Version}
var HelloCommand = draft.Contract{Name: "hello.say", Version: draft.Version}
var ResourceCommand = draft.Contract{Name: "resource-monitor.snapshot", Version: draft.Version}
var EventCommand = draft.Contract{Name: "event-monitor.poll", Version: draft.Version}

func Manifests() []draft.Manifest {
	return []draft.Manifest{
		{Schema: draft.Schema, Protocol: draft.Protocol, ID: "hello", Version: "0.0.0-dev", Requires: []draft.Contract{draft.Events, draft.Resources}, Commands: []draft.Contract{HelloCommand}},
		{Schema: draft.Schema, Protocol: draft.Protocol, ID: "resource-monitor", Version: "0.0.0-dev", Requires: []draft.Contract{draft.Diagnostics}, Commands: []draft.Contract{ResourceCommand}},
		{Schema: draft.Schema, Protocol: draft.Protocol, ID: "event-monitor", Version: "0.0.0-dev", Requires: []draft.Contract{draft.Events}, Commands: []draft.Contract{EventCommand}},
	}
}
func Build(id string) (draft.Module, error) {
	var manifest draft.Manifest
	for _, m := range Manifests() {
		if m.ID == id {
			manifest = m
		}
	}
	if manifest.ID == "" {
		return draft.Module{}, fmt.Errorf("unknown module %s", id)
	}
	var host *draft.Host
	var sub draft.Subscription
	m := draft.Module{Manifest: manifest, Commands: map[draft.Contract]draft.Function{}}
	m.Attach = func(ctx context.Context, h *draft.Host, _ json.RawMessage) error {
		host = h
		switch id {
		case "hello":
			_, err := h.TempFile(ctx)
			return err
		case "event-monitor":
			var err error
			sub, err = h.Subscribe(ctx, HelloTopic)
			return err
		}
		return nil
	}
	switch id {
	case "hello":
		m.Commands[HelloCommand] = func(ctx context.Context, _ json.RawMessage) (any, error) {
			const text = "Hello World from Sreda Code"
			return text, host.Publish(ctx, HelloTopic, text)
		}
	case "resource-monitor":
		m.Commands[ResourceCommand] = func(ctx context.Context, _ json.RawMessage) (any, error) { return host.Snapshot(ctx) }
	case "event-monitor":
		m.Commands[EventCommand] = func(ctx context.Context, _ json.RawMessage) (any, error) { return host.Poll(ctx, sub) }
	}
	return m, nil
}
