package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpsCommandDispatch(t *testing.T) {
	t.Parallel()

	// version subcommand reads canonical server.json.
	serverJSON := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(serverJSON, []byte(`{"version":"3.0.0"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := newCommand()
	cmd.Writer = &out
	if err := cmd.Run(t.Context(), []string{"www-ops", "version", serverJSON}); err != nil {
		t.Fatalf("version subcommand failed: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "3.0.0" {
		t.Fatalf("version output = %q, want 3.0.0", got)
	}

	// assets-manifest subcommand generates manifest from directory.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	manifest := filepath.Join(t.TempDir(), "static-hashes.json")
	if err := newCommand().Run(t.Context(), []string{"www-ops", "assets-manifest", dir, manifest}); err != nil {
		t.Fatalf("assets-manifest failed: %v", err)
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}

	// Usage validation fails closed on missing/conflicting args.
	badInvocations := [][]string{
		{"www-ops", "version", "a", "b"},
		{"www-ops", "check-templ", "a", "b"},
		{"www-ops", "assets-manifest", dir},
		{"www-ops", "deploy", "only-one-arg"},
		{"www-ops", "lighthouse"},
		{"www-ops", "lighthouse", "--local", "--base-url", "https://www.fmind.dev"},
		{"www-ops", "news", "prepare"},
		{"www-ops", "news", "draft"},
		{"www-ops", "news", "publish"},
	}
	for _, argv := range badInvocations {
		if err := newCommand().Run(t.Context(), argv); err == nil {
			t.Errorf("expected usage error for %v", argv)
		}
	}
}
