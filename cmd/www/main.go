// Command www serves the www.fmind.dev portfolio, articles, news, decision tools, and MCP server.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/fmind/www/internal/server"
	"github.com/fmind/www/internal/site"
)

var version = "dev"

func resolveVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func configFromCLI(c *cli.Command, fallback func(string) (string, bool)) (site.Config, error) {
	if fallback == nil {
		fallback = os.LookupEnv
	}
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOST":
			if c.IsSet("host") {
				return c.String("host"), true
			}
		case "PORT":
			if c.IsSet("port") {
				return strconv.Itoa(c.Int("port")), true
			}
		case "ENVIRONMENT":
			if c.IsSet("environment") {
				return c.String("environment"), true
			}
		case "GOOGLE_CLOUD_PROJECT":
			if c.IsSet("project") {
				return c.String("project"), true
			}
		}
		return fallback(key)
	}
	return site.LoadConfig(lookup)
}

func newCommand(action cli.ActionFunc) *cli.Command {
	if action == nil {
		action = runServer
	}
	return &cli.Command{
		Name:    "www",
		Usage:   "Serve www.fmind.dev portfolio, articles, news, decision tools, and MCP server",
		Version: resolveVersion(),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "host",
				Usage:   "Bind host address",
				Sources: cli.EnvVars("HOST"),
			},
			&cli.IntFlag{
				Name:    "port",
				Usage:   "Bind TCP port",
				Sources: cli.EnvVars("PORT"),
			},
			&cli.StringFlag{
				Name:    "environment",
				Usage:   "Runtime environment (development or production)",
				Sources: cli.EnvVars("ENVIRONMENT"),
			},
			&cli.StringFlag{
				Name:    "project",
				Usage:   "Google Cloud project ID for Cloud Logging trace correlation",
				Sources: cli.EnvVars("GOOGLE_CLOUD_PROJECT"),
			},
		},
		Action: action,
	}
}

func main() {
	if err := newCommand(runServer).Run(context.Background(), os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "www: %v\n", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context, c *cli.Command) error {
	cfg, err := configFromCLI(c, os.LookupEnv)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	resolvedVersion := resolveVersion()
	logger := site.ConfigureLogging(cfg, nil)
	app, err := server.New(cfg, server.Options{
		Version: resolvedVersion,
		Logger:  logger,
	})
	if err != nil {
		return fmt.Errorf("initialize app: %w", err)
	}
	defer func() { _ = app.Close() }()

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler:           app.Handler(),
		Protocols:         protocols,
		MaxHeaderBytes:    1 << 20,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.InfoContext(ctx, "server listening", "addr", srv.Addr, "environment", string(cfg.Environment), "version", resolvedVersion)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}
