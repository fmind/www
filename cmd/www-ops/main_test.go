package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fmind/www/internal/site"
)

func TestAssetsManifestHelper(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	manifest := filepath.Join(t.TempDir(), "static-hashes.json")
	if err := site.WriteStaticManifest(dir, manifest); err != nil {
		t.Fatalf("WriteStaticManifest: %v", err)
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
}
