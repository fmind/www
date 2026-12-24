package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLighthouseToolchainAndSingleRunWithFakeBinaries(t *testing.T) {
	const testLHVersion = "13.5.0"
	binDir := t.TempDir()
	chromeBin := filepath.Join(binDir, "chrome")
	pwRoot := filepath.Join(binDir, "pw")
	pwMod := filepath.Join(pwRoot, "node_modules", "playwright")
	if err := os.MkdirAll(pwMod, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chromeBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pwMod, "package.json"), []byte(`{"version":"1.65.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lhScript := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "` + testLHVersion + `"
  exit 0
fi
out=""
for a in "$@"; do
  case "$a" in
    --output-path=*) out="${a#--output-path=}" ;;
  esac
done
cat > "$out" <<'EOF'
{"lighthouseVersion":"` + testLHVersion + `","requestedUrl":"http://127.0.0.1:8098/","finalDisplayedUrl":"http://127.0.0.1:8098/","categories":{"performance":{"score":1},"accessibility":{"score":1},"best-practices":{"score":1},"seo":{"score":1},"agentic-browsing":{"score":1}},"audits":{}}
EOF
`
	if err := os.WriteFile(filepath.Join(binDir, "lighthouse"), []byte(lhScript), 0o700); err != nil {
		t.Fatal(err)
	}
	miseScript := "#!/bin/sh\necho " + pwRoot + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "mise"), []byte(miseScript), 0o700); err != nil {
		t.Fatal(err)
	}
	nodeScript := "#!/bin/sh\necho " + chromeBin + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(nodeScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	pwVer, gotChrome, err := discoverLighthouseToolchain(t.Context(), testLHVersion)
	if err != nil || pwVer != "1.65.1" || gotChrome != chromeBin {
		t.Fatalf("discoverLighthouseToolchain = %q %q %v", pwVer, gotChrome, err)
	}

	audit := AuditSpec{Index: 1, Path: "/", URL: "http://127.0.0.1:8098/", FormFactor: "desktop", Artifact: "desktop-home.json"}
	newEnv := func() lighthouseRunEnv {
		return lighthouseRunEnv{
			baseURL:         "http://127.0.0.1:8098",
			outputDir:       t.TempDir(),
			chromePath:      chromeBin,
			expectedVersion: testLHVersion,
		}
	}
	res := runSingleLighthouse(t.Context(), audit, audit.Artifact, newEnv())
	if !res.Passed {
		t.Fatalf("runSingleLighthouse expected pass, got errors=%v", res.Errors)
	}

	// InspectReport error cases.
	errs, _ := InspectReport(&LighthouseReport{FinalDisplayedURL: "https://other.example/"}, audit, "http://127.0.0.1:8098", testLHVersion)
	if len(errs) == 0 {
		t.Error("expected InspectReport errors for mismatched URL and missing categories")
	}
	errs, _ = InspectReport(&LighthouseReport{
		RuntimeError:      &LighthouseRuntimeError{Code: "ERRORED_DOCUMENT_REQUEST", Message: "boom"},
		FinalDisplayedURL: "http://127.0.0.1:8098/",
		Categories:        map[string]LighthouseCategory{"performance": {Score: new(0.5)}},
	}, audit, "http://127.0.0.1:8098", testLHVersion)
	if len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "Lighthouse runtime error") {
		t.Errorf("expected runtime error in InspectReport, got %v", errs)
	}

	// runSingleLighthouse: missing output file, invalid JSON, non-zero exit, and NO_NAVSTART retry.
	writeLH := func(script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, "lighthouse"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeLH(`exit 1`)
	if r := runSingleLighthouse(t.Context(), audit, audit.Artifact, newEnv()); r.Passed {
		t.Error("missing output file should fail")
	}
	writeLH(`for a in "$@"; do case "$a" in --output-path=*) echo "{bad" > "${a#--output-path=}" ;; esac; done`)
	if r := runSingleLighthouse(t.Context(), audit, audit.Artifact, newEnv()); r.Passed {
		t.Error("invalid JSON output should fail")
	}
	counterFile := filepath.Join(t.TempDir(), "count")
	writeLH(`
out=""
for a in "$@"; do case "$a" in --output-path=*) out="${a#--output-path=}" ;; esac; done
if [ ! -f "` + counterFile + `" ]; then
  touch "` + counterFile + `"
  cat > "$out" <<'EOF'
{"lighthouseVersion":"` + testLHVersion + `","runtimeError":{"code":"NO_NAVSTART","message":"retry"},"requestedUrl":"http://127.0.0.1:8098/","finalDisplayedUrl":"http://127.0.0.1:8098/","categories":{}}
EOF
  exit 1
fi
cat > "$out" <<'EOF'
{"lighthouseVersion":"` + testLHVersion + `","requestedUrl":"http://127.0.0.1:8098/","finalDisplayedUrl":"http://127.0.0.1:8098/","categories":{"performance":{"score":1},"accessibility":{"score":1},"best-practices":{"score":1},"seo":{"score":1},"agentic-browsing":{"score":1}},"audits":{}}
EOF
`)
	if r := runSingleLighthouse(t.Context(), audit, audit.Artifact, newEnv()); !r.Passed {
		t.Errorf("NO_NAVSTART retry should pass on attempt 2, got %v", r.Errors)
	}
}
