//go:build linux

package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/LEV7n/sreda-code/modules/testkit"
	"github.com/LEV7n/sreda-code/sdk/draft"
	"github.com/LEV7n/sreda-code/tests/compat"
)

func TestMain(m *testing.M) { _ = os.Setenv("GORACE", "atexit_sleep_ms=0"); os.Exit(m.Run()) }

// TestModuleProcess is a real separate module executable, not an in-process mock.
func TestModuleProcess(t *testing.T) {
	index := -1
	for i, a := range os.Args {
		if a == "--sreda-child" {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	raw, err := base64.RawStdEncoding.DecodeString(os.Args[index+1])
	if err != nil {
		os.Exit(90)
	}
	var manifest draft.Manifest
	if json.Unmarshal(raw, &manifest) != nil {
		os.Exit(91)
	}
	mode := os.Args[index+2]
	if mode == "silent" {
		select {}
	}
	if mode == "legacy" {
		f := os.NewFile(3, "rpc")
		conn, e := net.FileConn(f)
		f.Close()
		if e != nil {
			os.Exit(92)
		}
		if compat.ServeLegacy(conn) != nil {
			os.Exit(93)
		}
		os.Exit(0)
	}
	if mode == "example" {
		m, e := testkit.Build(manifest.ID)
		if e != nil || draft.Serve(m) != nil {
			os.Exit(94)
		}
		os.Exit(0)
	}
	if mode == "mismatch" {
		manifest.Version = "wrong"
	}
	var h *draft.Host
	var temp draft.TempResource
	var sub draft.Subscription
	m := draft.Module{Manifest: manifest, Commands: map[draft.Contract]draft.Function{}, Capabilities: map[draft.Contract]draft.Function{}}
	m.Attach = func(ctx context.Context, host *draft.Host, _ json.RawMessage) error {
		h = host
		var err error
		temp, err = h.TempFile(ctx)
		if err != nil {
			return err
		}
		sub, err = h.Subscribe(ctx, draft.Contract{Name: "test.event", Version: draft.Version})
		if err != nil {
			return err
		}
		switch mode {
		case "fail":
			return errors.New("intentional attach failure")
		case "crash-attach":
			os.Exit(23)
		case "hang-attach":
			select {}
		}
		return nil
	}
	m.Detach = func(context.Context) error {
		if mode == "hang-detach" {
			select {}
		}
		if mode == "detach-error" {
			return errors.New("intentional detach failure")
		}
		return nil
	}
	for _, c := range manifest.Commands {
		name := strings.TrimPrefix(c.Name, manifest.ID+".")
		m.Commands[c] = func(ctx context.Context, data json.RawMessage) (any, error) {
			switch name {
			case "ping":
				return os.Getpid(), nil
			case "path":
				return temp, nil
			case "crash":
				os.Exit(29)
			case "panic":
				panic("isolated handler panic")
			case "hang":
				select {}
			case "wait":
				<-ctx.Done()
				return nil, ctx.Err()
			case "events":
				return h.Poll(ctx, sub)
			case "use":
				for _, req := range manifest.Requires {
					if !isBuiltin(req) {
						return h.Call(ctx, req, "old-consumer")
					}
				}
			case "paths":
				return h.Paths(ctx)
			case "config-read":
				return h.Config(ctx)
			case "config-update":
				return h.UpdateConfig(ctx, data)
			case "release":
				var resource draft.Subscription
				if err := json.Unmarshal(data, &resource); err != nil {
					return nil, err
				}
				return nil, h.Release(ctx, resource.ID)
			}
			return nil, errors.New("no handler")
		}
	}
	for _, c := range manifest.Provides {
		m.Capabilities[c] = func(_ context.Context, data json.RawMessage) (any, error) {
			return map[string]any{"version": c.Version, "echo": data}, nil
		}
	}
	if err = draft.Serve(m); err != nil {
		os.Exit(95)
	}
	os.Exit(0)
}
func spec(id, mode string) Spec {
	m := draft.Manifest{Schema: draft.Schema, Protocol: draft.Protocol, ID: id, Version: "0.0.0-dev", Requires: draft.Builtins()}
	for _, name := range []string{"ping", "path", "crash", "panic", "hang", "wait", "events", "use", "release", "paths", "config-read", "config-update"} {
		m.Commands = append(m.Commands, draft.Contract{Name: id + "." + name, Version: draft.Version})
	}
	return childSpec(m, mode)
}
func childSpec(m draft.Manifest, mode string) Spec {
	return Spec{Manifest: m, Executable: os.Args[0], Args: []string{"-test.run=^TestModuleProcess$", "--", "--sreda-child", base64.RawStdEncoding.EncodeToString(draft.Encode(m)), mode}}
}
func setup(t *testing.T) *Runtime {
	t.Helper()
	r, err := New(700 * time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}
func register(t *testing.T, r *Runtime, specs ...Spec) {
	t.Helper()
	for _, s := range specs {
		if err := r.Register(s); err != nil {
			t.Fatal(err)
		}
	}
}
func attach(t *testing.T, r *Runtime, id string) {
	t.Helper()
	if err := r.Attach(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}
func call(t *testing.T, r *Runtime, id, name string) json.RawMessage {
	t.Helper()
	out, err := r.Command(context.Background(), draft.Contract{Name: id + "." + name, Version: draft.Version}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func assertEmpty(t *testing.T, r *Runtime) {
	t.Helper()
	s := r.Snapshot()
	if s.Processes != 0 || s.Connections != 0 || s.Commands != 0 || s.Capabilities != 0 || s.Subscriptions != 0 || len(s.Resources) != 0 || s.Inflight != 0 {
		t.Fatalf("resources remain: %+v", s)
	}
}
func waitFor(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestLifecycleAndOwnership(t *testing.T) {
	r := setup(t)
	register(t, r, spec("one", "good"), spec("two", "good"))
	attach(t, r, "one")
	attach(t, r, "two")
	var pid int
	json.Unmarshal(call(t, r, "one", "ping"), &pid)
	if pid == os.Getpid() {
		t.Fatal("module is not isolated")
	}
	var temp draft.TempResource
	json.Unmarshal(call(t, r, "one", "path"), &temp)
	if _, err := os.Stat(temp.Path); err != nil {
		t.Fatal(err)
	}
	_, err := r.Command(context.Background(), draft.Contract{Name: "two.release", Version: draft.Version}, draft.Encode(draft.Subscription{ID: temp.ID}))
	if err == nil {
		t.Fatal("foreign release accepted")
	}
	if err = r.Detach(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(temp.Path); !os.IsNotExist(err) {
		t.Fatal("tempfile survived detach")
	}
	if err = syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("process not reaped: %v", err)
	}
	if err = r.Detach(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	call(t, r, "two", "ping")
	attach(t, r, "one")
	if err = r.Detach(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if err = r.Detach(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	assertEmpty(t, r)
}
func TestAttachRollback(t *testing.T) {
	for _, mode := range []string{"fail", "crash-attach", "hang-attach", "mismatch", "silent"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			provider := spec("provider", "good")
			bad := spec("bad", mode)
			bad.Manifest.Dependencies = []draft.Dependency{{ID: "provider", Version: provider.Manifest.Version}}
			bad = childSpec(bad.Manifest, mode)
			register(t, r, provider, bad)
			if err := r.Attach(context.Background(), "bad"); err == nil {
				t.Fatal("failed attach succeeded")
			}
			assertEmpty(t, r)
			files, _ := os.ReadDir(r.dir)
			if len(files) != 0 {
				t.Fatal("rollback left files")
			}
		})
	}
}
func TestExistingDependencySurvivesRollback(t *testing.T) {
	r := setup(t)
	provider := spec("provider", "good")
	bad := spec("bad", "fail")
	bad.Manifest.Dependencies = []draft.Dependency{{ID: "provider", Version: provider.Manifest.Version}}
	bad = childSpec(bad.Manifest, "fail")
	register(t, r, provider, bad)
	attach(t, r, "provider")
	if r.Attach(context.Background(), "bad") == nil {
		t.Fatal("expected failure")
	}
	call(t, r, "provider", "ping")
}
func TestDependencyResolver(t *testing.T) {
	for _, kind := range []string{"missing", "version", "cycle", "capability", "ambiguous"} {
		t.Run(kind, func(t *testing.T) {
			r := setup(t)
			a, b := spec("a", "good"), spec("b", "good")
			cap := draft.Contract{Name: "test.service", Version: draft.Version}
			switch kind {
			case "missing":
				a.Manifest.Dependencies = []draft.Dependency{{ID: "missing", Version: "0.0.0-dev"}}
			case "version":
				a.Manifest.Dependencies = []draft.Dependency{{ID: "b", Version: "wrong"}}
			case "cycle":
				a.Manifest.Dependencies = []draft.Dependency{{ID: "b", Version: "0.0.0-dev"}}
				b.Manifest.Dependencies = []draft.Dependency{{ID: "a", Version: "0.0.0-dev"}}
			case "capability":
				a.Manifest.Requires = append(a.Manifest.Requires, cap)
			case "ambiguous":
				a.Manifest.Requires = append(a.Manifest.Requires, cap)
				b.Manifest.Provides = []draft.Contract{cap}
				c := spec("c", "good")
				c.Manifest.Provides = []draft.Contract{cap}
				register(t, r, c)
			}
			register(t, r, a, b)
			if r.Attach(context.Background(), "a") == nil {
				t.Fatal("invalid graph accepted")
			}
			assertEmpty(t, r)
		})
	}
}
func TestVersionedCapabilitiesAndOldConsumer(t *testing.T) {
	r := setup(t)
	old := draft.Contract{Name: "test.echo", Version: "draft/0"}
	newer := draft.Contract{Name: "test.echo", Version: "draft/1"}
	provider := spec("provider", "good")
	provider.Manifest.Provides = []draft.Contract{old, newer}
	provider = childSpec(provider.Manifest, "good")
	consumer := spec("consumer", "good")
	consumer.Manifest.Requires = append(consumer.Manifest.Requires, old)
	consumer = childSpec(consumer.Manifest, "good")
	register(t, r, consumer, provider)
	attach(t, r, "consumer")
	var result struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(call(t, r, "consumer", "use"), &result); err != nil || result.Version != "draft/0" {
		t.Fatalf("old consumer: %s %v", result.Version, err)
	}
	data, err := r.Capability(context.Background(), newer, draft.Encode("new"))
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(data, &result)
	if result.Version != "draft/1" {
		t.Fatal("wrong version routed")
	}
	if _, err = r.Capability(context.Background(), draft.Contract{Name: old.Name, Version: "draft/2"}, nil); err == nil {
		t.Fatal("unsupported version accepted")
	}
	if err = r.Detach(context.Background(), "provider"); err != nil {
		t.Fatal(err)
	}
	assertEmpty(t, r)
}
func TestFrozenDraftWireConsumer(t *testing.T) {
	r := setup(t)
	var m draft.Manifest
	if err := json.Unmarshal([]byte(compat.Manifest), &m); err != nil {
		t.Fatal(err)
	}
	register(t, r, childSpec(m, "legacy"))
	attach(t, r, "legacy")
	if got := string(call(t, r, "legacy", "ping")); got != `"legacy draft/0"` {
		t.Fatal(got)
	}
}
func TestCrashCascadesAndIsolates(t *testing.T) {
	r := setup(t)
	provider := spec("provider", "good")
	consumer := spec("consumer", "good")
	consumer.Manifest.Dependencies = []draft.Dependency{{ID: "provider", Version: provider.Manifest.Version}}
	consumer = childSpec(consumer.Manifest, "good")
	register(t, r, provider, consumer, spec("independent", "good"))
	attach(t, r, "consumer")
	attach(t, r, "independent")
	var file draft.TempResource
	json.Unmarshal(call(t, r, "provider", "path"), &file)
	if _, err := r.Command(context.Background(), draft.Contract{Name: "provider.crash", Version: draft.Version}, nil); err == nil {
		t.Fatal("crash succeeded")
	}
	waitFor(t, func() bool { return r.Snapshot().Processes == 1 })
	call(t, r, "independent", "ping")
	for _, state := range r.Snapshot().Modules {
		if state.ID != "independent" && state.State != "failed" {
			t.Fatalf("crash state: %+v", state)
		}
	}
	if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
		t.Fatal("crash left tempfile")
	}
	attach(t, r, "consumer")
	call(t, r, "consumer", "ping")
}
func TestDetachFailuresAndInflight(t *testing.T) {
	for _, mode := range []string{"hang-detach", "detach-error", "hang-command"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			r.timeout = 200 * time.Millisecond
			moduleMode := mode
			if mode == "hang-command" {
				moduleMode = "good"
			}
			register(t, r, spec("test", moduleMode))
			attach(t, r, "test")
			done := make(chan error, 1)
			if mode == "hang-command" {
				go func() {
					_, err := r.Command(context.Background(), draft.Contract{Name: "test.hang", Version: draft.Version}, nil)
					done <- err
				}()
				waitFor(t, func() bool { return r.Snapshot().Inflight == 1 })
			}
			start := time.Now()
			err := r.Detach(context.Background(), "test")
			if time.Since(start) > 2*time.Second {
				t.Fatal("detach unbounded")
			}
			if mode != "hang-command" && err == nil {
				t.Fatal("hook failure hidden")
			}
			if mode == "hang-command" {
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("hung call succeeded")
					}
				case <-time.After(time.Second):
					t.Fatal("call leaked")
				}
			}
			assertEmpty(t, r)
		})
	}
}
func TestEventBusBoundsAndVersioning(t *testing.T) {
	r := setup(t)
	register(t, r, spec("listener", "good"))
	attach(t, r, "listener")
	topic := draft.Contract{Name: "test.event", Version: draft.Version}
	for i := 0; i < draft.QueueSize+10; i++ {
		if err := r.Publish(topic, draft.Encode(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Publish(draft.Contract{Name: topic.Name, Version: "draft/1"}, draft.Encode("wrong")); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot().DroppedEvents != 10 {
		t.Fatal("queue not bounded")
	}
	var all []draft.Event
	for i := 0; i < 8; i++ {
		var events []draft.Event
		if err := json.Unmarshal(call(t, r, "listener", "events"), &events); err != nil {
			t.Fatal(err)
		}
		all = append(all, events...)
	}
	if len(all) != draft.QueueSize || string(all[0].Data) != "10" || all[0].Sequence >= all[len(all)-1].Sequence {
		t.Fatalf("bad event order: %+v", all)
	}
	if err := r.Publish(topic, json.RawMessage(`"`+strings.Repeat("x", 4097)+`"`)); err == nil {
		t.Fatal("oversized event accepted")
	}
	if err := r.Detach(context.Background(), "listener"); err != nil {
		t.Fatal(err)
	}
	assertEmpty(t, r)
}
func TestExampleModules(t *testing.T) {
	r := setup(t)
	for _, m := range testkit.Manifests() {
		register(t, r, childSpec(m, "example"))
		attach(t, r, m.ID)
	}
	call(t, r, "hello", "say")
	var events []draft.Event
	json.Unmarshal(call(t, r, "event-monitor", "poll"), &events)
	if len(events) != 1 {
		t.Fatal("hello event missing")
	}
	var snap draft.Snapshot
	if err := json.Unmarshal(call(t, r, "resource-monitor", "snapshot"), &snap); err != nil || snap.Processes != 3 {
		t.Fatalf("monitor: %+v %v", snap, err)
	}
}
func TestConcurrentCallsAndDetach(t *testing.T) {
	r := setup(t)
	register(t, r, spec("test", "good"))
	attach(t, r, "test")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = r.Command(context.Background(), draft.Contract{Name: "test.ping", Version: draft.Version}, nil)
				_ = r.Snapshot()
			}
		}()
	}
	if err := r.Detach(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	assertEmpty(t, r)
}
func TestRepeatedLifecycleMeasurements(t *testing.T) {
	r := setup(t)
	register(t, r, spec("test", "good"))
	attach(t, r, "test")
	if err := r.Detach(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { r.op.Lock(); defer r.op.Unlock(); return len(r.sessions) == 0 })
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	fdsBefore := fdCount(t)
	goBefore := runtime.NumGoroutine()
	childrenBefore := childCount(t)
	start := time.Now()
	const cycles = 100
	for i := 0; i < cycles; i++ {
		attach(t, r, "test")
		var file draft.TempResource
		json.Unmarshal(call(t, r, "test", "path"), &file)
		if err := r.Detach(context.Background(), "test"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
			t.Fatal("tempfile leaked")
		}
		assertEmpty(t, r)
	}
	// Watchers may still be returning after the last operation; Close joins all of them.
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	fdsAfter := fdCount(t)
	goAfter := runtime.NumGoroutine()
	childrenAfter := childCount(t)
	if childrenAfter != childrenBefore {
		t.Fatalf("child process leak %d -> %d", childrenBefore, childrenAfter)
	}
	if fdsAfter > fdsBefore {
		t.Fatalf("FD leak %d -> %d", fdsBefore, fdsAfter)
	}
	if goAfter > goBefore+1 {
		t.Fatalf("goroutine leak %d -> %d", goBefore, goAfter)
	}
	t.Logf("cycles=%d elapsed=%s mean=%s fd=%d->%d goroutines=%d->%d heap_alloc=%d->%d heap_objects=%d->%d children=%d->%d", cycles, time.Since(start), time.Since(start)/cycles, fdsBefore, fdsAfter, goBefore, goAfter, before.HeapAlloc, after.HeapAlloc, before.HeapObjects, after.HeapObjects, childrenBefore, childrenAfter)
}
func fdCount(t *testing.T) int {
	t.Helper()
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}
func TestRegistryValidationAndProfile(t *testing.T) {
	r := setup(t)
	s := spec("valid", "good")
	register(t, r, s)
	if r.Register(s) == nil {
		t.Fatal("duplicate accepted")
	}
	s.Manifest.ID = "mutated"
	if r.entries["valid"].spec.Manifest.ID != "valid" {
		t.Fatal("catalog aliases caller memory")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	p := Profile{Schema: draft.ProfileSchema, ID: "test", Modules: []Spec{{Manifest: spec("local", "good").Manifest, Executable: "./module"}}}
	os.WriteFile(path, draft.Encode(p), 0600)
	loaded, err := ReadProfile(path)
	if err != nil || loaded.Modules[0].Executable != filepath.Join(dir, "module") {
		t.Fatalf("profile: %+v %v", loaded, err)
	}
	rawProfile := draft.Encode(p)
	var document map[string]any
	json.Unmarshal(rawProfile, &document)
	document["unknown"] = map[string]any{"future": true}
	os.WriteFile(path, draft.Encode(document), 0600)
	if _, err = ReadProfile(path); err != nil {
		t.Fatal("additive unknown fields rejected", err)
	}
	os.WriteFile(path, append(draft.Encode(p), []byte(` {}`)...), 0600)
	if _, err = ReadProfile(path); err == nil {
		t.Fatal("trailing document accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r.Attach(ctx, "valid") == nil {
		t.Fatal("cancelled attach accepted")
	}
	assertEmpty(t, r)
}
func BenchmarkLifecycle(b *testing.B) {
	r, err := New(time.Second)
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	if err = r.Register(spec("bench", "good")); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err = r.Attach(context.Background(), "bench"); err != nil {
			b.Fatal(err)
		}
		if err = r.Detach(context.Background(), "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCleanupFailureRemainsVisible(t *testing.T) {
	r := setup(t)
	register(t, r, spec("test", "good"))
	attach(t, r, "test")
	var file draft.TempResource
	json.Unmarshal(call(t, r, "test", "path"), &file)
	// Simulate a module replacing its own temp file with a nonempty directory.
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(file.Path, "leftover"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Detach(context.Background(), "test"); err == nil {
		t.Fatal("cleanup error hidden")
	}
	if r.Snapshot().Resources["test"]["tempfile"] != 1 {
		t.Fatal("failed resource disappeared from accounting")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	assertEmpty(t, r)
	if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
		t.Fatal("close failed to remove owned directory")
	}
}
func TestClosedRPCIsTreatedAsCrash(t *testing.T) {
	r := setup(t)
	register(t, r, spec("test", "good"))
	attach(t, r, "test")
	r.mu.Lock()
	peer := r.sessions["test"].peer
	r.mu.Unlock()
	peer.Close()
	waitFor(t, func() bool { return r.Snapshot().Processes == 0 })
	assertEmpty(t, r)
	if r.Snapshot().Modules[0].State != "failed" {
		t.Fatal("EOF was not reported as failure")
	}
}
func TestHandlerPanicIsContained(t *testing.T) {
	r := setup(t)
	register(t, r, spec("test", "good"))
	attach(t, r, "test")
	if _, err := r.Command(context.Background(), draft.Contract{Name: "test.panic", Version: draft.Version}, nil); err == nil {
		t.Fatal("panic not reported")
	}
	call(t, r, "test", "ping")
}

func childCount(t *testing.T) int {
	t.Helper()
	paths, err := filepath.Glob("/proc/self/task/*/children")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, pid := range strings.Fields(string(data)) {
			seen[pid] = true
		}
	}
	return len(seen)
}

func TestConcurrentClose(t *testing.T) {
	r := setup(t)
	register(t, r, spec("one", "good"), spec("two", "good"))
	attach(t, r, "one")
	attach(t, r, "two")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	assertEmpty(t, r)
	if r.Attach(context.Background(), "one") == nil {
		t.Fatal("attach after close accepted")
	}
}
