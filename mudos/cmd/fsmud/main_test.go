package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDefaultDataPath(t *testing.T) {
	if got := resolveDefaultDataPath("testlib"); got != "" {
		t.Fatalf("expected empty DataPath for testlib, got %q", got)
	}

	root := t.TempDir()
	worldDir := filepath.Join(root, "mudlib", "worlds", "custom-dir")
	if err := os.MkdirAll(worldDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worldDir, "manifest.json"), []byte(`{"world_id":"my-world"}`), 0644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	want := filepath.Join(root, "data", "my-world")
	if got := resolveDefaultDataPath(worldDir); got != want {
		t.Fatalf("resolveDefaultDataPath(%q) = %q, want %q", worldDir, got, want)
	}
}
