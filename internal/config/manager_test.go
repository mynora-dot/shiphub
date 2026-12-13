package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidation(t *testing.T) {
	base := "schema_version: 1\napps:\n  - id: music-hub\n    name: Music\n    repo: example/music\n"
	valid, err := Parse([]byte(base), 12)
	if err != nil || len(valid.Apps) != 1 || !valid.Apps[0].Active() || valid.Apps[0].Storage != "local" {
		t.Fatalf("invalid defaults: %v, %v", valid, err)
	}
	for _, input := range []string{
		strings.Replace(base, "music-hub", "Music!", 1),
		base + "    storage: missing\n",
		base + "    asset_match_rules: [{regex: '[', platform: macos, arch: x64}]\n",
		base + "  - {id: music-hub, name: Duplicate, repo: example/music}\n",
		base + "access_key: do-not-allow\n",
		base + "---\napps: []\n",
	} {
		if _, err := Parse([]byte(input), 12); err == nil {
			t.Fatalf("accepted invalid configuration: %s", input)
		}
	}
}

func TestEditAndDirectoryWatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.yaml")
	if err := InitFile(path, 32); err != nil {
		t.Fatal(err)
	}
	var applied atomic.Int64
	m, err := Open(path, 32, func(*Config) error { applied.Add(1); return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Watch(ctx, func(error) {}); err != nil {
		t.Fatal(err)
	}
	if err := m.Edit(func(cfg *Config) error {
		cfg.Apps = append(cfg.Apps, App{ID: "my-app", Name: "My App", Repo: "org/repo"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	oldRaw, _ := m.YAML()
	wait := func(condition func() bool) {
		t.Helper()
		until := time.Now().Add(2 * time.Second)
		for !condition() {
			if time.Now().After(until) {
				t.Fatal("watch condition did not occur")
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	if err := atomicWrite(path, []byte("apps: ["), nil); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		raw, invalid := m.YAML()
		return raw == oldRaw && invalid != ""
	})
	if applied.Load() != 2 {
		t.Fatalf("applied invalid or equivalent snapshot: %d", applied.Load())
	}
	if err := os.WriteFile(path, []byte(strings.Replace(oldRaw, "My App", "Changed", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return m.Get().Apps[0].Name == "Changed" })
}
