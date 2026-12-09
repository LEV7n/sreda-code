//go:build linux

package config

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/LEV7n/sreda-code/sdk/draft"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func store(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func mustRead(t *testing.T, s *Store, name string) Document {
	t.Helper()
	d, err := s.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func TestJSONPreservationAndSchema(t *testing.T) {
	s := store(t)
	ctx := context.Background()
	initial, err := Parse([]byte(`{"schema":"sreda.config.draft/0","runtime":{"timeout_ms":2000,"future":{"huge":9007199254740993123456789}},"future":[{"secret_shape":{"n":1.2300e+50}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Update(ctx, "config.json", initial, func(Document) error { return nil }); err != nil {
		t.Fatal(err)
	}
	_, err = s.Update(ctx, "config.json", Defaults()["config.json"], func(d Document) error {
		Merge(d, map[string]any{"runtime": map[string]any{"timeout_ms": json.Number("3456")}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result := mustRead(t, s, "config.json")
	if !reflect.DeepEqual(result["future"], initial["future"]) {
		t.Fatal("unknown root data lost")
	}
	r := result["runtime"].(map[string]any)
	if !reflect.DeepEqual(r["future"], initial["runtime"].(map[string]any)["future"]) {
		t.Fatal("unknown nested data lost")
	}
	if timeout, err := s.Timeout(); err != nil || timeout != 3456 {
		t.Fatal(timeout, err)
	}
	backup, err := readDocument(filepath.Join(s.Root, "config.json.bak"))
	if err != nil || !reflect.DeepEqual(backup, initial) {
		t.Fatal("last-good backup wrong", err)
	}
	info, err := os.Stat(filepath.Join(s.Root, "config.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe file permissions", err)
	}
	before, _ := os.ReadFile(filepath.Join(s.Root, "config.json"))
	if _, err = s.Update(ctx, "config.json", Defaults()["config.json"], func(Document) error { return nil }); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(s.Root, "config.json"))
	if string(before) != string(after) {
		t.Fatal("idempotent write changed bytes")
	}
}
func TestMalformedAndUnsupportedDocumentsNotOverwritten(t *testing.T) {
	for _, raw := range []string{`{"schema":"sreda.config.draft/0",`, `{"schema":"sreda.config.draft/999"}`, `{"schema":"sreda.config.draft/0","runtime":{"timeout_ms":0}}`, `{"schema":"sreda.config.draft/0","runtime":{"timeout_ms":"2000"}}`, `{"schema":"sreda.config.draft/0","schema":"sreda.config.draft/0"}`, `[]`, `null`, `{} {}`, strings.Repeat(" ", MaxSize+1)} {
		s := store(t)
		os.MkdirAll(s.Root, 0700)
		path := filepath.Join(s.Root, "config.json")
		os.WriteFile(path, []byte(raw), 0600)
		if _, err := s.Update(context.Background(), "config.json", Defaults()["config.json"], func(Document) error { return nil }); err == nil {
			t.Fatalf("bad file overwritten: %.100s", raw)
		}
		after, _ := os.ReadFile(path)
		if string(after) != raw {
			t.Fatal("corrupt file changed")
		}
	}
}
func TestInvalidUpdateAndImplicitMigrationRejected(t *testing.T) {
	s := store(t)
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Root, "config.json")
	before, _ := os.ReadFile(path)
	for _, change := range []func(Document) error{func(d Document) error { d["runtime"] = nil; return nil }, func(d Document) error { d["schema"] = ModulesSchema; d["modules"] = []any{}; return nil }, func(Document) error { return fmt.Errorf("aborted") }} {
		if _, err := s.Update(context.Background(), "config.json", Defaults()["config.json"], change); err == nil {
			t.Fatal("invalid update committed")
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Fatal("failed update changed file")
		}
	}
}
func TestInitAndModuleSettingsPersist(t *testing.T) {
	s := store(t)
	ctx := context.Background()
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	ids, err := SchemaIDs()
	if err != nil || len(ids) != 8 {
		t.Fatal(ids, err)
	}
	request := func(patch string) draft.ConfigRequest {
		return draft.ConfigRequest{Action: "update", Patch: json.RawMessage(patch)}
	}
	if _, err := s.Module(ctx, "keys", request(`{"bindings":{"save":"Ctrl-S","future":true},"unknown":9007199254740993}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Module(ctx, "keys", request(`{"bindings":{"save":"Ctrl-X Ctrl-S"}}`)); err != nil {
		t.Fatal(err)
	}
	d, err := s.Module(ctx, "keys", draft.ConfigRequest{Action: "read"})
	if err != nil {
		t.Fatal(err)
	}
	settings := d["settings"].(map[string]any)
	if settings["bindings"].(map[string]any)["future"] != true || settings["unknown"] != json.Number("9007199254740993") {
		t.Fatal("persistent settings lost", d)
	}
	for _, id := range []string{"../escape", "..", "."} {
		if _, err = s.Module(ctx, id, draft.ConfigRequest{Action: "read"}); err == nil {
			t.Fatal("unsafe owner accepted")
		}
	}
}
func TestAtomicReadersAndConcurrentWriters(t *testing.T) {
	s := store(t)
	ctx := context.Background()
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, err := s.Update(ctx, "config.json", Defaults()["config.json"], func(d Document) error {
					n, _ := d["count"].(json.Number)
					v, _ := n.Int64()
					d["count"] = json.Number(fmt.Sprint(v + 1))
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
				if _, err = s.Read("config.json"); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := mustRead(t, s, "config.json")["count"]; got != json.Number("80") {
		t.Fatal("lost concurrent update", got)
	}
	files, _ := filepath.Glob(filepath.Join(s.Root, ".sreda-write-*"))
	if len(files) != 0 {
		t.Fatal("temporary write files leaked", files)
	}
}
func TestConfigWriterProcess(t *testing.T) {
	at := -1
	for i, arg := range os.Args {
		if arg == "--sreda-config-child" {
			at = i
			break
		}
	}
	if at < 0 {
		return
	}
	s, err := NewStore(os.Args[at+1])
	if err != nil {
		os.Exit(90)
	}
	for i := 0; i < 20; i++ {
		_, err = s.Update(context.Background(), "config.json", Defaults()["config.json"], func(d Document) error {
			n, _ := d["count"].(json.Number)
			v, _ := n.Int64()
			d["count"] = json.Number(fmt.Sprint(v + 1))
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(91)
		}
	}
	os.Exit(0)
}
func TestCrossProcessLock(t *testing.T) {
	s := store(t)
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestConfigWriterProcess$", "--", "--sreda-config-child", s.Root)
			cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("child: %v %s", err, out)
			}
		}()
	}
	wg.Wait()
	if got := mustRead(t, s, "config.json")["count"]; got != json.Number("60") {
		t.Fatal("lost process update", got)
	}
}
func TestLockCancellationAndUnsafeFiles(t *testing.T) {
	s := store(t)
	unlock, err := s.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = s.Update(ctx, "config.json", Defaults()["config.json"], func(Document) error { return nil }); err == nil {
		t.Fatal("locked write ignored cancellation")
	}
	unlock()
	outside := filepath.Join(t.TempDir(), "outside.json")
	os.WriteFile(outside, []byte(`{}`), 0600)
	os.Symlink(outside, filepath.Join(s.Root, "config.json"))
	if _, err = s.Update(context.Background(), "config.json", Defaults()["config.json"], func(Document) error { return nil }); err == nil {
		t.Fatal("symlink accepted")
	}
	for _, name := range []string{"../outside.json", "/outside.json", "a/../../outside.json", "no-extension"} {
		if _, err = s.Read(name); err == nil {
			t.Fatal("unsafe path accepted", name)
		}
	}
}

func TestHistoricalRuntimeProfileSurvivesUpdate(t *testing.T) {
	raw, err := os.ReadFile("../../tests/compat/profiles/runtime-draft0.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = Validate(doc); err != nil {
		t.Fatal("historical draft/0 profile rejected", err)
	}
	doc["future"] = map[string]any{"n": json.Number("900719925474099312345")}
	modules := doc["modules"].([]any)
	manifest := modules[0].(map[string]any)["manifest"].(map[string]any)
	manifest["future"] = "keep"
	s := store(t)
	if _, err = s.Update(context.Background(), "profiles/legacy.json", doc, func(Document) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Update(context.Background(), "profiles/legacy.json", doc, func(d Document) error { d["id"] = "renamed"; return nil }); err != nil {
		t.Fatal(err)
	}
	saved := mustRead(t, s, "profiles/legacy.json")
	if !reflect.DeepEqual(saved["future"], doc["future"]) || saved["modules"].([]any)[0].(map[string]any)["manifest"].(map[string]any)["future"] != "keep" {
		t.Fatal("unknown historical fields lost")
	}
}
func TestJSONDuplicateKeysDepthAndUTF8(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`{"a":{"b":1,"b":2}}`), []byte(`{"a":` + strings.Repeat("[", 66) + `0` + strings.Repeat("]", 66) + `}`), {'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}} {
		if _, err := Parse(raw); err == nil {
			t.Fatal("ambiguous/corrupt JSON accepted")
		}
	}
	d, err := Parse([]byte(`{"schema":"sreda.config.draft/0","runtime":{"timeout_ms":2e3}}`))
	if err != nil || Validate(d) != nil {
		t.Fatal("JSON Schema integer exponent rejected", err)
	}
}

func TestIntegerValidationIsExact(t *testing.T) {
	d, err := Parse([]byte(`{"schema":"sreda.config.draft/0","runtime":{"timeout_ms":2000.0000000000000001}}`))
	if err != nil {
		t.Fatal(err)
	}
	if Validate(d) == nil {
		t.Fatal("fraction rounded to integer")
	}
}

func TestConfigurationResourceCleanup(t *testing.T) {
	s := store(t)
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if _, err := s.Module(context.Background(), "keys", draft.ConfigRequest{Action: "update", Patch: json.RawMessage(fmt.Sprintf(`{"sequence":%d}`, i))}); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("config FD leak %d -> %d", len(before), len(after))
	}
	matches, _ := filepath.Glob(filepath.Join(s.Root, "modules/.sreda-write-*"))
	if len(matches) != 0 {
		t.Fatal("temporary config files leaked", matches)
	}
	t.Logf("100 configuration updates: fd=%d->%d, no temporary files", len(before), len(after))
}
func TestProductProfileTemplates(t *testing.T) {
	files, err := filepath.Glob("../../profiles/templates/*.json")
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	for _, path := range files {
		raw, err := ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		d, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err = Validate(d); err != nil {
			t.Fatal(path, err)
		}
		if d.Schema() != EnvironmentProfileSchema || d["template"] != true {
			t.Fatal("product template misidentified", path)
		}
	}
}
