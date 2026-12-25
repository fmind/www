package ops

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestRunExecModes(t *testing.T) {
	t.Parallel()

	// Captured stdout and stderr separately.
	res, err := runExec(t.Context(), execSpec{
		name: "sh",
		args: []string{"-c", "printf out; printf err >&2"},
	})
	if err != nil || res.exitCode != 0 || string(res.stdout) != "out" || string(res.stderr) != "err" {
		t.Fatalf("captured mismatch: res=%+v err=%v", res, err)
	}

	// Combined stdout and stderr into res.stdout.
	res, err = runExec(t.Context(), execSpec{
		name:     "sh",
		args:     []string{"-c", "printf first; printf second >&2"},
		combined: true,
	})
	if err != nil || !strings.Contains(string(res.stdout), "first") || !strings.Contains(string(res.stdout), "second") || len(res.stderr) != 0 {
		t.Fatalf("combined mismatch: res=%+v err=%v", res, err)
	}

	// Streaming to caller writers with stdin and env.
	var outBuf, errBuf bytes.Buffer
	res, err = runExec(t.Context(), execSpec{
		name:   "sh",
		args:   []string{"-c", "cat; printf :$TEST_VAL >&2"},
		env:    []string{"TEST_VAL=ok"},
		stdin:  []byte("hello"),
		stdout: &outBuf,
		stderr: &errBuf,
	})
	if err != nil || outBuf.String() != "hello" || errBuf.String() != ":ok" || len(res.stdout) != 0 || len(res.stderr) != 0 {
		t.Fatalf("streaming mismatch: out=%q err=%q res=%+v runErr=%v", outBuf.String(), errBuf.String(), res, err)
	}

	// Non-zero exit code preserved.
	res, err = runExec(t.Context(), execSpec{name: "sh", args: []string{"-c", "exit 7"}})
	if err == nil || res.exitCode != 7 || res.timedOut {
		t.Fatalf("exit 7 mismatch: res=%+v err=%v", res, err)
	}

	// Timeout sets timedOut and TimeoutExit with processGroup cleanup.
	res, err = runExec(t.Context(), execSpec{
		name:         "sh",
		args:         []string{"-c", "sleep 5"},
		timeout:      100 * time.Millisecond,
		processGroup: true,
	})
	if err == nil || !res.timedOut || res.exitCode != TimeoutExit {
		t.Fatalf("timeout mismatch: res=%+v err=%v", res, err)
	}

	// execOutput returns stdout cleanly and errors on non-zero exit.
	out, err := execOutput(t.Context(), 5*time.Second, "sh", "-c", "printf hi")
	if err != nil || string(out) != "hi" {
		t.Fatalf("execOutput mismatch: %q %v", string(out), err)
	}
	if _, err := execOutput(t.Context(), 5*time.Second, "sh", "-c", "exit 3"); err == nil {
		t.Fatal("expected execOutput error on exit 3")
	}
}
