package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultTemplatesDir is the repository-relative path containing templ sources.
const DefaultTemplatesDir = "internal/templates"

func copyTemplSources(srcRoot, destRoot *os.Root) (stems []string, generated map[string]struct{}, err error) {
	entries, err := os.ReadDir(srcRoot.Name())
	if err != nil {
		return nil, nil, fmt.Errorf("read templates directory: %w", err)
	}
	generated = map[string]struct{}{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if stem, ok := strings.CutSuffix(name, ".templ"); ok {
			data, err := srcRoot.ReadFile(name)
			if err != nil {
				return nil, nil, fmt.Errorf("read %s: %w", name, err)
			}
			if err := destRoot.WriteFile(name, data, 0o600); err != nil {
				return nil, nil, fmt.Errorf("stage %s: %w", name, err)
			}
			stems = append(stems, stem)
		} else if stem, ok := strings.CutSuffix(name, "_templ.go"); ok {
			generated[stem] = struct{}{}
		}
	}
	return stems, generated, nil
}

func compareGeneratedTempl(srcRoot, destRoot *os.Root, stems []string, existingGen map[string]struct{}) ([]string, error) {
	var drifted []string
	for _, stem := range stems {
		delete(existingGen, stem)
		genName := stem + "_templ.go"
		want, err := destRoot.ReadFile(genName)
		if err != nil {
			return nil, fmt.Errorf("read generated %s: %w", genName, err)
		}
		got, err := srcRoot.ReadFile(genName)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				drifted = append(drifted, genName+" (missing)")
				continue
			}
			return nil, fmt.Errorf("read checked-in %s: %w", genName, err)
		}
		if !bytes.Equal(got, want) {
			drifted = append(drifted, genName+" (out of date)")
		}
	}
	for orphan := range existingGen {
		drifted = append(drifted, orphan+"_templ.go (orphan)")
	}
	slices.Sort(drifted)
	return drifted, nil
}

// CheckTempl verifies checked-in *_templ.go files match fresh `templ generate` output without mutating the workspace.
func CheckTempl(ctx context.Context, repoRoot, relDir string) error {
	if repoRoot == "" {
		repoRoot = "."
	}
	if relDir == "" {
		relDir = DefaultTemplatesDir
	}
	cleanRel := filepath.Clean(relDir)
	if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("templates path %q must stay inside repository root", relDir)
	}
	srcDir := filepath.Join(repoRoot, cleanRel)
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return fmt.Errorf("open templates directory %q: %w", srcDir, err)
	}
	defer func() { _ = srcRoot.Close() }()

	scratch, err := os.MkdirTemp("", "check-templ-*")
	if err != nil {
		return fmt.Errorf("create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	stagedDir := filepath.Join(scratch, cleanRel)
	if err := os.MkdirAll(stagedDir, 0o750); err != nil {
		return fmt.Errorf("prepare temp templates directory: %w", err)
	}
	destRoot, err := os.OpenRoot(stagedDir)
	if err != nil {
		return fmt.Errorf("open temp templates directory: %w", err)
	}
	defer func() { _ = destRoot.Close() }()

	stems, existingGen, err := copyTemplSources(srcRoot, destRoot)
	if err != nil {
		return err
	}
	if len(stems) == 0 {
		return fmt.Errorf("no .templ files found in %q", srcDir)
	}

	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "templ", "generate")
	cmd.Dir = scratch
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("templ generate failed: %w: %s", err, strings.TrimSpace(string(out)))
	}

	drifted, err := compareGeneratedTempl(srcRoot, destRoot, stems, existingGen)
	if err != nil {
		return err
	}
	if len(drifted) > 0 {
		return fmt.Errorf("generated templ files differ from %s: %s; run `mise run format:templ`", cleanRel, strings.Join(drifted, ", "))
	}
	return nil
}
