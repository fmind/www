package ops

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultImageArchive is the OCI archive produced by `mise run build:image`.
	DefaultImageArchive = "tmp/www-image.tar"
	// SmokeContainerPort is the HTTP port inside the container.
	SmokeContainerPort = 8080
	// SmokeExpectedUID is distroless nonroot UID/GID.
	SmokeExpectedUID = 65532
)

var (
	imagePlatformPat   = regexp.MustCompile(`^linux/(amd64|arm64)$`)
	imageRefCharsPat   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:@-]*$`)
	containerIDPat     = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	smokeStylesheetPat = regexp.MustCompile(`^/styles\.css\?v=[0-9a-f]{8}$`)
)

// ImagePlatform returns IMAGE_PLATFORM or linux/amd64.
func ImagePlatform(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	p := getenv("IMAGE_PLATFORM")
	if p == "" {
		p = "linux/amd64"
	}
	if !imagePlatformPat.MatchString(p) {
		return "", fmt.Errorf("IMAGE_PLATFORM must be linux/amd64 or linux/arm64, got %q", p)
	}
	return p, nil
}

// ParseLoadedReference extracts the single image reference from `docker image load`.
func ParseLoadedReference(output string) (string, error) {
	refs := map[string]struct{}{}
	for line := range strings.SplitSeq(output, "\n") {
		for _, prefix := range []string{"Loaded image: ", "Loaded image ID: "} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				ref := strings.TrimSpace(rest)
				refs[ref] = struct{}{}
			}
		}
	}
	if len(refs) == 0 {
		return "", errors.New("docker image load did not report a loaded image reference")
	}
	if len(refs) > 1 {
		return "", errors.New("docker image load reported multiple image references")
	}
	for ref := range refs {
		if ref == "" || len(ref) > 512 || strings.ContainsAny(ref, " \t\r\n") {
			return "", errors.New("docker image load reported an invalid image reference")
		}
		return ref, nil
	}
	return "", errors.New("unreachable")
}

// ParseImageID validates an immutable sha256 image ID.
func ParseImageID(output string) (string, error) {
	id := strings.TrimSpace(output)
	if !digestPattern.MatchString(id) {
		return "", errors.New("docker image inspect did not return a valid image ID")
	}
	return id, nil
}

// ParseConfiguredUser requires Config.User == "65532:65532".
func ParseConfiguredUser(output string) error {
	var user string
	if err := json.Unmarshal([]byte(output), &user); err != nil {
		return errors.New("image runtime user must be configured as 65532:65532")
	}
	if user != fmt.Sprintf("%d:%d", SmokeExpectedUID, SmokeExpectedUID) {
		return fmt.Errorf("image runtime user must be configured as %d:%d, got %q", SmokeExpectedUID, SmokeExpectedUID, user)
	}
	return nil
}

// ParseContainerID validates a detached container ID.
func ParseContainerID(output string) (string, error) {
	id := strings.TrimSpace(output)
	if !containerIDPat.MatchString(id) {
		return "", errors.New("docker run did not return a valid container ID")
	}
	return id, nil
}

// ParsePublishedPort extracts the single loopback TCP port from `docker container port`.
func ParsePublishedPort(output string) (int, error) {
	var lines []string
	for line := range strings.SplitSeq(output, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) != 1 {
		return 0, errors.New("docker did not report exactly one published port")
	}
	host, rawPort, ok := strings.Cut(lines[0], ":")
	if !ok || host != "127.0.0.1" {
		return 0, errors.New("docker published port must use 127.0.0.1")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("docker published port must be between 1 and 65535")
	}
	return port, nil
}

func runDocker(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	res, err := runExec(ctx, execSpec{
		name:     "docker",
		args:     args,
		combined: true,
		timeout:  timeout,
	})
	if err != nil {
		return string(res.stdout), fmt.Errorf("docker %s failed: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return string(res.stdout), nil
}

type dockerExecFn func(ctx context.Context, timeout time.Duration, args ...string) (string, error)

func resolveSmokeImageID(ctx context.Context, target, platform string, dockerFn dockerExecFn, getenv func(string) string) (string, error) {
	if target == "" || strings.HasSuffix(target, ".tar") || fileExists(target) {
		return resolveLocalArchiveImageID(ctx, target, dockerFn, getenv)
	}
	if len(target) > 512 || !imageRefCharsPat.MatchString(target) {
		return "", fmt.Errorf("invalid image reference %q", target)
	}
	if _, err := dockerFn(ctx, 180*time.Second, "pull", "--platform", platform, target); err != nil {
		return "", err
	}
	idOut, err := dockerFn(ctx, 30*time.Second, "image", "inspect", "--format", "{{.Id}}", target)
	if err != nil {
		return "", err
	}
	return ParseImageID(idOut)
}

func resolveLocalArchiveImageID(ctx context.Context, target string, dockerFn dockerExecFn, getenv func(string) string) (string, error) {
	archive := target
	if archive == "" {
		archive = getenv("IMAGE_ARCHIVE")
	}
	if archive == "" {
		archive = DefaultImageArchive
	}
	if _, err := os.Lstat(archive); err != nil {
		return "", fmt.Errorf("%s is missing; run mise run build:image first", archive)
	}
	loadOut, err := dockerFn(ctx, 120*time.Second, "image", "load", "--input", archive)
	if err != nil {
		return "", err
	}
	ref, err := ParseLoadedReference(loadOut)
	if err != nil {
		return "", err
	}
	idOut, err := dockerFn(ctx, 30*time.Second, "image", "inspect", "--format", "{{.Id}}", ref)
	if err != nil {
		return "", err
	}
	return ParseImageID(idOut)
}

func platformEnv(platform string, base func(string) string) func(string) string {
	return func(key string) string {
		if key == "IMAGE_PLATFORM" {
			return platform
		}
		return base(key)
	}
}

func smokeImageForPlatform(ctx context.Context, target, platform string) error {
	return smokeImageWithDeps(ctx, target, platformEnv(platform, os.Getenv), runDocker, func(cctx context.Context, origin, name string) error {
		if err := waitHealthWithDocker(cctx, origin, name, 120*time.Second, runDocker); err != nil {
			return err
		}
		return assertSmokeHTTPContracts(cctx, origin)
	})
}

// SmokeImage loads or pulls an image, runs it read-only as nonroot, and asserts HTTP + MCP contracts.
func SmokeImage(ctx context.Context, target string) error {
	return smokeImageWithDeps(ctx, target, os.Getenv, runDocker, func(cctx context.Context, origin, name string) error {
		if err := waitHealthWithDocker(cctx, origin, name, 120*time.Second, runDocker); err != nil {
			return err
		}
		return assertSmokeHTTPContracts(cctx, origin)
	})
}

func smokeImageWithDeps(
	ctx context.Context,
	target string,
	getenv func(string) string,
	dockerFn dockerExecFn,
	verifyFn func(ctx context.Context, origin, name string) error,
) error {
	platform, err := ImagePlatform(getenv)
	if err != nil {
		return err
	}
	imageID, err := resolveSmokeImageID(ctx, target, platform, dockerFn, getenv)
	if err != nil {
		return err
	}
	userOut, err := dockerFn(ctx, 30*time.Second, "image", "inspect", "--format", "{{json .Config.User}}", imageID)
	if err != nil {
		return err
	}
	if err := ParseConfiguredUser(userOut); err != nil {
		return err
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("www-image-smoke-%d-%s", os.Getpid(), hex.EncodeToString(rnd[:]))
	runOut, err := dockerFn(ctx, 60*time.Second,
		"container", "run", "--detach", "--read-only",
		"--platform", platform, "--name", name,
		"--publish", fmt.Sprintf("127.0.0.1::%d", SmokeContainerPort),
		"--env", "ENVIRONMENT=production",
		"--env", fmt.Sprintf("PORT=%d", SmokeContainerPort),
		"--pull", "never", imageID,
	)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = dockerFn(context.WithoutCancel(ctx), 30*time.Second, "container", "rm", "--force", "--volumes", name)
	}()
	if _, err := ParseContainerID(runOut); err != nil {
		return err
	}
	portOut, err := dockerFn(ctx, 30*time.Second, "container", "port", name, fmt.Sprintf("%d/tcp", SmokeContainerPort))
	if err != nil {
		return err
	}
	port, err := ParsePublishedPort(portOut)
	if err != nil {
		return err
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	return verifyFn(ctx, origin, name)
}

func waitHealthWithDocker(ctx context.Context, origin, name string, timeout time.Duration, dockerFn dockerExecFn) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 5 * time.Second}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/health", http.NoBody)
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && string(body) == `{"status":"ok"}` {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		running, _ := dockerFn(ctx, 10*time.Second, "container", "inspect", "--format", "{{json .State.Running}}", name)
		if strings.TrimSpace(running) != "true" {
			return errors.New("container exited before becoming healthy")
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("container did not become healthy within %s", timeout)
		}
		timer.Reset(time.Second)
	}
}

func smokeGet(ctx context.Context, client *http.Client, origin, path string, hdr map[string]string) (status int, respHdr http.Header, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, http.NoBody)
	if err != nil {
		return 0, nil, nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	return resp.StatusCode, resp.Header.Clone(), body, err
}

func assertSmokeStylesheet(ctx context.Context, client *http.Client, origin string, body []byte) error {
	marker := []byte(`<link rel="stylesheet" href="`)
	_, after, ok := bytes.Cut(body, marker)
	if !ok {
		return errors.New("homepage does not link its stylesheet")
	}
	cssBytes, _, ok := bytes.Cut(after, []byte{'"'})
	if !ok || len(cssBytes) == 0 {
		return errors.New("homepage stylesheet link is malformed")
	}
	cssURL := string(cssBytes)
	if !smokeStylesheetPat.MatchString(cssURL) {
		return fmt.Errorf("homepage stylesheet URL %q does not match /styles.css?v=<8 hex>", cssURL)
	}
	cssStatus, cssHdr, cssBody, err := smokeGet(ctx, client, origin, cssURL, nil)
	if err != nil || cssStatus != http.StatusOK || !strings.HasPrefix(cssHdr.Get("Content-Type"), "text/css") || !bytes.HasPrefix(cssBody, []byte("/*! tailwindcss")) || !strings.Contains(cssHdr.Get("Cache-Control"), "immutable") {
		return errors.New("linked stylesheet contract failed")
	}
	return nil
}

func assertSmokeHTTPContracts(ctx context.Context, origin string) error {
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	status, _, body, err := smokeGet(ctx, client, origin, "/", nil)
	if err != nil {
		return fmt.Errorf("homepage request failed: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("homepage contract failed: status=%d, want 200", status)
	}
	if !bytes.Contains(body, []byte("<title>Médéric Hurier (Fmind)")) {
		return errors.New("homepage contract failed: expected title missing")
	}
	if err := assertSmokeStylesheet(ctx, client, origin, body); err != nil {
		return err
	}
	for _, p := range []string{"/logo.png", "/banner.png"} {
		st, hdr, b, err := smokeGet(ctx, client, origin, p, map[string]string{"Accept-Encoding": "br, gzip"})
		if err != nil || st != http.StatusOK || hdr.Get("Content-Type") != "image/png" || hdr.Get("Content-Encoding") != "" || !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
			return fmt.Errorf("%s did not return an uncompressed PNG", p)
		}
	}
	const fontPath = "/static/fonts/GoogleSans-Variable.woff2"
	st, hdr, _, err := smokeGet(ctx, client, origin, fontPath, nil)
	if err != nil {
		return fmt.Errorf("%s request failed: %w", fontPath, err)
	}
	if st != http.StatusOK || !strings.HasPrefix(hdr.Get("Content-Type"), "font/woff2") {
		return fmt.Errorf("%s did not return HTTP 200 font/woff2 (status=%d content-type=%q)", fontPath, st, hdr.Get("Content-Type"))
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequestWithContext(ctx, method, origin+"/mcp", http.NoBody)
		req.Header.Set("Accept", "text/event-stream")
		r, err := client.Do(req)
		if err != nil {
			return err
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed || r.Header.Get("Allow") != "POST" {
			return fmt.Errorf("MCP %s must reject with 405 and Allow: POST", method)
		}
	}
	if err := ProbeMCP(ctx, origin, 10*time.Second); err != nil {
		return fmt.Errorf("MCP smoke failed: %w", err)
	}
	searchPayload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "search_articles", "arguments": map[string]any{"query": "kubeflow", "limit": 1}},
	})
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/mcp", bytes.NewReader(searchPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	sResp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = sResp.Body.Close() }()
	doc, err := readBoundedJSON(sResp, "/mcp search_articles")
	if err != nil {
		return err
	}
	if doc["error"] != nil {
		return fmt.Errorf("MCP search_articles returned JSON-RPC error: %v", doc["error"])
	}
	res, ok := doc["result"].(map[string]any)
	if !ok {
		return errors.New("MCP search_articles response missing result object")
	}
	if isErr, _ := res["isError"].(bool); isErr {
		return errors.New("MCP search_articles returned isError")
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(filepath.Clean(p))
	return err == nil && st.Mode().IsRegular()
}
