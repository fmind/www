package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

var (
	goWeakeningPat     = regexp.MustCompile(`(?://|/\*)\s*nolint\b`)
	goTestWeakeningPat = regexp.MustCompile(`(?:\b[tbf]\.Skip(?:f|Now)?\s*\(|^\s*//go:build\b|^\s*//\s*\+build\b)`)
	goAssertPat        = regexp.MustCompile(`\bt\.(?:Error|Errorf|Fatal|Fatalf|Fail|FailNow)\s*\(`)
	lintCfgWeakening   = regexp.MustCompile(`\b(?:disable:|exclusions:|rules:|paths:|presets:|excludes:|default:\s*["']?none["']?\b|max-issues-per-linter:\s*[1-9]|max-same-issues:\s*[1-9]|nosec:\s*["']?false["']?\b|tests:\s*false\b|warn-unused:\s*false\b|allow-unused:\s*true\b|require-explanation:\s*false\b|require-specific:\s*false\b|check-type-assertions:\s*false\b|generated:\s*["']?lax["']?\b|issues-exit-code:\s*0\b)`)
	lintCfgRemovedItem = regexp.MustCompile(`^\s*-\s+["']?[a-z][a-z0-9-]+["']?(?:\s*(?:#.*)?)?$|nosec:\s*["']?true["']?`)
)

func recordAddedLine(curFile, body string, addAssert *int, hits *[]string) {
	if strings.HasSuffix(curFile, "_test.go") {
		if goAssertPat.MatchString(body) {
			*addAssert++
		}
		if goTestWeakeningPat.MatchString(body) {
			*hits = append(*hits, fmt.Sprintf("%s: +%s", curFile, strings.TrimSpace(body)))
		}
	}
	if curFile == ".golangci.yml" && lintCfgWeakening.MatchString(body) {
		*hits = append(*hits, fmt.Sprintf("%s: +%s", curFile, strings.TrimSpace(body)))
	} else if strings.HasSuffix(curFile, ".go") && goWeakeningPat.MatchString(body) {
		*hits = append(*hits, fmt.Sprintf("%s: +%s", curFile, strings.TrimSpace(body)))
	}
}

// AuditGoDiff inspects a unified git diff (-U0) for Go lint suppressions, skipped tests, build constraints, .golangci.yml weakenings, or net assertion drops.
func AuditGoDiff(diff string) []string {
	var hits []string
	type fileStat struct{ remAssert, addAssert int }
	counts := map[string]*fileStat{}
	getStat := func(f string) *fileStat {
		if st, ok := counts[f]; ok {
			return st
		}
		st := &fileStat{}
		counts[f] = st
		return st
	}
	curOld, curFile, inHunk := "", "", false
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			curOld, curFile, inHunk = "", "", false
		case !inHunk && strings.HasPrefix(line, "--- "):
			curOld = strings.TrimPrefix(line, "--- a/")
		case !inHunk && strings.HasPrefix(line, "+++ "):
			curFile = curOld
			if line != "+++ /dev/null" {
				curFile = strings.TrimPrefix(strings.TrimPrefix(line, "+++ b/"), "+++ ")
			}
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
		case inHunk && strings.HasPrefix(line, "-"):
			body := line[1:]
			if strings.HasSuffix(curFile, "_test.go") && goAssertPat.MatchString(body) {
				getStat(curFile).remAssert++
			}
			if curFile == ".golangci.yml" && lintCfgRemovedItem.MatchString(body) {
				hits = append(hits, fmt.Sprintf("%s: -%s", curFile, strings.TrimSpace(body)))
			}
		case inHunk && strings.HasPrefix(line, "+"):
			recordAddedLine(curFile, line[1:], &getStat(curFile).addAssert, &hits)
		}
	}
	for f, st := range counts {
		if st.remAssert > st.addAssert {
			hits = append(hits, fmt.Sprintf("%s: net assertion drop (%d removed, %d added)", f, st.remAssert, st.addAssert))
		}
	}
	return hits
}

func scanUntrackedGoTests(ctx context.Context) []string {
	untrackedOut, err := exec.CommandContext(ctx, "git", "ls-files", "-z", "-o", "--exclude-standard", "--", "*.go").Output()
	if err != nil {
		return nil
	}
	var hits []string
	for raw := range strings.SplitSeq(string(untrackedOut), "\x00") {
		if raw == "" {
			continue
		}
		content, rerr := os.ReadFile(raw) //nolint:gosec // G304: untracked path returned by git ls-files
		if rerr != nil {
			continue
		}
		isTest := strings.HasSuffix(raw, "_test.go")
		for i, line := range strings.Split(string(content), "\n") {
			if goWeakeningPat.MatchString(line) || (isTest && goTestWeakeningPat.MatchString(line)) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", raw, i+1, strings.TrimSpace(line)))
			}
		}
	}
	return hits
}

// ValidateDiffRef rejects empty or option-like Git refs.
func ValidateDiffRef(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", fmt.Errorf("invalid diff base ref %q", ref)
	}
	return trimmed, nil
}

// CheckTestDiff audits Go diff and untracked *.go files for test or lint weakening.
func CheckTestDiff(ctx context.Context, explicitBase string) error {
	base := resolveDiffBase(ctx, explicitBase)
	validBase, err := ValidateDiffRef(base)
	if err != nil {
		return err
	}
	mergeBase := validBase
	if out, err := exec.CommandContext(ctx, "git", "merge-base", "--end-of-options", validBase, "HEAD").Output(); err == nil { //nolint:gosec // validated git ref with --end-of-options
		if mb := strings.TrimSpace(string(out)); mb != "" && !strings.HasPrefix(mb, "-") {
			mergeBase = mb
		}
	}
	diffOut, err := exec.CommandContext(ctx, "git", "-c", "core.quotePath=false", "-c", "diff.mnemonicprefix=false", "-c", "diff.noprefix=false", "diff", "-U0", "--end-of-options", mergeBase, "--", "*.go", ".golangci.yml").Output() //nolint:gosec // validated git ref with --end-of-options
	if err != nil {
		return fmt.Errorf("git diff failed: %w", err)
	}
	hits := append(AuditGoDiff(string(diffOut)), scanUntrackedGoTests(ctx)...)
	if len(hits) > 0 {
		fmt.Fprintln(os.Stderr, "Test-weakening signals found:")
		for _, h := range hits {
			fmt.Fprintln(os.Stderr, "  - "+h)
		}
		return errors.New("test-weakening signals detected")
	}
	fmt.Printf("check-test-diff: clean against %s\n", validBase)
	return nil
}

func resolveDiffBase(ctx context.Context, explicitBase string) string {
	if base := strings.TrimSpace(explicitBase); base != "" {
		return base
	}
	if ghBase := strings.TrimSpace(os.Getenv("GITHUB_BASE_REF")); ghBase != "" {
		return "origin/" + ghBase
	}
	if exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", "origin/main").Run() == nil {
		return "origin/main"
	}
	return "HEAD"
}
