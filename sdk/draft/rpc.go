package draft

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const maxFrame = 1 << 20
const maxConcurrent = 32

type message struct {
	ID     uint64          `json:"id"`
	Reply  bool            `json:"reply,omitempty"`
	Method string          `json:"method,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"`
}
type Handler func(context.Context, string, json.RawMessage) (any, error)

// Peer is a bounded, bidirectional JSON RPC connection. Call Start once after setup.
type Peer struct {
	conn     net.Conn
	handler  Handler
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	readDone chan struct{}
	once     sync.Once
	start    sync.Once
	writeMu  sync.Mutex
	mu       sync.Mutex
	pending  map[uint64]chan message
	next     atomic.Uint64
	slots    chan struct{}
	workers  sync.WaitGroup
}

func NewPeer(conn net.Conn, handler Handler) *Peer {
	ctx, cancel := context.WithCancel(context.Background())
	return &Peer{conn: conn, handler: handler, ctx: ctx, cancel: cancel, done: make(chan struct{}), readDone: make(chan struct{}), pending: map[uint64]chan message{}, slots: make(chan struct{}, maxConcurrent)}
}
func (p *Peer) Start()                { p.start.Do(func() { go p.read() }) }
func (p *Peer) Done() <-chan struct{} { return p.done }
func (p *Peer) Close() error {
	p.once.Do(func() { p.cancel(); close(p.done); p.conn.Close() })
	return nil
}

// Wait waits for the reader and handlers. Handlers must honor their context.
func (p *Peer) Wait() { <-p.readDone; p.workers.Wait() }
func (p *Peer) send(m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errors.New("RPC frame too large")
	}
	b = append(b, '\n')
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-p.done:
		return errors.New("RPC closed")
	default:
	}
	if err = p.conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	for len(b) > 0 {
		n, e := p.conn.Write(b)
		if e != nil {
			p.Close()
			return e
		}
		b = b[n:]
	}
	return nil
}
func (p *Peer) Call(ctx context.Context, method string, in, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if len(b) > MaxPayload {
		return errors.New("RPC payload too large")
	}
	id := p.next.Add(1)
	ch := make(chan message, 1)
	p.mu.Lock()
	if len(p.pending) >= maxConcurrent {
		p.mu.Unlock()
		return errors.New("RPC overloaded")
	}
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	if err = p.send(message{ID: id, Method: method, Data: b}); err != nil {
		return err
	}
	var reply message
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		// The reader delivers a final response before publishing EOF.
		select {
		case reply = <-ch:
		default:
			return errors.New("RPC closed")
		}
	case reply = <-ch:
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if out != nil {
		return json.Unmarshal(reply.Data, out)
	}
	return nil
}
func (p *Peer) read() {
	defer close(p.readDone)
	defer p.Close()
	scanner := bufio.NewScanner(p.conn)
	scanner.Buffer(make([]byte, 4096), maxFrame+1)
	for scanner.Scan() {
		var m message
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil || m.ID == 0 {
			return
		}
		if m.Reply {
			p.mu.Lock()
			ch := p.pending[m.ID]
			p.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
			continue
		}
		if len(m.Data) > MaxPayload {
			if p.send(message{ID: m.ID, Reply: true, Error: "RPC payload too large"}) != nil {
				return
			}
			continue
		}
		select {
		case p.slots <- struct{}{}:
			p.workers.Add(1)
			go func(m message) {
				defer p.workers.Done()
				defer func() { <-p.slots }()
				result, err := p.handle(m)
				reply := message{ID: m.ID, Reply: true}
				if err != nil {
					reply.Error = err.Error()
				} else {
					reply.Data, err = json.Marshal(result)
					if err != nil {
						reply.Error = err.Error()
					}
					if len(reply.Data) > MaxPayload {
						reply.Data = nil
						reply.Error = "RPC result too large"
					}
				}
				if len(reply.Error) > 1024 {
					reply.Error = reply.Error[:1024]
				}
				if p.send(reply) != nil {
					p.Close()
				}
			}(m)
		default:
			if p.send(message{ID: m.ID, Reply: true, Error: "RPC overloaded"}) != nil {
				return
			}
		}
	}
}
func (p *Peer) handle(m message) (out any, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("RPC handler panic: %v", v)
		}
	}()
	return p.handler(p.ctx, m.Method, m.Data)
}
