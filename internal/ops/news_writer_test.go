package ops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishNewsShortCommitDoesNotPanic(t *testing.T) {
	t.Parallel()
	draftsDir := t.TempDir()
	slug := "2026-12-23"
	md := "- [Go Release](https://go.dev/blog/release): Announces a new Go release.\n"
	id := computeDraftID(slug, "", md)
	raw, err := json.Marshal(map[string]string{"id": id, "slug": slug, "base": "", "markdown": md})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(draftsDir, id+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := publishNewsWithDeps(t.Context(), id, newsPublishDeps{
		draftsDir: draftsDir,
		gitFn: func(_ context.Context, _ []byte, _ []string, args ...string) ([]byte, error) {
			switch args[0] {
			case "rev-parse":
				return []byte(strings.Repeat("a", 40) + "\n"), nil
			case "commit-tree":
				return []byte("abc\n"), nil
			case "diff-tree":
				return []byte("content/news/" + slug + ".md\n"), nil
			default:
				return []byte("deadbeef\n"), nil
			}
		},
		snapshotFn: func(_ context.Context, _, scratch string) (string, error) {
			dir := filepath.Join(scratch, "content", "news")
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return "", err
			}
			return dir, nil
		},
		webURLFn: func(context.Context) string { return "https://github.com/fmind/www" },
	})
	if err != nil {
		t.Fatalf("publishNewsWithDeps failed on short commit: %v", err)
	}
	if !strings.Contains(out, "as abc.") {
		t.Fatalf("unexpected publish output: %q", out)
	}
}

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
