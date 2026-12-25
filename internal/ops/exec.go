package ops

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"syscall"
	"time"
)

type execSpec struct {
	name         string
	args         []string
	dir          string
	env          []string
	stdin        []byte
	stdout       io.Writer
	stderr       io.Writer
	combined     bool
	timeout      time.Duration
	processGroup bool
}

type execResult struct {
	stdout   []byte
	stderr   []byte
	exitCode int
	timedOut bool
}

func configureExecProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
}

func wireExecOutputs(cmd *exec.Cmd, spec execSpec, outBuf, errBuf *bytes.Buffer) {
	if spec.combined {
		cmd.Stdout = outBuf
		cmd.Stderr = outBuf
		return
	}
	if spec.stdout != nil {
		cmd.Stdout = spec.stdout
	} else {
		cmd.Stdout = outBuf
	}
	if spec.stderr != nil {
		cmd.Stderr = spec.stderr
	} else {
		cmd.Stderr = errBuf
	}
}

func runExec(ctx context.Context, spec execSpec) (execResult, error) {
	cctx := ctx
	var cancel context.CancelFunc
	if spec.timeout > 0 {
		cctx, cancel = context.WithTimeout(ctx, spec.timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(cctx, spec.name, spec.args...) //nolint:gosec // callers validate argv
	if spec.dir != "" {
		cmd.Dir = spec.dir
	}
	if len(spec.env) > 0 {
		cmd.Env = spec.env
	}
	if spec.stdin != nil {
		cmd.Stdin = bytes.NewReader(spec.stdin)
	}
	if spec.processGroup {
		configureExecProcessGroup(cmd)
	}
	var outBuf, errBuf bytes.Buffer
	wireExecOutputs(cmd, spec, &outBuf, &errBuf)
	err := cmd.Run()
	res := execResult{stdout: outBuf.Bytes(), stderr: errBuf.Bytes()}
	if spec.timeout > 0 && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		res.timedOut = true
		res.exitCode = TimeoutExit
		return res, cctx.Err()
	}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			res.exitCode = exitErr.ExitCode()
			return res, err
		}
		res.exitCode = 1
		return res, err
	}
	return res, nil
}

func execOutput(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	res, err := runExec(ctx, execSpec{
		name:    args[0],
		args:    args[1:],
		timeout: timeout,
	})
	if err != nil {
		return nil, err
	}
	return res.stdout, nil
}
