package ops

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseOutdatedMiseTools(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
		"opentofu": {"bump": "1.13.12", "latest": "1.13.13"},
		"npm:lighthouse": {"bump": "13.9.1", "latest": "13.9.1"},
		"hadolint": {"bump": "", "latest": "2.17.0"},
		"empty": {"bump": "", "latest": ""},
		"dprint": {"bump": "0.67.2", "latest": "0.67.2"}
	}`)
	got, err := ParseOutdatedMiseTools(raw, []string{" npm:lighthouse ", ""})
	if err != nil {
		t.Fatalf("ParseOutdatedMiseTools: %v", err)
	}
	want := []string{"dprint@0.67.2", "hadolint@2.17.0", "opentofu@1.13.12"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	empty, err := ParseOutdatedMiseTools([]byte(`{}`), nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty input got %v err=%v, want []", empty, err)
	}
	if _, err := ParseOutdatedMiseTools([]byte(`not-json`), nil); err == nil {
		t.Fatal("expected JSON parse error")
	}
}

func TestUpgradeMiseToolsWithDeps(t *testing.T) {
	t.Parallel()

	// No-op when nothing is outdated.
	var out bytes.Buffer
	var ran [][]string
	err := upgradeMiseToolsWithDeps(
		t.Context(),
		[]string{"npm:lighthouse"},
		func(context.Context, []string) ([]byte, error) {
			return []byte(`{"npm:lighthouse":{"bump":"13.9.1","latest":"13.9.1"}}`), nil
		},
		func(_ context.Context, args []string) int {
			ran = append(ran, slices.Clone(args))
			return 0
		},
		&out,
	)
	if err != nil || len(ran) != 0 || !strings.Contains(out.String(), "up to date") {
		t.Fatalf("no-op got err=%v ran=%v out=%q", err, ran, out.String())
	}

	// Capture error propagates.
	if err := upgradeMiseToolsWithDeps(
		t.Context(),
		nil,
		func(context.Context, []string) ([]byte, error) { return nil, errors.New("boom") },
		nil,
		&bytes.Buffer{},
	); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected capture error, got %v", err)
	}

	// Happy path locks bumped versions before installing.
	out.Reset()
	ran = nil
	capture := func(_ context.Context, args []string) ([]byte, error) {
		if !slices.Equal(args, []string{"mise", "outdated", "--bump", "--no-global", "--json"}) {
			t.Errorf("unexpected outdated command: %v", args)
		}
		return []byte(`{"opentofu":{"bump":"1.13.12"},"dprint":{"bump":"0.67.2"},"npm:lighthouse":{"bump":"13.9.1"}}`), nil
	}
	err = upgradeMiseToolsWithDeps(
		t.Context(),
		[]string{"npm:lighthouse"},
		capture,
		func(_ context.Context, args []string) int {
			ran = append(ran, slices.Clone(args))
			return 0
		},
		&out,
	)
	if err != nil {
		t.Fatalf("happy path failed: %v", err)
	}
	wantCmds := [][]string{
		{"mise", "lock", "--yes", "dprint@0.67.2", "opentofu@1.13.12"},
		{"mise", "install"},
	}
	if len(ran) != 2 || !slices.Equal(ran[0], wantCmds[0]) || !slices.Equal(ran[1], wantCmds[1]) {
		t.Fatalf("ran = %v, want %v", ran, wantCmds)
	}

	// Lock failure stops before install.
	ran = nil
	err = upgradeMiseToolsWithDeps(
		t.Context(),
		nil,
		func(context.Context, []string) ([]byte, error) { return []byte(`{"dprint":{"bump":"0.67.2"}}`), nil },
		func(_ context.Context, args []string) int {
			ran = append(ran, slices.Clone(args))
			return 1
		},
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "mise lock failed") || len(ran) != 1 {
		t.Fatalf("lock failure got err=%v ran=%v", err, ran)
	}

	// Install failure surfaces error.
	calls := 0
	err = upgradeMiseToolsWithDeps(
		t.Context(),
		nil,
		func(context.Context, []string) ([]byte, error) { return []byte(`{"dprint":{"bump":"0.67.2"}}`), nil },
		func(context.Context, []string) int {
			calls++
			if calls == 2 {
				return 3
			}
			return 0
		},
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "mise install failed") {
		t.Fatalf("install failure got err=%v", err)
	}
}
