package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LEV7n/sreda-code/internal/kernel"
	"github.com/LEV7n/sreda-code/internal/systempaths"
	"github.com/LEV7n/sreda-code/sdk/draft"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	if handled, err := systemCommand(os.Args[1:], os.Stdout); handled {
		return err
	}
	roots, err := systempaths.Resolve()
	if err != nil {
		return err
	}
	timeout, err := coreSettings(roots)
	if err != nil {
		return err
	}
	profile := flag.String("profile", "profiles/minimal.json", "local module profile")
	script := flag.String("script", "", "CLI script (otherwise stdin)")
	flag.Parse()
	p, err := kernel.ReadProfile(*profile)
	if err != nil {
		return err
	}
	r, err := kernel.NewWithPaths(time.Duration(timeout)*time.Millisecond, roots)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for _, s := range p.Modules {
		if err = r.Register(s); err != nil {
			r.Close()
			return err
		}
	}
	var input io.ReadCloser = os.Stdin
	if *script != "" {
		input, err = os.Open(*script)
		if err != nil {
			r.Close()
			return err
		}
		defer input.Close()
	}
	// Closing a blocking stdin/file on signal lets the scanner stop; stdout is JSON lines.
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			input.Close()
		case <-finished:
		}
	}()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), draft.MaxPayload)
	var commandErrs []error
	for scanner.Scan() {
		if ctx.Err() != nil {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line == "quit" {
			break
		}
		value, err := execute(ctx, r, line)
		record := map[string]any{"command": line, "result": value}
		if err != nil {
			record["error"] = err.Error()
			commandErrs = append(commandErrs, err)
		}
		if e := json.NewEncoder(os.Stdout).Encode(record); e != nil {
			commandErrs = append(commandErrs, e)
			break
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		commandErrs = append(commandErrs, err)
	}
	commandErrs = append(commandErrs, r.Close())
	return errors.Join(commandErrs...)
}
func execute(ctx context.Context, r *kernel.Runtime, line string) (any, error) {
	fields := strings.SplitN(line, " ", 4)
	switch fields[0] {
	case "list", "resources":
		if len(fields) != 1 {
			return nil, errors.New("usage: list | resources")
		}
		return r.Snapshot(), nil
	case "attach", "detach":
		if len(fields) != 2 {
			return nil, errors.New("usage: attach|detach MODULE")
		}
		if fields[0] == "attach" {
			return nil, r.Attach(ctx, fields[1])
		}
		return nil, r.Detach(ctx, fields[1])
	case "call", "capability", "publish":
		if len(fields) < 3 {
			return nil, errors.New("usage: call|capability|publish NAME VERSION [JSON]")
		}
		data := json.RawMessage(`null`)
		if len(fields) == 4 {
			data = json.RawMessage(fields[3])
		}
		if !json.Valid(data) {
			return nil, errors.New("invalid JSON")
		}
		c := draft.Contract{Name: fields[1], Version: fields[2]}
		if fields[0] == "call" {
			return r.Command(ctx, c, data)
		}
		if fields[0] == "capability" {
			return r.Capability(ctx, c, data)
		}
		return nil, r.Publish(c, data)
	default:
		return nil, errors.New("commands: list, resources, attach, detach, call, capability, publish, quit")
	}
}
