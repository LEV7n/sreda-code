// Package compat contains a frozen experimental draft/0 wire consumer.
// This fixture intentionally does not import the current SDK.
package compat

import (
	"bufio"
	"encoding/json"
	"net"
)

const Manifest = `{"schema":"sreda.module.draft/0","protocol":"sreda.rpc.draft/0","id":"legacy","version":"0.0.0-dev","commands":[{"name":"legacy.ping","version":"draft/0"}]}`

// ServeLegacy speaks the original JSON envelope independently of current SDK types.
func ServeLegacy(conn net.Conn) error {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return err
		}
		result := json.RawMessage(`null`)
		errText := ""
		switch req.Method {
		case "module.describe":
			result = json.RawMessage(Manifest)
		case "module.attach", "module.detach":
		case "module.command":
			result = json.RawMessage(`"legacy draft/0"`)
		default:
			errText = "unsupported legacy method"
		}
		reply := struct {
			ID    uint64          `json:"id"`
			Reply bool            `json:"reply"`
			Data  json.RawMessage `json:"data"`
			Error string          `json:"error,omitempty"`
		}{req.ID, true, result, errText}
		if err := json.NewEncoder(conn).Encode(reply); err != nil {
			return err
		}
	}
	return scanner.Err()
}
