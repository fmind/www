// Command www-ops runs deployment, verification, news, and CI checks for www.fmind.dev.
package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/urfave/cli/v3"

	"github.com/fmind/www/internal/ops"
	"github.com/fmind/www/internal/site"
)

func newCommand() *cli.Command {
	return &cli.Command{
		Name:  "www-ops",
		Usage: "Repository operations, deployment, verification, news, and CI checks for www.fmind.dev",
		Commands: []*cli.Command{
			{
				Name:      "deploy",
				Usage:     "Gate, deploy, and verify one immutable Artifact Registry digest on Cloud Run",
				ArgsUsage: "<digest-ref> <commit-sha>",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "check-head", Usage: "Check whether GITHUB_SHA is still main HEAD"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.Bool("check-head") {
						return ops.CheckMainHead(ctx, os.Getenv)
					}
					if c.NArg() != 2 {
						return errors.New("usage: www-ops deploy <digest-ref> <commit-sha> | --check-head")
					}
					target, err := ops.TargetFromEnv(os.Getenv)
					if err != nil {
						return err
					}
					return ops.Deploy(ctx, c.Args().Get(0), c.Args().Get(1), target, nil)
				},
			},
			{
				Name:  "verify-deployment",
				Usage: "Verify IMAGE_REF and GITHUB_SHA own ready production traffic and public health/MCP",
				Action: func(ctx context.Context, _ *cli.Command) error {
					return ops.VerifyDeployment(ctx, os.Getenv)
				},
			},
			{
				Name:  "scan-deployed",
				Usage: "Resolve and scan every serving or tagged Cloud Run revision with Trivy",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "output-dir", Value: "tmp/security", Usage: "Evidence output directory"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					target, err := ops.TargetFromEnv(os.Getenv)
					if err != nil {
						return err
					}
					return ops.ScanDeployedRevisions(ctx, target, c.String("output-dir"), nil)
				},
			},
			{
				Name:      "image-smoke",
				Usage:     "Smoke-test an OCI image archive or remote reference in read-only nonroot mode",
				ArgsUsage: "[target]",
				Action: func(ctx context.Context, c *cli.Command) error {
					if err := ops.SmokeImage(ctx, c.Args().First()); err != nil {
						return err
					}
					_, err := fmt.Fprintln(c.Root().Writer, "production image runtime smoke passed")
					return err
				},
			},
			{
				Name:  "lighthouse",
				Usage: "Run the strict Lighthouse qualification matrix",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "base-url", Usage: "Candidate origin URL"},
					&cli.BoolFlag{Name: "local", Usage: "Start a local Go server on :8098 and audit it"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					local := c.Bool("local")
					baseURL := c.String("base-url")
					if local == (baseURL != "") {
						return errors.New("specify exactly one of --base-url or --local")
					}
					return ops.RunLighthouse(ctx, baseURL, local)
				},
			},
			{
				Name:  "analytics",
				Usage: "Collect bounded website analytics from BigQuery day partitions",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "days", Value: 7, Usage: "Window length in days (1..89)"},
					&cli.StringFlag{Name: "end-date", Usage: "Exclusive local date YYYY-MM-DD"},
					&cli.StringFlag{Name: "timezone", Value: "Europe/Paris", Usage: "IANA timezone"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					return ops.RunAnalytics(ctx, c.Int("days"), c.String("end-date"), c.String("timezone"))
				},
			},
			newsCommand(),
			{
				Name:      "assets-manifest",
				Usage:     "Write the deterministic SHA-256 static asset manifest JSON",
				ArgsUsage: "<static-dir> <manifest-path>",
				Action: func(_ context.Context, c *cli.Command) error {
					if c.NArg() != 2 {
						return errors.New("usage: www-ops assets-manifest <static-dir> <manifest-path>")
					}
					return site.WriteStaticManifest(c.Args().Get(0), c.Args().Get(1))
				},
			},
			{
				Name:  "check-images",
				Usage: "Verify static/img/articles against assets/image-derivatives.json",
				Action: func(_ context.Context, _ *cli.Command) error {
					return ops.CheckImageDerivatives(ops.ArticleImageRoot, ops.DerivativeLockPath)
				},
			},
			{
				Name:      "check-templ",
				Usage:     "Verify generated *_templ.go files match internal/templates/*.templ without modifying files",
				ArgsUsage: "[templates-dir]",
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() > 1 {
						return errors.New("usage: www-ops check-templ [templates-dir]")
					}
					return ops.CheckTempl(ctx, "", c.Args().First())
				},
			},
			{
				Name:      "version",
				Usage:     "Print the canonical application version from server.json",
				ArgsUsage: "[server-json-path]",
				Action: func(_ context.Context, c *cli.Command) error {
					if c.NArg() > 1 {
						return errors.New("usage: www-ops version [server-json-path]")
					}
					ver, err := site.ReadServerVersion(c.Args().First())
					if err != nil {
						return err
					}
					_, err = fmt.Fprintln(c.Root().Writer, ver)
					return err
				},
			},
		},
	}
}

func main() {
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newCommand().Run(ctx, os.Args)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "www-ops: %v\n", err)
		os.Exit(1)
	}
}

func newsCommand() *cli.Command {
	return &cli.Command{
		Name:  "news",
		Usage: "Prepare, draft, or publish daily news editions",
		Commands: []*cli.Command{
			{
				Name:      "prepare",
				Usage:     "Clean, deduplicate, and fetch facts for pasted URLs",
				ArgsUsage: "URL...",
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() == 0 {
						return errors.New("expected at least one URL for news prepare")
					}
					res, err := ops.PrepareNews(ctx, c.Args().Slice(), "content/news")
					if err != nil {
						return err
					}
					raw, err := json.Marshal(res, json.Deterministic(true), jsontext.WithIndent("  "))
					if err != nil {
						return err
					}
					_, err = os.Stdout.Write(append(raw, '\n'))
					return err
				},
			},
			{
				Name:      "draft",
				Usage:     "Write and validate a draft edition from pasted URLs",
				ArgsUsage: "URL...",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "feedback", Usage: "Requested changes to the previous draft"},
					&cli.StringFlag{Name: "date", Usage: "Edition date YYYY-MM-DD"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() == 0 {
						return errors.New("expected at least one URL for news draft")
					}
					out, err := ops.DraftNews(ctx, c.Args().Slice(), c.String("feedback"), c.String("date"))
					if err != nil {
						return err
					}
					fmt.Println(out)
					return nil
				},
			},
			{
				Name:      "publish",
				Usage:     "Commit and push one draft edition on top of origin/main",
				ArgsUsage: "DRAFT_ID",
				Action: func(ctx context.Context, c *cli.Command) error {
					if c.NArg() != 1 {
						return errors.New("usage: www-ops news publish DRAFT_ID")
					}
					out, err := ops.PublishNews(ctx, c.Args().First())
					if err != nil {
						return err
					}
					fmt.Println(out)
					return nil
				},
			},
		},
	}
}
