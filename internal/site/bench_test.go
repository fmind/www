package site

import (
	"path/filepath"
	"testing"
)

func BenchmarkSearchIndex(b *testing.B) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		b.Fatal(err)
	}
	staticDir := filepath.Join(root, "static")
	assets, err := LoadApplicationAssets(staticDir)
	if err != nil {
		b.Fatal(err)
	}
	col, err := LoadArticles(filepath.Join(root, "content/articles"), staticDir, assets.ImageSizes, assets.Files)
	if err != nil {
		b.Fatal(err)
	}
	idx := NewSearchIndex(VisibleArticles(col.All, false))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = idx.Search("kubeflow")
	}
}
