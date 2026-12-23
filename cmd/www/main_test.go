package main

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"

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
