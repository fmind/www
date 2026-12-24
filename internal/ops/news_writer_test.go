package ops

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json/v2"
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

	// Happy path: verifies stream-json flags, no -p arg, and prompt sent on stdin.
	writeFake(`
for arg in "$@"; do
  case "$arg" in
    -p|-p=*|--print|--print=*|--prompt|--prompt=*) echo "unexpected argv prompt flag: $arg" >&2; exit 2 ;;
  esac
done
case " $* " in
  *" --disable-slash-commands "*) ;;
  *) echo "missing --disable-slash-commands" >&2; exit 2 ;;
esac
case " $* " in
  *" --input-format stream-json "*) ;;
  *) echo "missing --input-format stream-json" >&2; exit 2 ;;
esac
case " $* " in
  *" --output-format stream-json "*) ;;
  *) echo "missing --output-format stream-json" >&2; exit 2 ;;
esac
stdin_data="$(cat)"
case "$stdin_data" in
  *'"event":"user"'*'"content":"prompt"'*) ;;
  *) echo "prompt missing from stdin: $stdin_data" >&2; exit 2 ;;
esac
printf '%s\n' '{"event":"init","conversation_id":"c1"}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","structured_output":{"items":[],"unverified":[]}}}'
`)
	out, err := runNewsWriter(t.Context(), "prompt")
	if err != nil || out == nil {
		t.Fatalf("fake agy happy path failed: %v %v", out, err)
	}

	// Missing status rejected (fail closed).
	writeFake(`printf '%s\n' '{"event":"result","result":{"structured_output":{"items":[],"unverified":[]}}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), `status="<missing>"`) {
		t.Errorf("expected missing status rejection, got %v", err)
	}

	// Denied tool action rejected.
	writeFake(`printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","denied_actions":["read_file"],"structured_output":{}}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "denied tool action") {
		t.Errorf("expected denied action rejection, got %v", err)
	}

	// Non-SUCCESS status rejected.
	writeFake(`printf '%s\n' '{"event":"result","result":{"status":"ERROR","structured_output":{}}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), `status="ERROR"`) {
		t.Errorf("expected non-SUCCESS rejection, got %v", err)
	}

	// Finished reason rejected.
	writeFake(`printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","finished_reason":"length","structured_output":{}}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "finished_reason") {
		t.Errorf("expected finished_reason rejection, got %v", err)
	}

	// Missing structured output rejected.
	writeFake(`printf '%s\n' '{"event":"result","result":{"status":"SUCCESS"}}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "no structured output") {
		t.Errorf("expected missing structured_output rejection, got %v", err)
	}

	// Missing result event rejected.
	writeFake(`printf '%s\n' '{"event":"init","conversation_id":"c1"}'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "no result event") {
		t.Errorf("expected missing result event rejection, got %v", err)
	}

	// Invalid JSON rejected.
	writeFake(`echo 'not json'`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "invalid stream JSON") {
		t.Errorf("expected invalid JSON rejection, got %v", err)
	}

	// Non-zero exit rejected.
	writeFake(`exit 1`)
	if _, err := runNewsWriter(t.Context(), "prompt"); err == nil || !strings.Contains(err.Error(), "agy writer failed") {
		t.Errorf("expected non-zero exit rejection, got %v", err)
	}
}

func buildTestTar(t *testing.T, entries []struct {
	hdr  tar.Header
	body string
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := e.hdr
		if hdr.Typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("write tar header %q: %v", hdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("write tar body %q: %v", hdr.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	return buf.Bytes()
}

func TestExtractTarToDirSafetyAndHappyPath(t *testing.T) {
	t.Parallel()
	goodTar := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "abc"}}},
		{hdr: tar.Header{Name: "content/news/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "content/news/2026-12-23.md", Typeflag: tar.TypeReg, Mode: 0o644}, body: "- [Go](https://go.dev): Ships update.\n"},
	})
	dest := t.TempDir()
	if err := extractTarToDir(goodTar, dest); err != nil {
		t.Fatalf("extractTarToDir happy path failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "content", "news", "2026-12-23.md"))
	if err != nil || !strings.Contains(string(got), "Ships update.") {
		t.Fatalf("extracted file mismatch: %q err=%v", string(got), err)
	}

	unsafeCases := []struct {
		name string
		hdr  tar.Header
	}{
		{"traversal", tar.Header{Name: "../escape.md", Typeflag: tar.TypeReg, Mode: 0o644}},
		{"absolute", tar.Header{Name: "/etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644}},
		{"symlink", tar.Header{Name: "content/news/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		{"hardlink", tar.Header{Name: "content/news/hard", Typeflag: tar.TypeLink, Linkname: "content/news/2026-12-23.md"}},
	}
	for _, tc := range unsafeCases {
		badTar := buildTestTar(t, []struct {
			hdr  tar.Header
			body string
		}{{hdr: tc.hdr, body: "x"}})
		if err := extractTarToDir(badTar, t.TempDir()); err == nil {
			t.Errorf("extractTarToDir(%s) must reject unsafe archive", tc.name)
		}
	}
}
