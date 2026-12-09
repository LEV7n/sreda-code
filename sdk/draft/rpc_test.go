package draft

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func peers(t *testing.T, handler Handler) (*Peer, *Peer) {
	t.Helper()
	a, b := net.Pipe()
	client := NewPeer(a, func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New("unexpected callback")
	})
	server := NewPeer(b, handler)
	client.Start()
	server.Start()
	t.Cleanup(func() { client.Close(); server.Close(); client.Wait(); server.Wait() })
	return client, server
}
func TestRPCMultiplexingAndPanic(t *testing.T) {
	client, _ := peers(t, func(_ context.Context, method string, data json.RawMessage) (any, error) {
		if method == "panic" {
			panic("bad module")
		}
		return data, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var got int
			if err := client.Call(context.Background(), "echo", i, &got); err != nil || got != i {
				t.Errorf("echo %d: %d %v", i, got, err)
			}
		}(i)
	}
	wg.Wait()
	if err := client.Call(context.Background(), "panic", nil, nil); err == nil {
		t.Fatal("panic hidden")
	}
	var got string
	if err := client.Call(context.Background(), "echo", "alive", &got); err != nil || got != "alive" {
		t.Fatal(err)
	}
}
func TestRPCCancellationAndClose(t *testing.T) {
	client, server := peers(t, func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := client.Call(ctx, "block", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- client.Call(context.Background(), "block", nil, nil) }()
	server.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed call succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("pending call leaked")
	}
}
func TestRPCMalformedFrameAndBounds(t *testing.T) {
	for _, input := range []string{"not-json\n", "{\"id\":0}\n", strings.Repeat("x", maxFrame+2) + "\n"} {
		a, b := net.Pipe()
		p := NewPeer(a, func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
		p.Start()
		sent := make(chan struct{})
		go func() { b.Write([]byte(input)); b.Close(); close(sent) }()
		select {
		case <-p.Done():
		case <-time.After(time.Second):
			t.Fatal("malformed peer not closed")
		}
		p.Close()
		p.Wait()
		<-sent
	}
	client, _ := peers(t, func(context.Context, string, json.RawMessage) (any, error) {
		return strings.Repeat("x", MaxPayload+1), nil
	})
	if err := client.Call(context.Background(), "big", strings.Repeat("x", MaxPayload+1), nil); err == nil {
		t.Fatal("oversized call accepted")
	}
	if err := client.Call(context.Background(), "big", nil, nil); err == nil {
		t.Fatal("oversized response accepted")
	}
}
func TestRPCGoldenEnvelope(t *testing.T) {
	a, b := net.Pipe()
	client := NewPeer(a, func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	client.Start()
	done := make(chan error, 1)
	go func() {
		defer b.Close()
		raw, err := bufio.NewReader(b).ReadString('\n')
		if err != nil {
			done <- err
			return
		}
		if raw != "{\"id\":1,\"method\":\"module.describe\",\"data\":null}\n" {
			done <- errors.New("draft/0 envelope changed: " + raw)
			return
		}
		_, err = b.Write([]byte("{\"id\":1,\"reply\":true,\"data\":\"legacy-response\",\"future_field\":true}\n"))
		done <- err
	}()
	var out string
	err := client.Call(context.Background(), "module.describe", nil, &out)
	// The connection may close immediately after its final response. A reply received
	// before EOF must still be delivered rather than replaced by the close error.
	if err != nil || out != "legacy-response" {
		t.Fatalf("%q %v", out, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	client.Close()
	client.Wait()
}
