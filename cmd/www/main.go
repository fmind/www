// Command www serves the www.fmind.dev portfolio, articles, news, decision tools, and MCP server.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"sync/atomic"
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
		Name:           "www",
		Usage:          "Serve www.fmind.dev portfolio, articles, news, decision tools, and MCP server",
		Version:        resolveVersion(),
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		OnUsageError: func(_ context.Context, _ *cli.Command, err error, _ bool) error {
			return cli.Exit(err, 2)
		},
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "host",
				Usage:       "Bind host address",
				DefaultText: "127.0.0.1",
				Sources:     cli.EnvVars("HOST"),
			},
			&cli.IntFlag{
				Name:        "port",
				Usage:       "Bind TCP port",
				DefaultText: "8080",
				Sources:     cli.EnvVars("PORT"),
			},
			&cli.StringFlag{
				Name:        "environment",
				Usage:       "Runtime environment (development or production)",
				DefaultText: "development",
				Sources:     cli.EnvVars("ENVIRONMENT"),
			},
			&cli.StringFlag{
				Name:    "project",
				Usage:   "Google Cloud project ID for Cloud Logging trace correlation",
				Sources: cli.EnvVars("GOOGLE_CLOUD_PROJECT"),
			},
		},
		Action: func(ctx context.Context, c *cli.Command) error {
			if c.NArg() > 0 {
				return cli.Exit(fmt.Errorf("unexpected arguments: %v", c.Args().Slice()), 2)
			}
			return action(ctx, c)
		},
	}
}

func signalContext() (context.Context, func(), func() int) {
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	var code atomic.Int32
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGTERM {
				code.Store(143)
			} else {
				code.Store(130)
			}
			cancel()
		case <-done:
		}
	}()
	stop := func() {
		signal.Stop(sigCh)
		close(done)
		cancel()
	}
	return ctx, stop, func() int { return int(code.Load()) }
}

func run(args []string, stdout, stderr io.Writer) int {
	cmd := newCommand(runServer)
	cmd.Writer = stdout
	cmd.ErrWriter = stderr
	ctx, stop, sigCode := signalContext()
	err := cmd.Run(ctx, args)
	stop()
	if errors.Is(err, syscall.EPIPE) {
		return 0
	}
	if code := sigCode(); code != 0 {
		return code
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "www: %v\n", err)
		if exitCoder, ok := errors.AsType[cli.ExitCoder](err); ok {
			return exitCoder.ExitCode()
		}
		return 1
	}
	return 0
}

func main() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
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
