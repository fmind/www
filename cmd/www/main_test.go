package main

import (
	"context"
	"net"
	"strconv"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/fmind/www/internal/site"
)

func TestConfigFromCLIAndIPv6Addr(t *testing.T) {
	t.Parallel()
	var cfg site.Config
	var err error
	cmd := &cli.Command{
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "host"},
			&cli.IntFlag{Name: "port"},
			&cli.StringFlag{Name: "environment"},
			&cli.StringFlag{Name: "project"},
		},
		Action: func(_ context.Context, c *cli.Command) error {
			// Invalid env PORT should be overridden by valid --port flag.
			cfg, err = configFromCLI(c, func(k string) (string, bool) {
				if k == "PORT" {
					return "not-a-number", true
				}
				return "", false
			})
			return err
		},
	}
	if runErr := cmd.Run(t.Context(), []string{"www", "--host", "::1", "--port", "8090", "--environment", "production"}); runErr != nil {
		t.Fatalf("expected valid CLI overrides to succeed, got %v", runErr)
	}
	if addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)); addr != "[::1]:8090" {
		t.Fatalf("unexpected IPv6 listen addr: %q", addr)
	}

	// Invalid CLI --port must fail closed.
	bad := &cli.Command{
		Flags: []cli.Flag{&cli.IntFlag{Name: "port"}},
		Action: func(_ context.Context, c *cli.Command) error {
			_, e := configFromCLI(c, func(string) (string, bool) { return "", false })
			return e
		},
	}
	if runErr := bad.Run(t.Context(), []string{"www", "--port", "99999"}); runErr == nil {
		t.Fatal("expected invalid --port to fail validation")
	}
}
