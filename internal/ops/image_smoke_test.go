package ops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImageSmokeParsersAndDeps(t *testing.T) {
	t.Parallel()
	if p, err := ImagePlatform(func(string) string { return "" }); err != nil || p != "linux/amd64" {
		t.Fatalf("default ImagePlatform = %q %v", p, err)
	}
	if _, err := ImagePlatform(func(string) string { return "windows/amd64" }); err == nil {
		t.Fatal("unsupported platform should fail")
	}
	id := "sha256:" + strings.Repeat("1", 64)
	if got, err := ParseImageID(id + "\n"); err != nil || got != id {
		t.Fatalf("ParseImageID = %q %v", got, err)
	}
	if _, err := ParseImageID("bad"); err == nil {
		t.Error("invalid image ID should fail")
	}
	cid := strings.Repeat("a", 64)
	if got, err := ParseContainerID(cid + "\n"); err != nil || got != cid {
		t.Fatalf("ParseContainerID = %q %v", got, err)
	}
	if _, err := ParseContainerID("bad"); err == nil {
		t.Error("invalid container ID should fail")
	}
	if err := ParseConfiguredUser(`"65532:65532"`); err != nil {
		t.Errorf("nonroot user rejected: %v", err)
	}
	if err := ParseConfiguredUser(`"0:0"`); err == nil {
		t.Error("root user should be rejected")
	}
	if port, err := ParsePublishedPort("127.0.0.1:41234\n"); err != nil || port != 41234 {
		t.Fatalf("ParsePublishedPort = %d %v", port, err)
	}
	if _, err := ParsePublishedPort("0.0.0.0:99999"); err == nil {
		t.Error("invalid port should fail")
	}
	if ref, err := ParseLoadedReference("Loaded image: www:local\n"); err != nil || ref != "www:local" {
		t.Fatalf("ParseLoadedReference = %q %v", ref, err)
	}

	// Missing archive fails closed.
	if _, err := resolveLocalArchiveImageID(t.Context(), filepath.Join(t.TempDir(), "missing.tar"), nil, func(string) string { return "" }); err == nil {
		t.Error("missing archive should fail")
	}

	// Full smoke flow with fake docker runner.
	archive := filepath.Join(t.TempDir(), "www.tar")
	if err := os.WriteFile(archive, []byte("tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	var removed bool
	dockerFn := func(_ context.Context, _ time.Duration, args ...string) (string, error) {
		switch args[0] + " " + args[1] {
		case "image load":
			return "Loaded image: www:local\n", nil
		case "image inspect":
			if strings.Contains(strings.Join(args, " "), "Config.User") {
				return `"65532:65532"`, nil
			}
			return id + "\n", nil
		case "container run":
			return cid + "\n", nil
		case "container port":
			return "127.0.0.1:18080\n", nil
		case "container rm":
			removed = true
			return "", nil
		case "pull --platform":
			return "", nil
		default:
			return "", errors.New("unexpected docker call")
		}
	}
	var seenOrigin string
	if err := smokeImageWithDeps(t.Context(), archive, func(string) string { return "linux/arm64" }, dockerFn, func(_ context.Context, origin, _ string) error {
		seenOrigin = origin
		return nil
	}); err != nil || seenOrigin != "http://127.0.0.1:18080" || !removed {
		t.Fatalf("smokeImageWithDeps failed: err=%v origin=%q removed=%v", err, seenOrigin, removed)
	}

	// Remote ref path and invalid ref.
	if got, err := resolveSmokeImageID(t.Context(), "europe-west1-docker.pkg.dev/www-fmind-dev/app/www@"+id, "linux/amd64", dockerFn, func(string) string { return "" }); err != nil || got != id {
		t.Fatalf("remote resolveSmokeImageID = %q %v", got, err)
	}
	if _, err := resolveSmokeImageID(t.Context(), "bad ref!!", "linux/amd64", dockerFn, func(string) string { return "" }); err == nil {
		t.Error("invalid image ref should fail")
	}

	// waitHealth succeeds once server returns healthy JSON.
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			attempts++
			if attempts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	defer srv.Close()
	if _, err := url.Parse(srv.URL); err != nil {
		t.Fatal(err)
	}
	runningDocker := func(context.Context, time.Duration, ...string) (string, error) {
		return "true\n", nil
	}
	if err := waitHealthWithDocker(t.Context(), srv.URL, "test", 5*time.Second, runningDocker); err != nil {
		t.Fatalf("waitHealthWithDocker failed: %v", err)
	}
	exitedDocker := func(context.Context, time.Duration, ...string) (string, error) {
		return "false\n", nil
	}
	if err := waitHealthWithDocker(t.Context(), srv.URL+"/nope", "test", 5*time.Second, exitedDocker); err == nil {
		t.Error("waitHealthWithDocker should fail when container exits")
	}
	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitHealthWithDocker(cctx, srv.URL, "test", 5*time.Second, runningDocker); err == nil {
		t.Error("waitHealthWithDocker should fail on canceled context")
	}

	// assertSmokeHTTPContracts rejects redirects and unsafe stylesheet hrefs.
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer redirectSrv.Close()
	if err := assertSmokeHTTPContracts(t.Context(), redirectSrv.URL); err == nil || !strings.Contains(err.Error(), "status=302") {
		t.Errorf("expected redirect rejection status=302, got %v", err)
	}
	for _, href := range []string{
		"https://evil.test/styles.css?v=12345678",
		"//evil.test/styles.css?v=12345678",
		"@evil.test/styles.css?v=12345678",
		"/other.css?v=12345678",
		"/styles.css?v=nothex",
	} {
		cssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				_, _ = w.Write([]byte(`<title>Médéric Hurier (Fmind)</title><link rel="stylesheet" href="` + href + `">`))
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write([]byte("/*! tailwindcss */"))
		}))
		err := assertSmokeHTTPContracts(t.Context(), cssSrv.URL)
		cssSrv.Close()
		if err == nil || !strings.Contains(err.Error(), "stylesheet") {
			t.Errorf("unsafe cssURL %q should be rejected, got %v", href, err)
		}
	}
}
