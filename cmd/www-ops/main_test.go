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

	// Usage validation fails closed with exit code 2 on missing/conflicting/stray args.
	badInvocations := [][]string{
		{"www-ops", "version", "a", "b"},
		{"www-ops", "upgrade-mise", "extra"},
		{"www-ops", "check-templ", "a", "b"},
		{"www-ops", "check-images", "extra"},
		{"www-ops", "verify-deployment", "extra"},
		{"www-ops", "scan-deployed", "extra"},
		{"www-ops", "image-smoke", "a", "b"},
		{"www-ops", "analytics", "extra"},
		{"www-ops", "assets-manifest", dir},
		{"www-ops", "deploy", "only-one-arg"},
		{"www-ops", "deploy", "--check-head", "extra"},
		{"www-ops", "rollback"},
		{"www-ops", "rollback", "a", "b"},
		{"www-ops", "lighthouse"},
		{"www-ops", "lighthouse", "extra"},
		{"www-ops", "lighthouse", "--local", "--base-url", "https://www.fmind.dev"},
		{"www-ops", "news", "prepare"},
		{"www-ops", "news", "draft"},
		{"www-ops", "news", "publish"},
		{"www-ops", "--bogus"},
		{"www-ops", "news", "--bogus"},
	}
	for _, argv := range badInvocations {
		var stdout, stderr bytes.Buffer
		if code := run(argv, &stdout, &stderr); code != 2 {
			t.Errorf("run(%v) exit = %d, want 2 (stderr=%q)", argv, code, stderr.String())
		}
	}

	var verOut, verErr bytes.Buffer
	if code := run([]string{"www-ops", "--version"}, &verOut, &verErr); code != 0 {
		t.Fatalf("run(--version) exit = %d, want 0 (stderr=%q)", code, verErr.String())
	}
	if !strings.Contains(verOut.String(), opsVersion()) {
		t.Fatalf("unexpected --version output: %q", verOut.String())
	}
}

func TestOpsRepoChecksAndOfflineFailures(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	// Offline repo verification commands succeed against live repo.
	var out, errBuf bytes.Buffer
	if code := run([]string{"www-ops", "version"}, &out, &errBuf); code != 0 {
		t.Fatalf("default version exit = %d (stderr=%q)", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Fatal("expected non-empty default version")
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"www-ops", "check-images"}, &out, &errBuf); code != 0 {
		t.Fatalf("check-images exit = %d (stderr=%q)", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"www-ops", "check-templ"}, &out, &errBuf); code != 0 {
		t.Fatalf("check-templ exit = %d (stderr=%q)", code, errBuf.String())
	}

	// Offline validation / missing-env failures fail closed with exit 1 without network calls.
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("IMAGE_REF", "")
	t.Setenv("PROJECT_ID", "INVALID PROJECT!")
	offlineErrCases := [][]string{
		{"www-ops", "deploy", "--check-head"},
		{"www-ops", "deploy", "bad-ref", "bad-sha"},
		{"www-ops", "rollback", "www-fmind-dev-00001"},
		{"www-ops", "verify-deployment"},
		{"www-ops", "scan-deployed"},
		{"www-ops", "image-smoke", filepath.Join(t.TempDir(), "missing.tar")},
		{"www-ops", "news", "draft", "--date", "not-a-date", "https://example.com"},
		{"www-ops", "news", "publish", "nonexistent-draft-id"},
	}
	for _, argv := range offlineErrCases {
		out.Reset()
		errBuf.Reset()
		if code := run(argv, &out, &errBuf); code != 1 {
			t.Errorf("run(%v) exit = %d, want 1 (stderr=%q)", argv, code, errBuf.String())
		}
	}
}
