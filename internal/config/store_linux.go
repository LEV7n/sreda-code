//go:build linux

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Store struct{ Root string }

func NewStore(root string) (*Store, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("config root must be absolute")
	}
	return &Store{Root: filepath.Clean(root)}, nil
}
func (s *Store) path(name string) (string, error) {
	if name == "" || filepath.IsAbs(name) || strings.Contains(name, "\\") || filepath.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") || !strings.HasSuffix(name, ".json") {
		return "", errors.New("invalid relative JSON filename")
	}
	return filepath.Join(s.Root, name), nil
}

// checkPath rejects symlinks below Root, and never modifies existing directory modes.
func (s *Store) checkPath(path string, create bool) error {
	if create {
		if err := os.MkdirAll(s.Root, 0700); err != nil {
			return err
		}
	}
	info, err := os.Stat(s.Root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("config root is not a directory")
	}
	rel, err := filepath.Rel(s.Root, path)
	if err != nil {
		return err
	}
	current := s.Root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if i < len(parts)-1 && create {
				if err = os.Mkdir(current, 0700); err != nil && !os.IsExist(err) {
					return err
				}
				info, err = os.Lstat(current)
			} else {
				return nil
			}
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink inside configuration tree is not writable/readable")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return errors.New("configuration parent is not a directory")
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return errors.New("configuration is not a regular file")
		}
	}
	return nil
}
func (s *Store) Read(name string) (Document, error) {
	path, err := s.path(name)
	if err != nil {
		return nil, err
	}
	if err = s.checkPath(path, false); err != nil {
		return nil, err
	}
	return readDocument(path)
}
func readDocument(path string) (Document, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("configuration is not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, err
	}
	d, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	if err = Validate(d); err != nil {
		return nil, err
	}
	return d, nil
}
func (s *Store) lock(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(s.Root, 0700); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(s.Root, ".config.lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "config-lock")
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("invalid configuration lock")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err = ctx.Err(); err != nil {
			f.Close()
			return nil, err
		}
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(fd, syscall.LOCK_UN); f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// Update holds a cross-process advisory lock, validates old and new documents,
// writes a last-good backup, and commits by fsync + same-directory rename.
func (s *Store) Update(ctx context.Context, name string, initial Document, change func(Document) error) (Document, error) {
	path, err := s.path(name)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = s.checkPath(path, true); err != nil {
		return nil, err
	}
	old, err := readDocument(path)
	exists := err == nil
	if os.IsNotExist(err) {
		raw, e := initial.Bytes()
		if e != nil {
			return nil, e
		}
		old, err = Parse(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("existing config not overwritten: %w", err)
	}
	if err = Validate(old); err != nil {
		return nil, err
	}
	if initial != nil && initial.Schema() != old.Schema() {
		return nil, errors.New("existing schema does not match expected file format")
	}
	originalSchema := old.Schema()
	oldRaw, err := old.Bytes()
	if err != nil {
		return nil, err
	}
	if err = change(old); err != nil {
		return nil, err
	}
	if old.Schema() != originalSchema {
		return nil, errors.New("implicit schema migration refused")
	}
	if err = Validate(old); err != nil {
		return nil, err
	}
	newRaw, err := old.Bytes()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if exists && string(oldRaw) == string(newRaw) {
		return old, nil
	}
	if exists {
		if err = s.checkPath(path+".bak", false); err != nil {
			return nil, err
		}
		if err = atomicWrite(path+".bak", oldRaw); err != nil {
			return nil, err
		}
	}
	if err = atomicWrite(path, newRaw); err != nil {
		return nil, err
	}
	return old, nil
}
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".sreda-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("configuration committed, directory sync failed: %w", err)
	}
	defer d.Close()
	if err = d.Sync(); err != nil {
		return fmt.Errorf("configuration committed, directory sync failed: %w", err)
	}
	return nil
}
func Defaults() map[string]Document {
	return map[string]Document{
		"config.json":       {"schema": CoreSchema, "runtime": map[string]any{"timeout_ms": json.Number("2000")}},
		"modules.json":      {"schema": ModulesSchema, "modules": []any{}},
		"modules.lock.json": {"schema": LockSchema, "modules": []any{}},
		"repositories.json": {"schema": RepositoriesSchema, "repositories": []any{}},
	}
}

// Init is idempotent and never replaces an existing valid document. It is not a
// multi-file transaction: interruption may leave a safe partial initialization.
func (s *Store) Init(ctx context.Context) error {
	for _, name := range []string{"config.json", "modules.json", "modules.lock.json", "repositories.json"} {
		if _, err := s.Update(ctx, name, Defaults()[name], func(Document) error { return nil }); err != nil {
			return err
		}
	}
	for _, name := range []string{"modules", "profiles"} {
		path := filepath.Join(s.Root, name)
		if err := s.checkPath(filepath.Join(path, ".check.json"), true); err != nil {
			return err
		}
	}
	return nil
}

// ReadFile bounds arbitrary explicit input files. It does not create or rewrite them.
func ReadFile(path string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("input is not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(file, MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxSize {
		return nil, errors.New("JSON exceeds 1 MiB")
	}
	return raw, nil
}
