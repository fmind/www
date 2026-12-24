package site

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF config decoder
	_ "image/jpeg" // register JPEG config decoder
	_ "image/png"  // register PNG config decoder
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	_ "golang.org/x/image/webp" // register WebP config decoder
)

// StylesheetPath is the content-addressed stylesheet route.
const StylesheetPath = "/styles.css"

// StaticManifest is the build-time hash/dimension manifest beside static/.
const StaticManifest = "static-hashes.json"

// StaticResponse holds an in-memory root file payload and its content type.
type StaticResponse struct {
	ContentType string
	Body        []byte
}

// ImageSize holds pixel width and height for a raster image or MP4 video.
type ImageSize struct {
	Width  int
	Height int
}

// ManifestEntry records one static file's short hash, byte size, and optional media dimensions.
type ManifestEntry struct {
	Hash   string `json:"hash"`
	Size   int64  `json:"size"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ApplicationAssets is the immutable startup inventory of static files and stylesheet.
type ApplicationAssets struct {
	RootFiles        map[string]StaticResponse
	Hashes           map[string]string
	Stylesheet       string
	StylesheetDigest string
	ImageSizes       map[string]ImageSize
	Files            map[string]string
}

// StylesheetURL returns the versioned immutable URL for /styles.css.
func (a *ApplicationAssets) StylesheetURL() string {
	return StylesheetPath + "?v=" + a.StylesheetDigest
}

var rootFileSources = []struct {
	route       string
	relative    string
	contentType string
}{
	{"/favicon.ico", "favicon.ico", "image/x-icon"},
	{"/robots.txt", "robots.txt", "text/plain; charset=utf-8"},
	{"/humans.txt", "humans.txt", "text/plain; charset=utf-8"},
}

var requiredWOFF2Files = []string{
	"fonts/GoogleSans-Variable.woff2",
	"fonts/GoogleSansCode-Variable.woff2",
}

var shortHashPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

func validateRequiredFonts(staticRoot *os.Root, staticDir string) error {
	for _, rel := range requiredWOFF2Files {
		path := filepath.Join(staticDir, filepath.FromSlash(rel))
		f, err := staticRoot.Open(filepath.FromSlash(rel))
		if err != nil {
			return fmt.Errorf("read required WOFF2 font %s: %w", path, err)
		}
		info, statErr := f.Stat()
		var header [48]byte
		n, readErr := io.ReadFull(f, header[:])
		_ = f.Close()
		if statErr != nil {
			return fmt.Errorf("stat required WOFF2 font %s: %w", path, statErr)
		}
		if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return fmt.Errorf("read required WOFF2 font %s: %w", path, readErr)
		}
		valid := n == 48 &&
			string(header[:4]) == "wOF2" &&
			int64(binary.BigEndian.Uint32(header[8:12])) == info.Size() &&
			binary.BigEndian.Uint16(header[12:14]) > 0 &&
			header[14] == 0 && header[15] == 0 &&
			binary.BigEndian.Uint32(header[16:20]) > 0 &&
			binary.BigEndian.Uint32(header[20:24]) > 0
		if !valid {
			return fmt.Errorf("invalid WOFF2 font %s: malformed fixed header", path)
		}
	}
	return nil
}

// ImageDimensionsFromReader returns pixel dimensions from an already-read image stream.
func ImageDimensionsFromReader(r io.Reader, name string) (ImageSize, error) {
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		if err == nil {
			err = errors.New("non-positive dimensions")
		}
		return ImageSize{}, fmt.Errorf("cannot identify image file %s: %w", name, err)
	}
	return ImageSize{Width: cfg.Width, Height: cfg.Height}, nil
}

// ImageDimensions returns pixel dimensions using pure-Go decoders (PNG, GIF, JPEG, WebP).
func ImageDimensions(path string) (ImageSize, error) {
	f, err := os.Open(path) //nolint:gosec // G304: caller provides validated static path
	if err != nil {
		return ImageSize{}, err
	}
	defer func() { _ = f.Close() }()
	return ImageDimensionsFromReader(f, path)
}

type mp4Box struct {
	boxType string
	start   int64
	end     int64
}

func iterMP4Boxes(rs io.ReadSeeker, start, end int64) []mp4Box {
	var boxes []mp4Box
	offset := start
	var hdr [8]byte
	for offset+8 <= end {
		if _, err := rs.Seek(offset, io.SeekStart); err != nil {
			break
		}
		if _, err := io.ReadFull(rs, hdr[:]); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[:4]))
		boxType := string(hdr[4:8])
		headerSize := int64(8)
		switch size {
		case 1:
			var ext [8]byte
			if _, err := io.ReadFull(rs, ext[:]); err != nil {
				return boxes
			}
			extSize := binary.BigEndian.Uint64(ext[:])
			remaining := end - offset
			if remaining < 0 || extSize > uint64(remaining) {
				return boxes
			}
			size = int64(extSize) //nolint:gosec // G115: bounded by end-offset >= 0
			headerSize = 16
		case 0:
			size = end - offset
		}
		if size < headerSize || offset+size > end {
			break
		}
		boxes = append(boxes, mp4Box{boxType: boxType, start: offset + headerSize, end: offset + size})
		offset += size
	}
	return boxes
}

func readTKHDSize(f *os.File, tkhd mp4Box) (ImageSize, bool) {
	if tkhd.end-tkhd.start < 84 {
		return ImageSize{}, false
	}
	if _, err := f.Seek(tkhd.start, io.SeekStart); err != nil {
		return ImageSize{}, false
	}
	var ver [1]byte
	if _, err := io.ReadFull(f, ver[:]); err != nil {
		return ImageSize{}, false
	}
	widthOffset := int64(76)
	if ver[0] != 0 {
		widthOffset = 88
	}
	if tkhd.end-tkhd.start < widthOffset+8 {
		return ImageSize{}, false
	}
	if _, err := f.Seek(tkhd.start+widthOffset, io.SeekStart); err != nil {
		return ImageSize{}, false
	}
	var raw [8]byte
	if _, err := io.ReadFull(f, raw[:]); err != nil {
		return ImageSize{}, false
	}
	w := int(binary.BigEndian.Uint32(raw[:4]) >> 16)
	h := int(binary.BigEndian.Uint32(raw[4:8]) >> 16)
	if w > 0 && h > 0 {
		return ImageSize{Width: w, Height: h}, true
	}
	return ImageSize{}, false
}

// VideoDimensions reads display width and height from an MP4 moov/trak/tkhd box.
func VideoDimensions(path string) (ImageSize, bool) {
	f, err := os.Open(path) //nolint:gosec // G304: caller provides validated static path
	if err != nil {
		return ImageSize{}, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return ImageSize{}, false
	}
	for _, moov := range iterMP4Boxes(f, 0, info.Size()) {
		if moov.boxType != "moov" {
			continue
		}
		for _, trak := range iterMP4Boxes(f, moov.start, moov.end) {
			if trak.boxType != "trak" {
				continue
			}
			for _, tkhd := range iterMP4Boxes(f, trak.start, trak.end) {
				if tkhd.boxType == "tkhd" {
					if sz, ok := readTKHDSize(f, tkhd); ok {
						return sz, true
					}
				}
			}
		}
	}
	return ImageSize{}, false
}

func listStaticFiles(staticDir string) (map[string]string, error) {
	absRoot, err := filepath.Abs(staticDir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, err
	}
	distDir := filepath.Join(root, "dist")
	files := make(map[string]string)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p == distDir {
				return filepath.SkipDir
			}
			return nil
		}
		resolved, resErr := filepath.EvalSymlinks(p)
		if resErr != nil {
			return resErr
		}
		rel, relErr := filepath.Rel(root, resolved)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil //nolint:nilerr // skip symlinks escaping static root
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil || !info.Mode().IsRegular() {
			return nil //nolint:nilerr // skip unreadable or non-regular entries
		}
		relSlash, _ := filepath.Rel(root, p)
		files["/static/"+filepath.ToSlash(relSlash)] = resolved
		return nil
	})
	return files, err
}

func isRasterExt(ext string) bool {
	return slices.Contains(SourceExtensions, strings.ToLower(ext))
}

// HashStaticFiles hashes every regular file under staticDir and extracts raster/MP4 dimensions.
func HashStaticFiles(staticDir string) (map[string]ManifestEntry, error) {
	files, err := listStaticFiles(staticDir)
	if err != nil {
		return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, err)
	}
	return hashStaticFilesMap(staticDir, files)
}

func hashStaticFilesMap(staticDir string, files map[string]string) (map[string]ManifestEntry, error) {
	absStatic, err := filepath.Abs(staticDir)
	if err != nil {
		return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, err)
	}
	resolvedStatic, err := filepath.EvalSymlinks(absStatic)
	if err != nil {
		return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, err)
	}
	root, err := os.OpenRoot(resolvedStatic)
	if err != nil {
		return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, err)
	}
	defer func() { _ = root.Close() }()
	entries := make(map[string]ManifestEntry, len(files))
	for route, path := range files {
		rel, relErr := filepath.Rel(resolvedStatic, path)
		if relErr != nil {
			return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, relErr)
		}
		f, openErr := root.Open(rel)
		if openErr != nil {
			return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, openErr)
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		_ = f.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("hash static assets under %s: %w", staticDir, copyErr)
		}
		entry := ManifestEntry{
			Hash: hex.EncodeToString(h.Sum(nil))[:8],
			Size: n,
		}
		ext := strings.ToLower(filepath.Ext(path))
		if isRasterExt(ext) {
			dims, dimErr := ImageDimensions(path)
			if dimErr != nil {
				return nil, fmt.Errorf("read image dimensions of %s: %w", path, dimErr)
			}
			entry.Width = dims.Width
			entry.Height = dims.Height
		} else if ext == ".mp4" {
			if dims, ok := VideoDimensions(path); ok {
				entry.Width = dims.Width
				entry.Height = dims.Height
			}
		}
		entries[route] = entry
	}
	return entries, nil
}

// WriteStaticManifest computes and writes static-hashes.json atomically for Docker builds.
func WriteStaticManifest(staticDir, targetPath string) error {
	entries, err := HashStaticFiles(staticDir)
	if err != nil {
		return err
	}
	data, err := json.Marshal(entries, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("marshal static manifest: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".static-hashes-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp static manifest: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp static manifest: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp static manifest: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp static manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp static manifest: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename static manifest: %w", err)
	}
	cleanup = false
	return nil
}

func validateStaticManifest(manifestPath, staticDir string, entries map[string]ManifestEntry, files map[string]string) error {
	if len(entries) != len(files) {
		return fmt.Errorf("static manifest %s does not match %s; rebuild the image or delete the manifest", manifestPath, staticDir)
	}
	for route, entry := range entries {
		path, ok := files[route]
		if !ok {
			return fmt.Errorf("static manifest %s does not match %s; rebuild the image or delete the manifest", manifestPath, staticDir)
		}
		info, statErr := os.Stat(path)
		if statErr != nil || !shortHashPattern.MatchString(entry.Hash) || entry.Size != info.Size() {
			return fmt.Errorf("static manifest %s does not match %s; rebuild the image or delete the manifest", manifestPath, staticDir)
		}
		if (entry.Width != 0 || entry.Height != 0) && (entry.Width <= 0 || entry.Height <= 0) {
			return fmt.Errorf("static manifest %s does not match %s; rebuild the image or delete the manifest", manifestPath, staticDir)
		}
	}
	return nil
}

func loadStaticInventory(staticDir, manifestPath string) (map[string]string, map[string]ImageSize, map[string]string, error) {
	files, err := listStaticFiles(staticDir)
	if err != nil {
		return nil, nil, nil, err
	}
	var entries map[string]ManifestEntry
	raw, readErr := os.ReadFile(manifestPath) //nolint:gosec // G304: trusted startup manifest path
	switch {
	case errors.Is(readErr, os.ErrNotExist):
		entries, err = hashStaticFilesMap(staticDir, files)
		if err != nil {
			return nil, nil, nil, err
		}
	case readErr != nil:
		return nil, nil, nil, fmt.Errorf("read static manifest %s: %w", manifestPath, readErr)
	default:
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, nil, nil, fmt.Errorf("read static manifest %s: %w", manifestPath, err)
		}
		if err := validateStaticManifest(manifestPath, staticDir, entries, files); err != nil {
			return nil, nil, nil, err
		}
	}

	hashes := make(map[string]string, len(entries))
	dims := make(map[string]ImageSize)
	for route, entry := range entries {
		hashes[route] = entry.Hash
		if entry.Width > 0 && entry.Height > 0 {
			dims[route] = ImageSize{Width: entry.Width, Height: entry.Height}
		}
	}
	return hashes, dims, files, nil
}

func versionFontURLs(stylesheet string, hashes map[string]string) (string, error) {
	for _, rel := range requiredWOFF2Files {
		path := "/static/" + rel
		hash, ok := hashes[path]
		if !ok {
			return "", fmt.Errorf("missing font hash for %s", path)
		}
		candidates := []string{
			"url('" + path + "')",
			`url("` + path + `")`,
			"url(" + path + ")",
		}
		found := false
		for _, c := range candidates {
			if strings.Contains(stylesheet, c) {
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("generated stylesheet has no @font-face for %s; keep assets/css/input.css and fonts in sync", path)
		}
		for _, c := range candidates {
			stylesheet = strings.ReplaceAll(stylesheet, c, `url("`+path+`?v=`+hash+`")`)
		}
	}
	return stylesheet, nil
}

// LoadApplicationAssets validates required fonts/CSS and builds the immutable asset snapshot.
func LoadApplicationAssets(staticDir string) (*ApplicationAssets, error) {
	if staticDir == "" {
		staticDir = "static"
	}
	staticRoot, err := os.OpenRoot(staticDir)
	if err != nil {
		return nil, fmt.Errorf("open static root %s: %w", staticDir, err)
	}
	defer func() { _ = staticRoot.Close() }()
	cssPath := filepath.Join(staticDir, "dist", "styles.css")
	cssBytes, err := staticRoot.ReadFile(filepath.Join("dist", "styles.css"))
	if err != nil {
		return nil, fmt.Errorf("read generated stylesheet %s: %w; run `mise run build:css`", cssPath, err)
	}
	if err := validateRequiredFonts(staticRoot, staticDir); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(filepath.Dir(filepath.Clean(staticDir)), StaticManifest)
	hashes, imageSizes, files, err := loadStaticInventory(staticDir, manifestPath)
	if err != nil {
		return nil, err
	}
	rootFiles := make(map[string]StaticResponse, len(rootFileSources))
	for _, src := range rootFileSources {
		body, readErr := staticRoot.ReadFile(src.relative)
		if readErr != nil {
			return nil, fmt.Errorf("read root file %s: %w", filepath.Join(staticDir, src.relative), readErr)
		}
		rootFiles[src.route] = StaticResponse{ContentType: src.contentType, Body: body}
	}
	versionedCSS, err := versionFontURLs(string(cssBytes), hashes)
	if err != nil {
		return nil, err
	}
	fullCSS := versionedCSS + HighlightCSS()
	sum := sha256.Sum256([]byte(fullCSS))
	return &ApplicationAssets{
		RootFiles:        rootFiles,
		Hashes:           hashes,
		Stylesheet:       fullCSS,
		StylesheetDigest: hex.EncodeToString(sum[:])[:8],
		ImageSizes:       imageSizes,
		Files:            files,
	}, nil
}
