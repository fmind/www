// Command www-ops runs deployment, verification, news, and CI checks for www.fmind.dev.
package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/urfave/cli/v3"

	"github.com/fmind/www/internal/ops"
	"github.com/fmind/www/internal/site"
)

func opsVersion() string {
	ver, err := site.ReadServerVersion("")
	if err != nil || ver == "" {
		return "dev"
	}
	return ver
}

func usageError(_ context.Context, _ *cli.Command, err error, _ bool) error {
	return cli.Exit(err, 2)
}

func requireNoArgs(c *cli.Command) error {
	if c.NArg() > 0 {
		return cli.Exit(fmt.Errorf("unexpected arguments: %v", c.Args().Slice()), 2)
	}
	return nil
}

func deployCommands() []*cli.Command {
	return []*cli.Command{
		{
			Name:         "check-head",
			Usage:        "Check whether GITHUB_SHA is still main HEAD",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				return ops.CheckMainHead(ctx, os.Getenv, c.Root().Writer)
			},
		},
		{
			Name:         "deploy",
			Usage:        "Gate, deploy, and verify one immutable Artifact Registry digest on Cloud Run",
			ArgsUsage:    "<digest-ref> <commit-sha>",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if c.NArg() != 2 {
					return cli.Exit(errors.New("usage: www-ops deploy <digest-ref> <commit-sha>"), 2)
				}
				target, err := ops.TargetFromEnv(os.Getenv)
				if err != nil {
					return err
				}
				return ops.Deploy(ctx, c.Args().Get(0), c.Args().Get(1), target, nil, c.Root().ErrWriter)
			},
		},
		{
			Name:         "rollback",
			Usage:        "Shift 100% traffic back to an existing ready Cloud Run revision",
			ArgsUsage:    "<revision>",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if c.NArg() != 1 {
					return cli.Exit(errors.New("usage: www-ops rollback <revision>"), 2)
				}
				target, err := ops.TargetFromEnv(os.Getenv)
				if err != nil {
					return err
				}
				return ops.Rollback(ctx, c.Args().First(), target, nil, c.Root().Writer)
			},
		},
		{
			Name:         "verify-deployment",
			Usage:        "Verify IMAGE_REF and GITHUB_SHA own ready production traffic and public health/MCP",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				return ops.VerifyDeployment(ctx, os.Getenv, c.Root().Writer)
			},
		},
		{
			Name:         "scan-deployed",
			Usage:        "Resolve and scan every serving or tagged Cloud Run revision with Trivy",
			OnUsageError: usageError,
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "output-dir", Value: "tmp/security", Usage: "Evidence output directory"},
			},
			Action: func(ctx context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				target, err := ops.TargetFromEnv(os.Getenv)
				if err != nil {
					return err
				}
				return ops.ScanDeployedRevisions(ctx, target, c.String("output-dir"), nil, c.Root().Writer, c.Root().ErrWriter)
			},
		},
	}
}

func repoCheckCommands() []*cli.Command {
	return []*cli.Command{
		{
			Name:         "assets-manifest",
			Usage:        "Write the deterministic SHA-256 static asset manifest JSON",
			ArgsUsage:    "<static-dir> <manifest-path>",
			OnUsageError: usageError,
			Action: func(_ context.Context, c *cli.Command) error {
				if c.NArg() != 2 {
					return cli.Exit(errors.New("usage: www-ops assets-manifest <static-dir> <manifest-path>"), 2)
				}
				return site.WriteStaticManifest(c.Args().Get(0), c.Args().Get(1))
			},
		},
		{
			Name:         "check-images",
			Usage:        "Verify static/img/articles against assets/image-derivatives.json",
			OnUsageError: usageError,
			Action: func(_ context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				return ops.CheckImageDerivatives(ops.ArticleImageRoot, ops.DerivativeLockPath, c.Root().Writer)
			},
		},
		{
			Name:         "check-templ",
			Usage:        "Verify generated *_templ.go files match internal/templates/*.templ without modifying files",
			ArgsUsage:    "[templates-dir]",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if c.NArg() > 1 {
					return cli.Exit(errors.New("usage: www-ops check-templ [templates-dir]"), 2)
				}
				return ops.CheckTempl(ctx, "", c.Args().First())
			},
		},
		{
			Name:         "version",
			Usage:        "Print the canonical application version from server.json",
			ArgsUsage:    "[server-json-path]",
			OnUsageError: usageError,
			Action: func(_ context.Context, c *cli.Command) error {
				if c.NArg() > 1 {
					return cli.Exit(errors.New("usage: www-ops version [server-json-path]"), 2)
				}
				ver, err := site.ReadServerVersion(c.Args().First())
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(c.Root().Writer, ver)
				return err
			},
		},
	}
}

func newCommand() *cli.Command {
	cmds := make([]*cli.Command, 0, 13)
	cmds = append(cmds, deployCommands()...)
	cmds = append(cmds,
		&cli.Command{
			Name:         "image-smoke",
			Usage:        "Smoke-test an OCI image archive or remote reference in read-only nonroot mode",
			ArgsUsage:    "[target]",
			OnUsageError: usageError,
			Action: func(ctx context.Context, c *cli.Command) error {
				if c.NArg() > 1 {
					return cli.Exit(errors.New("usage: www-ops image-smoke [target]"), 2)
				}
				if err := ops.SmokeImage(ctx, c.Args().First()); err != nil {
					return err
				}
				_, err := fmt.Fprintln(c.Root().Writer, "production image runtime smoke passed")
				return err
			},
		},
		&cli.Command{
			Name:         "lighthouse",
			Usage:        "Run the strict Lighthouse qualification matrix",
			OnUsageError: usageError,
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "base-url", Usage: "Candidate origin URL"},
				&cli.BoolFlag{Name: "local", Usage: "Start a local Go server on :8098 and audit it"},
			},
			Action: func(ctx context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				local := c.Bool("local")
				baseURL := c.String("base-url")
				if local == (baseURL != "") {
					return cli.Exit(errors.New("specify exactly one of --base-url or --local"), 2)
				}
				return ops.RunLighthouse(ctx, baseURL, local, c.Root().Writer, c.Root().ErrWriter)
			},
		},
		&cli.Command{
			Name:         "analytics",
			Usage:        "Collect bounded website analytics from BigQuery day partitions",
			OnUsageError: usageError,
			Flags: []cli.Flag{
				&cli.IntFlag{Name: "days", Value: 7, Usage: "Window length in days (1..89)"},
				&cli.StringFlag{Name: "end-date", Usage: "Exclusive local date YYYY-MM-DD"},
				&cli.StringFlag{Name: "timezone", Value: "Europe/Paris", Usage: "IANA timezone"},
			},
			Action: func(ctx context.Context, c *cli.Command) error {
				if err := requireNoArgs(c); err != nil {
					return err
				}
				return ops.RunAnalytics(ctx, c.Int("days"), c.String("end-date"), c.String("timezone"), c.Root().Writer)
			},
		},
		newsCommand(),
	)
	cmds = append(cmds, repoCheckCommands()...)
	return &cli.Command{
		Name:           "www-ops",
		Usage:          "Repository operations, deployment, verification, news, and CI checks for www.fmind.dev",
		Version:        opsVersion(),
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		OnUsageError:   usageError,
		Action:         subcommandFallback,
		Commands:       cmds,
	}
}

func subcommandFallback(_ context.Context, c *cli.Command) error {
	if c.NArg() > 0 {
		return cli.Exit(fmt.Errorf("unknown command %q", c.Args().First()), 2)
	}
	return cli.ShowSubcommandHelp(c)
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
			signal.Stop(sigCh)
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

func resolveExit(err error, sigCode int, stderr io.Writer) int {
	if errors.Is(err, syscall.EPIPE) {
		return 0
	}
	if sigCode != 0 {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			_, _ = fmt.Fprintf(stderr, "www-ops: %v\n", err)
		}
		return sigCode
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "www-ops: %v\n", err)
		if exitCoder, ok := errors.AsType[cli.ExitCoder](err); ok {
			return exitCoder.ExitCode()
		}
		return 1
	}
	return 0
}

func run(args []string, stdout, stderr io.Writer) int {
	cmd := newCommand()
	cmd.Writer = stdout
	cmd.ErrWriter = stderr
	ctx, stop, sigCode := signalContext()
	err := cmd.Run(ctx, args)
	stop()
	return resolveExit(err, sigCode(), stderr)
}

func main() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
}

func newsCommand() *cli.Command {
	return &cli.Command{
		Name:         "news",
		Usage:        "Prepare, draft, or publish daily news editions",
		OnUsageError: usageError,
		Action:       subcommandFallback,
		Commands: []*cli.Command{
			{
				Name:         "prepare",
				Usage:        "Clean, deduplicate, and fetch facts for pasted URLs",
				ArgsUsage:    "URL...",
				OnUsageError: usageError,
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() == 0 {
						return cli.Exit(errors.New("expected at least one URL for news prepare"), 2)
					}
					res, err := ops.PrepareNews(ctx, c.Args().Slice(), "content/news")
					if err != nil {
						return err
					}
					raw, err := json.Marshal(res, json.Deterministic(true), jsontext.WithIndent("  "))
					if err != nil {
						return err
					}
					_, err = c.Root().Writer.Write(append(raw, '\n'))
					return err
				},
			},
			{
				Name:         "draft",
				Usage:        "Write and validate a draft edition from pasted URLs",
				ArgsUsage:    "URL...",
				OnUsageError: usageError,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "feedback", Usage: "Requested changes to the previous draft"},
					&cli.StringFlag{Name: "date", Usage: "Edition date YYYY-MM-DD"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() == 0 {
						return cli.Exit(errors.New("expected at least one URL for news draft"), 2)
					}
					out, err := ops.DraftNews(ctx, c.Args().Slice(), c.String("feedback"), c.String("date"))
					if err != nil {
						return err
					}
					_, err = fmt.Fprintln(c.Root().Writer, out)
					return err
				},
			},
			{
				Name:         "publish",
				Usage:        "Commit and push one draft edition on top of origin/main",
				ArgsUsage:    "DRAFT_ID",
				OnUsageError: usageError,
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() != 1 {
						return cli.Exit(errors.New("usage: www-ops news publish DRAFT_ID"), 2)
					}
					out, err := ops.PublishNews(ctx, c.Args().First())
					if err != nil {
						return err
					}
					_, err = fmt.Fprintln(c.Root().Writer, out)
					return err
				},
			},
		},
	}
}
