package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewsGitSnapshotFromRepoRoot(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	if _, err := gitBytes(t.Context(), nil, nil, "rev-parse", "--is-inside-work-tree"); err != nil {
		t.Fatalf("gitBytes failed: %v", err)
	}
	_ = githubWebURL(t.Context())
	snapDir, err := extractOriginNewsSnapshot(t.Context(), "HEAD", t.TempDir())
	if err != nil {
		t.Fatalf("extractOriginNewsSnapshot(HEAD) failed: %v", err)
	}
	if entries, err := os.ReadDir(snapDir); err != nil || len(entries) == 0 {
		t.Fatalf("expected news editions in snapshot %s: len=%d err=%v", snapDir, len(entries), err)
	}
}

func TestRunNewsWriterWithFakeAgy(t *testing.T) {
	binDir := t.TempDir()
	agyPath := filepath.Join(binDir, "agy")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	// Prompt too long rejected before invoking agy.
	if _, err := runNewsWriter(t.Context(), strings.Repeat("a", newsPromptLimit+1)); err == nil {
		t.Fatal("overlong prompt should fail")
	}

	writeFake := func(body string) {
		t.Helper()
		if err := os.WriteFile(agyPath, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Happy path.
	writeFake(`echo '{"status":"SUCCESS","structured_output":{"items":[],"unverified":[]}}'`)
	out, err := runNewsWriter(t.Context(), "prompt")
	if err != nil || out == nil {
		t.Fatalf("fake agy happy path failed: %v %v", out, err)
	}

	// Denied tool action rejected.
	writeFake(`echo '{"status":"SUCCESS","denied_actions":["read_file"],"structured_output":{}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "denied tool action") {
		t.Errorf("expected denied action rejection, got %v", err)
	}

	// Non-SUCCESS status rejected.
	writeFake(`echo '{"status":"ERROR","structured_output":{}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil {
		t.Error("expected non-SUCCESS rejection")
	}

	// Finished reason rejected.
	writeFake(`echo '{"status":"SUCCESS","finished_reason":"length","structured_output":{}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil {
		t.Error("expected finished_reason rejection")
	}

	// Missing structured output rejected.
	writeFake(`echo '{"status":"SUCCESS"}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil {
		t.Error("expected missing structured_output rejection")
	}

	// Invalid JSON rejected.
	writeFake(`echo 'not json'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil {
		t.Error("expected invalid JSON rejection")
	}

	// Non-zero exit rejected.
	writeFake(`exit 1`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil {
		t.Error("expected non-zero exit rejection")
	}
}
