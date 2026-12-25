package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/fmind/www/internal/site"
)

func TestNewCommandConfigAndVersion(t *testing.T) {
	t.Parallel()
	var cfg site.Config
	var cfgErr error
	cmd := newCommand(func(_ context.Context, c *cli.Command) error {
		// Invalid env PORT should be overridden by valid --port flag.
		cfg, cfgErr = configFromCLI(c, func(k string) (string, bool) {
			if k == "PORT" {
				return "not-a-number", true
			}
			return "", false
		})
		return cfgErr
	})
	if err := cmd.Run(t.Context(), []string{"www", "--host", "::1", "--port", "8090", "--environment", "production", "--project", "www-fmind-dev"}); err != nil {
		t.Fatalf("expected valid CLI overrides to succeed, got %v", err)
	}
	if addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)); addr != "[::1]:8090" {
		t.Fatalf("unexpected IPv6 listen addr: %q", addr)
	}
	if cfg.GoogleCloudProject != "www-fmind-dev" {
		t.Fatalf("unexpected project: %q", cfg.GoogleCloudProject)
	}

	// Invalid CLI --port must fail closed.
	bad := newCommand(func(_ context.Context, c *cli.Command) error {
		_, err := configFromCLI(c, func(string) (string, bool) { return "", false })
		return err
	})
	if err := bad.Run(t.Context(), []string{"www", "--port", "99999"}); err == nil {
		t.Fatal("expected invalid --port to fail validation")
	}

	// --version prints resolved version without running server action.
	var out bytes.Buffer
	verCmd := newCommand(func(context.Context, *cli.Command) error {
		t.Fatal("server action must not run for --version")
		return nil
	})
	verCmd.Writer = &out
	if err := verCmd.Run(t.Context(), []string{"www", "--version"}); err != nil {
		t.Fatalf("--version failed: %v", err)
	}
	if !strings.Contains(out.String(), resolveVersion()) {
		t.Fatalf("unexpected --version output: %q", out.String())
	}
}

func TestRunExitCodesAndHelpDefaults(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"www", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--help exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	for _, want := range []string{"127.0.0.1", "8080", "development"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("--help missing default %q:\n%s", want, stdout.String())
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"www", "--bogus"}, &stdout, &stderr); code != 2 {
		t.Fatalf("--bogus exit = %d, want 2 (stderr=%q)", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"www", "stray-arg"}, &stdout, &stderr); code != 2 {
		t.Fatalf("stray-arg exit = %d, want 2 (stderr=%q)", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"www", "--port", "99999"}, &stdout, &stderr); code != 1 {
		t.Fatalf("invalid config exit = %d, want 1 (stderr=%q)", code, stderr.String())
	}
}

func TestFlagOverridesInvalidPortEnv(t *testing.T) {
	t.Setenv("PORT", "not-a-number")
	var cfg site.Config
	cmd := newCommand(func(_ context.Context, c *cli.Command) error {
		var err error
		cfg, err = configFromCLI(c, nil)
		return err
	})
	if err := cmd.Run(t.Context(), []string{"www", "--port", "8090"}); err != nil {
		t.Fatalf("expected --port flag to override invalid PORT env, got %v", err)
	}
	if cfg.Port != 8090 {
		t.Fatalf("cfg.Port = %d, want 8090", cfg.Port)
	}
}

func TestRunServerLifecycle(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	// Invalid port fails closed before binding.
	if err := newCommand(nil).Run(t.Context(), []string{"www", "--port", "99999"}); err == nil {
		t.Fatal("expected invalid --port to fail in runServer")
	}

	// Reserve an ephemeral localhost port, then release it for runServer.
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port: %v", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("unexpected listener addr type %T", ln.Addr())
	}
	port := tcpAddr.Port
	_ = ln.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- newCommand(nil).Run(ctx, []string{
			"www",
			"--host", "127.0.0.1",
			"--port", strconv.Itoa(port),
			"--environment", "development",
		})
	}()

	healthURL := "http://127.0.0.1:" + strconv.Itoa(port) + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		select {
		case runErr := <-done:
			t.Fatalf("runServer exited before becoming ready: %v", runErr)
		default:
		}
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, healthURL, http.NoBody)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		resp, getErr := client.Do(req)
		if getErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		cancel()
		t.Fatalf("server did not respond 200 OK on %s", healthURL)
	}

	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("expected clean graceful shutdown, got %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}

func TestRunGracefulSIGTERMReturnsZero(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port: %v", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("unexpected listener addr type %T", ln.Addr())
	}
	port := tcpAddr.Port
	_ = ln.Close()

	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run([]string{
			"www",
			"--host", "127.0.0.1",
			"--port", strconv.Itoa(port),
			"--environment", "development",
		}, &stdout, &stderr)
	}()

	healthURL := "http://127.0.0.1:" + strconv.Itoa(port) + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		select {
		case code := <-done:
			t.Fatalf("run exited before ready: code=%d stderr=%q", code, stderr.String())
		default:
		}
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, healthURL, http.NoBody)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		resp, getErr := client.Do(req)
		if getErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("server did not respond 200 OK on %s", healthURL)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit on clean SIGTERM = %d, want 0 (stderr=%q)", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for SIGTERM shutdown")
	}
}

func TestShutdownServerLogsErrorAndCloses(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}),
	}
	errCh := make(chan error, 1)
	go func() {
		if serr := srv.Serve(ln); serr != nil && serr != http.ErrServerClosed {
			errCh <- serr
		}
		close(errCh)
	}()
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/", http.NoBody)
		if reqErr != nil {
			return
		}
		resp, getErr := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if getErr == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	err = shutdownServer(t.Context(), srv, errCh, logger, 5*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "graceful shutdown") {
		t.Fatalf("expected graceful shutdown error, got %v", err)
	}
	if !strings.Contains(logs.String(), "graceful shutdown failed") {
		t.Fatalf("expected logged shutdown error, got %q", logs.String())
	}
	select {
	case <-reqDone:
	case <-time.After(2 * time.Second):
		t.Fatal("hanging request was not closed on shutdown timeout")
	}
}
