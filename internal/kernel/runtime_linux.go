//go:build linux

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/LEV7n/sreda-code/internal/config"
	"github.com/LEV7n/sreda-code/internal/systempaths"
	"github.com/LEV7n/sreda-code/sdk/draft"
)

type entry struct {
	spec   Spec
	status draft.ModuleStatus
}
type session struct {
	id       string
	cmd      *exec.Cmd
	peer     *draft.Peer
	exited   chan struct{}
	waitErr  error // written before exited closes
	deps     []string
	inflight int // protected by Runtime.mu
	idle     chan struct{}
}
type subscription struct {
	owner string
	topic draft.Contract
	queue []draft.Event
}
type resource struct {
	owner string
	path  string
	file  *os.File
}
type Runtime struct {
	paths         systempaths.Roots
	config        *config.Store
	closeOnce     sync.Once
	closeErr      error
	op            sync.Mutex
	mu            sync.Mutex
	entries       map[string]*entry
	sessions      map[string]*session
	capabilities  map[draft.Contract]string
	commands      map[draft.Contract]string
	subscriptions map[uint64]*subscription
	resources     map[uint64]*resource
	next          uint64
	sequence      uint64
	dropped       uint64
	dir           string
	timeout       time.Duration
	closed        bool
	watchers      sync.WaitGroup
}

func New(timeout time.Duration) (*Runtime, error) {
	roots, err := systempaths.Resolve()
	if err != nil {
		return nil, err
	}
	return NewWithPaths(timeout, roots)
}
func NewWithPaths(timeout time.Duration, roots systempaths.Roots) (*Runtime, error) {
	if err := roots.Validate(); err != nil {
		return nil, err
	}
	store, err := config.NewStore(roots.Config)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	dir, err := os.MkdirTemp("", "sreda-runtime-")
	if err != nil {
		return nil, err
	}
	return &Runtime{paths: roots, config: store, entries: map[string]*entry{}, sessions: map[string]*session{}, capabilities: map[draft.Contract]string{}, commands: map[draft.Contract]string{}, subscriptions: map[uint64]*subscription{}, resources: map[uint64]*resource{}, dir: dir, timeout: timeout}, nil
}
func (r *Runtime) Attach(ctx context.Context, id string) error {
	r.op.Lock()
	defer r.op.Unlock()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return errors.New("runtime closed")
	}
	order, deps, err := r.plan(id)
	if err != nil {
		return err
	}
	var added []string
	for _, next := range order {
		r.mu.Lock()
		s := r.sessions[next]
		r.mu.Unlock()
		if s != nil {
			continue
		}
		if err = r.start(ctx, next, deps[next]); err != nil {
			var cleanup []error
			for i := len(added) - 1; i >= 0; i-- {
				cleanup = append(cleanup, r.stop(added[i], false, "attach rollback"))
			}
			return errors.Join(append([]error{fmt.Errorf("attach %s: %w", next, err)}, cleanup...)...)
		}
		added = append(added, next)
	}
	return nil
}
func (r *Runtime) start(ctx context.Context, id string, deps []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	e := r.entries[id]
	e.status = draft.ModuleStatus{ID: id, State: "attaching"}
	r.mu.Unlock()
	fail := func(err error) error {
		r.mu.Lock()
		e.status = draft.ModuleStatus{ID: id, State: "failed", Error: err.Error()}
		r.mu.Unlock()
		return err
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	parent := os.NewFile(uintptr(pair[0]), "sreda-parent")
	child := os.NewFile(uintptr(pair[1]), "sreda-child")
	conn, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return fail(err)
	}
	cmd := exec.Command(e.spec.Executable, e.spec.Args...)
	cmd.ExtraFiles = []*os.File{child}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	// Child output is deliberately discarded; it cannot corrupt RPC or block on a log pipe.
	if err = cmd.Start(); err != nil {
		conn.Close()
		child.Close()
		return fail(err)
	}
	child.Close()
	idle := make(chan struct{})
	close(idle)
	s := &session{id: id, cmd: cmd, exited: make(chan struct{}), deps: deps, idle: idle}
	s.peer = draft.NewPeer(conn, func(ctx context.Context, method string, data json.RawMessage) (any, error) {
		return r.host(ctx, s, method, data)
	})
	r.mu.Lock()
	r.sessions[id] = s
	e.status.PID = cmd.Process.Pid
	r.mu.Unlock()
	s.peer.Start()
	r.watchers.Add(1)
	go func() {
		defer r.watchers.Done()
		s.waitErr = cmd.Wait()
		// Also terminate descendants that retained this module's process group.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		close(s.exited)
		s.peer.Close()
		r.op.Lock()
		defer r.op.Unlock()
		r.mu.Lock()
		current := r.sessions[id] == s
		r.mu.Unlock()
		if current {
			reason := "module exited unexpectedly"
			if s.waitErr != nil {
				reason += ": " + s.waitErr.Error()
			}
			r.detachTree(id, true, reason, map[string]bool{})
		}
	}()
	// EOF without process exit (e.g. module closes its RPC descriptor) is a crash too.
	r.watchers.Add(1)
	go func() {
		defer r.watchers.Done()
		<-s.peer.Done()
		r.op.Lock()
		defer r.op.Unlock()
		r.mu.Lock()
		current := r.sessions[id] == s
		r.mu.Unlock()
		if current {
			r.detachTree(id, true, "RPC connection closed", map[string]bool{})
		}
	}()
	callCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var actual draft.Manifest
	if err = s.peer.Call(callCtx, "module.describe", nil, &actual); err == nil && !reflect.DeepEqual(actual, e.spec.Manifest) {
		err = errors.New("manifest handshake mismatch")
	}
	if err == nil {
		err = s.peer.Call(callCtx, "module.attach", e.spec.Config, nil)
	}
	if err == nil {
		select {
		case <-s.exited:
			err = errors.New("module exited during attach")
		case <-s.peer.Done():
			err = errors.New("RPC closed during attach")
		default:
		}
	}
	if err == nil {
		r.mu.Lock()
		for _, c := range e.spec.Manifest.Provides {
			if owner := r.capabilities[c]; owner != "" {
				err = fmt.Errorf("capability already provided by %s", owner)
			}
		}
		for _, c := range e.spec.Manifest.Commands {
			if owner := r.commands[c]; owner != "" {
				err = fmt.Errorf("command already registered by %s", owner)
			}
		}
		if err == nil {
			for _, c := range e.spec.Manifest.Provides {
				r.capabilities[c] = id
			}
			for _, c := range e.spec.Manifest.Commands {
				r.commands[c] = id
			}
			e.status.State = "active"
		}
		r.mu.Unlock()
	}
	if err != nil {
		cleanupErr := r.stop(id, true, err.Error())
		return errors.Join(err, cleanupErr)
	}
	return nil
}
func (r *Runtime) Detach(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Cleanup has an independent bounded deadline; caller cancellation never skips reaping.
	r.op.Lock()
	defer r.op.Unlock()
	r.mu.Lock()
	_, exists := r.entries[id]
	r.mu.Unlock()
	if !exists {
		return errors.New("unknown module")
	}
	return r.detachTree(id, false, "", map[string]bool{})
}
func (r *Runtime) detachTree(id string, failed bool, reason string, seen map[string]bool) error {
	if seen[id] {
		return nil
	}
	seen[id] = true
	r.mu.Lock()
	var consumers []string
	for other, s := range r.sessions {
		for _, dep := range s.deps {
			if dep == id {
				consumers = append(consumers, other)
				break
			}
		}
	}
	r.mu.Unlock()
	sort.Strings(consumers)
	var errs []error
	for _, other := range consumers {
		errs = append(errs, r.detachTree(other, failed, reason, seen))
	}
	errs = append(errs, r.stop(id, failed, reason))
	return errors.Join(errs...)
}
func (r *Runtime) stop(id string, failed bool, reason string) error {
	r.mu.Lock()
	s := r.sessions[id]
	if s == nil {
		r.mu.Unlock()
		return nil
	}
	e := r.entries[id]
	e.status.State = "detaching"
	for c, owner := range r.commands {
		if owner == id {
			delete(r.commands, c)
		}
	}
	for c, owner := range r.capabilities {
		if owner == id {
			delete(r.capabilities, c)
		}
	}
	for key, sub := range r.subscriptions {
		if sub.owner == id {
			delete(r.subscriptions, key)
		}
	}
	idle := s.idle
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	var errs []error
	if connectionOpen(s.peer) {
		select {
		case <-idle:
		case <-ctx.Done():
			errs = append(errs, errors.New("inflight calls exceeded detach deadline"))
		}
		if ctx.Err() == nil {
			if err := s.peer.Call(ctx, "module.detach", nil, nil); err != nil {
				errs = append(errs, fmt.Errorf("detach hook: %w", err))
			}
		}
	}
	s.peer.Close()
	// Graceful SDK modules exit after EOF; stuck hooks are killed as a process group.
	select {
	case <-s.exited:
	case <-ctx.Done():
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.exited
		if !failed {
			errs = append(errs, errors.New("module required forced termination"))
		}
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	if s.waitErr != nil && !failed {
		errs = append(errs, fmt.Errorf("module exit: %w", s.waitErr))
	}
	s.peer.Wait()
	r.mu.Lock()
	for key, res := range r.resources {
		if res.owner == id {
			if err := closeResource(res); err != nil {
				errs = append(errs, err)
			} else {
				delete(r.resources, key)
			}
		}
	}
	delete(r.sessions, id)
	e.status = draft.ModuleStatus{ID: id, State: "detached"}
	if failed || len(errs) > 0 {
		e.status.State = "failed"
		e.status.Error = reason
		if err := errors.Join(errs...); err != nil {
			e.status.Error += ": " + err.Error()
		}
	}
	r.mu.Unlock()
	return errors.Join(errs...)
}
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() { r.closeErr = r.closeRuntime() })
	return r.closeErr
}
func (r *Runtime) closeRuntime() error {
	r.op.Lock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.op.Unlock()
		return nil
	}
	r.closed = true
	var ids []string
	for id := range r.sessions {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	sort.Strings(ids)
	var errs []error
	seen := map[string]bool{}
	for _, id := range ids {
		errs = append(errs, r.detachTree(id, false, "", seen))
	}
	r.op.Unlock()
	r.watchers.Wait()
	if err := os.RemoveAll(r.dir); err != nil {
		errs = append(errs, err)
	} else {
		r.mu.Lock()
		clear(r.resources)
		r.mu.Unlock()
	}
	return errors.Join(errs...)
}

func connectionOpen(p *draft.Peer) bool {
	select {
	case <-p.Done():
		return false
	default:
		return true
	}
}

// A failed removal stays visible and can be retried, rather than disappearing from accounting.
func closeResource(res *resource) error {
	var closeErr error
	if res.file != nil {
		closeErr = res.file.Close()
		res.file = nil
	}
	removeErr := os.Remove(res.path)
	if os.IsNotExist(removeErr) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}
