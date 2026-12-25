package ops

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/image/webp"

	"github.com/fmind/www/internal/site"
)

const (
	// ArticleImageRoot is the public article image directory.
	ArticleImageRoot = "static/img/articles"
	// DerivativeLockPath is the checked-in derivative lockfile.
	DerivativeLockPath = "assets/image-derivatives.json"
	expectedLockVer    = 2
	expectedAlgorithm  = "pillow-webp-bicubic-no-upscale-v1"
	expectedMethod     = 6
	expectedQuality    = 75
)

var hexSHA256Pat = regexp.MustCompile(`^[0-9a-f]{64}$`)

type lockRecipe struct {
	Algorithm string `json:"algorithm"`
	Method    int    `json:"method"`
	Quality   int    `json:"quality"`
}

type lockEntry struct {
	SHA256  string            `json:"sha256"`
	Targets map[string]string `json:"targets"`
}

type lockDocument struct {
	Version int                  `json:"version"`
	Recipe  lockRecipe           `json:"recipe"`
	Widths  []int                `json:"widths"`
	Sources map[string]lockEntry `json:"sources"`
}

func requireReadableNonExec(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("inspect %q: %w", p, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q must be a regular file", p)
	}
	perm := info.Mode().Perm()
	if perm&0o444 != 0o444 || perm&0o111 != 0 {
		return fmt.Errorf("mode for %q must be readable by all and non-executable, got %04o", p, perm)
	}
	return nil
}

func isSourceImage(rel string) bool {
	ext := strings.ToLower(path.Ext(rel))
	if !slices.Contains(site.SourceExtensions, ext) {
		return false
	}
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	for _, w := range site.DerivativeWidths {
		if strings.HasSuffix(stem, fmt.Sprintf("-%d", w)) {
			return false
		}
	}
	return true
}

func eligibleWidths(rel string, srcWidth int) []int {
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	isCover := stem == "cover"
	var out []int
	for _, w := range site.DerivativeWidths {
		if srcWidth > w || (w == site.CardCoverWidth && isCover) {
			out = append(out, w)
		}
	}
	return out
}

func derivativeSize(sw, sh, w int) (width, height int) {
	if sw <= w {
		return sw, sh
	}
	return w, sh * w / sw
}

type expectedTargetSpec struct {
	full   string
	w, h   int
	digest string
}

func scanArticleImageTree(rootDir string) (sources, targets map[string]string, err error) {
	allowedMedia := append(slices.Clone(site.SourceExtensions), ".mp4")
	sources = map[string]string{}
	targets = map[string]string{}
	seenStems := map[string]string{}
	err = filepath.WalkDir(rootDir, func(full string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(rootDir, full)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.Count(rel, "/") != 1 {
			return fmt.Errorf("unexpected article image layout entry %q", rel)
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("expected regular file at %q", full)
		}
		ext := strings.ToLower(path.Ext(rel))
		if !slices.Contains(allowedMedia, ext) {
			return fmt.Errorf("unexpected article media file %q", full)
		}
		if slices.Contains(site.SourceExtensions, ext) {
			if isSourceImage(rel) {
				stemKey := strings.ToLower(path.Dir(rel) + "/" + strings.TrimSuffix(path.Base(rel), path.Ext(rel)))
				if prev, exists := seenStems[stemKey]; exists {
					return fmt.Errorf("case-insensitive source stem collision between %q and %q", prev, rel)
				}
				seenStems[stemKey] = rel
				sources[rel] = full
			} else {
				targets[rel] = full
			}
		}
		return nil
	})
	return sources, targets, err
}

func verifyOneLockSource(imgRoot *os.Root, rootDir, name, full string, entry lockEntry, expected map[string]expectedTargetSpec) error {
	if !hexSHA256Pat.MatchString(entry.SHA256) {
		return fmt.Errorf("invalid source digest for %q", name)
	}
	if err := requireReadableNonExec(full); err != nil {
		return err
	}
	data, err := imgRoot.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != entry.SHA256 {
		return fmt.Errorf("source digest differs from lock for %q; run `mise run build:images`", full)
	}
	size, err := site.ImageDimensionsFromReader(bytes.NewReader(data), full)
	if err != nil {
		return fmt.Errorf("inspect dimensions of %q: %w", full, err)
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	wantMap := map[string]int{}
	for _, w := range eligibleWidths(name, size.Width) {
		wantMap[fmt.Sprintf("%s-%d.webp", stem, w)] = w
	}
	for tName := range wantMap {
		if _, ok := entry.Targets[tName]; !ok {
			return fmt.Errorf("derivative target absent from lock: %q", tName)
		}
	}
	for tName, tDigest := range entry.Targets {
		w, ok := wantMap[tName]
		if !ok {
			return fmt.Errorf("obsolete derivative target remains in lock: %q", tName)
		}
		if !hexSHA256Pat.MatchString(tDigest) {
			return fmt.Errorf("invalid target digest for %q", tName)
		}
		tw, th := derivativeSize(size.Width, size.Height, w)
		expected[tName] = expectedTargetSpec{full: filepath.Join(rootDir, filepath.FromSlash(tName)), w: tw, h: th, digest: tDigest}
	}
	return nil
}

func verifyLockSources(imgRoot *os.Root, rootDir string, doc lockDocument, actualSources map[string]string) (map[string]expectedTargetSpec, error) {
	for name := range doc.Sources {
		if _, ok := actualSources[name]; !ok {
			return nil, fmt.Errorf("missing source image %q", filepath.Join(rootDir, name))
		}
	}
	for name, full := range actualSources {
		if _, ok := doc.Sources[name]; !ok {
			return nil, fmt.Errorf("unexpected source image %q", full)
		}
	}
	expected := map[string]expectedTargetSpec{}
	for name, entry := range doc.Sources {
		if err := verifyOneLockSource(imgRoot, rootDir, name, actualSources[name], entry, expected); err != nil {
			return nil, err
		}
	}
	return expected, nil
}

func verifyLockTargets(imgRoot *os.Root, rootDir string, expected map[string]expectedTargetSpec, actualTargets map[string]string) error {
	for tName := range expected {
		if _, ok := actualTargets[tName]; !ok {
			return fmt.Errorf("missing derivative target %q", filepath.Join(rootDir, tName))
		}
	}
	for tName, full := range actualTargets {
		if _, ok := expected[tName]; !ok {
			return fmt.Errorf("unexpected derivative target %q", full)
		}
	}
	for tName, spec := range expected {
		if err := requireReadableNonExec(spec.full); err != nil {
			return err
		}
		data, err := imgRoot.ReadFile(filepath.FromSlash(tName))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != spec.digest {
			return fmt.Errorf("target digest differs from lock for %q; run `mise run build:images`", spec.full)
		}
		cfg, err := webp.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("derivative target %q is not valid WebP: %w", tName, err)
		}
		if cfg.Width != spec.w || cfg.Height != spec.h {
			return fmt.Errorf("derivative target %q must be %dx%d, got %dx%d", tName, spec.w, spec.h, cfg.Width, cfg.Height)
		}
	}
	return nil
}

// CheckImageDerivatives validates static/img/articles against assets/image-derivatives.json.
func CheckImageDerivatives(rootDir, lockPath string, out io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	if err := requireReadableNonExec(lockPath); err != nil {
		return err
	}
	rawLock, err := os.ReadFile(lockPath) //nolint:gosec // G304: caller provides validated lockfile path
	if err != nil {
		return err
	}
	var doc lockDocument
	if err := json.Unmarshal(rawLock, &doc, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("parse %s: %w", lockPath, err)
	}
	if doc.Version != expectedLockVer {
		return fmt.Errorf("lock version %d != %d", doc.Version, expectedLockVer)
	}
	if doc.Recipe.Algorithm != expectedAlgorithm || doc.Recipe.Method != expectedMethod || doc.Recipe.Quality != expectedQuality {
		return errors.New("encoder recipe differs from derivative lock; run `mise run build:images`")
	}
	if !slices.Equal(doc.Widths, site.DerivativeWidths) {
		return fmt.Errorf("derivative widths %v differ from expected %v", doc.Widths, site.DerivativeWidths)
	}
	actualSources, actualTargets, err := scanArticleImageTree(rootDir)
	if err != nil {
		return err
	}
	imgRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open image root %q: %w", rootDir, err)
	}
	defer func() { _ = imgRoot.Close() }()
	expectedTargets, err := verifyLockSources(imgRoot, rootDir, doc, actualSources)
	if err != nil {
		return err
	}
	if err := verifyLockTargets(imgRoot, rootDir, expectedTargets, actualTargets); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "image derivatives: %d sources and %d targets verified (%v px, q%d)\n", len(actualSources), len(expectedTargets), site.DerivativeWidths, expectedQuality)
	return err
}
