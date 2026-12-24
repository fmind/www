package ops

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// OutdatedMiseTool holds the bump and latest versions emitted by `mise outdated --json`.
type OutdatedMiseTool struct {
	Bump   string `json:"bump"`
	Latest string `json:"latest"`
}

// ParseOutdatedMiseTools converts `mise outdated --bump --no-global --json` output into sorted tool@version specs.
func ParseOutdatedMiseTools(raw []byte, exclude []string) ([]string, error) {
	var outdated map[string]OutdatedMiseTool
	if err := json.Unmarshal(raw, &outdated); err != nil {
		return nil, fmt.Errorf("parse mise outdated JSON: %w", err)
	}
	excluded := make(map[string]struct{}, len(exclude))
	for _, name := range exclude {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			excluded[trimmed] = struct{}{}
		}
	}
	specs := make([]string, 0, len(outdated))
	for name, entry := range outdated {
		if _, skip := excluded[name]; skip {
			continue
		}
		version := strings.TrimSpace(entry.Bump)
		if version == "" {
			version = strings.TrimSpace(entry.Latest)
		}
		if version == "" {
			continue
		}
		specs = append(specs, name+"@"+version)
	}
	slices.Sort(specs)
	return specs, nil
}

// UpgradeMiseTools locks bumped project mise tool versions before installing them under locked mode.
func UpgradeMiseTools(ctx context.Context, exclude []string, out io.Writer) error {
	captureStdout := func(c context.Context, argv []string) ([]byte, error) {
		if len(argv) != 5 || argv[0] != "mise" || argv[1] != "outdated" || argv[2] != "--bump" || argv[3] != "--no-global" || argv[4] != "--json" {
			return nil, fmt.Errorf("unexpected outdated command: %v", argv)
		}
		cmd := exec.CommandContext(c, "mise", "outdated", "--bump", "--no-global", "--json")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return nil, fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, msg)
			}
			return nil, fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
		}
		return stdout, nil
	}
	return upgradeMiseToolsWithDeps(ctx, exclude, captureStdout, defaultCmdRunner, out)
}

func upgradeMiseToolsWithDeps(
	ctx context.Context,
	exclude []string,
	captureFn func(context.Context, []string) ([]byte, error),
	runFn CmdRunner,
	out io.Writer,
) error {
	if captureFn == nil {
		return errors.New("capture function must not be nil")
	}
	if runFn == nil {
		runFn = defaultCmdRunner
	}
	if out == nil {
		out = os.Stdout
	}
	raw, err := captureFn(ctx, []string{"mise", "outdated", "--bump", "--no-global", "--json"})
	if err != nil {
		return fmt.Errorf("check outdated mise tools: %w", err)
	}
	specs, err := ParseOutdatedMiseTools(raw, exclude)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		_, err = fmt.Fprintln(out, "all mise tools are up to date")
		return err
	}
	lockCmd := append([]string{"mise", "lock", "--yes"}, specs...)
	if rc := runFn(ctx, lockCmd); rc != 0 {
		return fmt.Errorf("mise lock failed (exit %d)", rc)
	}
	if rc := runFn(ctx, []string{"mise", "install"}); rc != 0 {
		return fmt.Errorf("mise install failed (exit %d)", rc)
	}
	_, err = fmt.Fprintf(out, "upgraded mise tools: %s\n", strings.Join(specs, ", "))
	return err
}
