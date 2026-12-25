package ops

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCloudRunTargetAndValidationEdgeCases(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"REGION":       "europe-west1",
		"PROJECT_ID":   "www-fmind-dev",
		"REPOSITORY":   "app",
		"SERVICE_NAME": "www-fmind-dev",
	}
	target, err := TargetFromEnv(func(k string) string { return env[k] })
	if err != nil || target.Region != "europe-west1" {
		t.Fatalf("TargetFromEnv valid failed: %+v %v", target, err)
	}
	if _, err := TargetFromEnv(func(string) string { return "" }); err == nil {
		t.Fatal("TargetFromEnv empty should fail")
	}
	if !IsValidRevisionName("www-00001-abc", "www") || IsValidRevisionName("other-00001-abc", "www") {
		t.Error("IsValidRevisionName mismatch")
	}
	if _, err := ValidateCommit("short"); err == nil {
		t.Error("ValidateCommit short should fail")
	}
	if cmds := BuildServiceDescribeCommand(target, "json", false); len(cmds) == 0 {
		t.Error("BuildServiceDescribeCommand returned empty slice")
	}
}

func TestCheckMainHeadAndDescribeService(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("a", 40)
	other := strings.Repeat("b", 40)
	outFile := filepath.Join(t.TempDir(), "gh.out")
	env := map[string]string{
		"GITHUB_SHA":        commit,
		"GITHUB_REPOSITORY": "fmind/www",
		"GITHUB_OUTPUT":     outFile,
	}
	if err := checkMainHeadWithRunner(t.Context(), func(k string) string { return env[k] }, nil, func(context.Context, []string) ([]byte, error) {
		return []byte(commit + "\n"), nil
	}); err != nil {
		t.Fatalf("matching head failed: %v", err)
	}
	data, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(data), "head=true") {
		t.Fatalf("expected head=true in GITHUB_OUTPUT, got %q err=%v", string(data), err)
	}
	// Superseded commit writes head=false without error.
	if err := checkMainHeadWithRunner(t.Context(), func(k string) string { return env[k] }, nil, func(context.Context, []string) ([]byte, error) {
		return []byte(other + "\n"), nil
	}); err != nil {
		t.Fatalf("superseded head failed: %v", err)
	}
	// Invalid SHA from gh rejected.
	if err := checkMainHeadWithRunner(t.Context(), func(k string) string { return env[k] }, nil, func(context.Context, []string) ([]byte, error) {
		return []byte("not-a-sha"), nil
	}); err == nil {
		t.Error("invalid head SHA should fail")
	}
	// gh failure rejected.
	if err := checkMainHeadWithRunner(t.Context(), func(k string) string { return env[k] }, nil, func(context.Context, []string) ([]byte, error) {
		return nil, errors.New("boom")
	}); err == nil {
		t.Error("gh error should fail")
	}
	// Invalid repo rejected.
	if err := checkMainHeadWithRunner(t.Context(), func(k string) string {
		if k == "GITHUB_SHA" {
			return commit
		}
		return "bad repo!"
	}, nil, func(context.Context, []string) ([]byte, error) { return nil, nil }); err == nil {
		t.Error("bad repo should fail")
	}

	// DescribeService happy & error paths.
	target := DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www"}
	doc, err := describeServiceWithRunner(t.Context(), target, func(context.Context, []string) ([]byte, error) {
		return []byte(`{"metadata":{"generation":1}}`), nil
	})
	if err != nil || doc.Metadata.Generation == nil || *doc.Metadata.Generation != 1 {
		t.Fatalf("describeServiceWithRunner failed: %+v %v", doc, err)
	}
	if _, err := describeServiceWithRunner(t.Context(), target, func(context.Context, []string) ([]byte, error) {
		return []byte(`null`), nil
	}); err == nil {
		t.Error("null JSON should fail")
	}
	if _, err := describeServiceWithRunner(t.Context(), target, func(context.Context, []string) ([]byte, error) {
		return nil, errors.New("exec fail")
	}); err == nil {
		t.Error("exec error should fail")
	}
}

func sampleServiceDoc(img, commit, rev, tag string, promoted bool) *CloudRunService {
	traffic := []CloudRunTrafficTarget{
		{RevisionName: "www-old", Percent: 100},
		{RevisionName: rev, Percent: 0, Tag: tag, URL: "https://" + tag + "---www-xyz.europe-west1.run.app"},
	}
	if promoted {
		traffic = []CloudRunTrafficTarget{{RevisionName: rev, Percent: 100}}
	}
	return &CloudRunService{
		Metadata: CloudRunObjectMeta{
			Generation:  new(int64(3)),
			Annotations: map[string]string{"run.googleapis.com/minScale": "0", "run.googleapis.com/maxScale": "5"},
		},
		Spec: CloudRunServiceSpec{
			Template: CloudRunTemplate{
				Metadata: CloudRunObjectMeta{
					Labels:      map[string]string{"commit-sha": commit},
					Annotations: map[string]string{"autoscaling.knative.dev/minScale": "0", "autoscaling.knative.dev/maxScale": "5", "run.googleapis.com/cpu-throttling": "true"},
				},
				Spec: CloudRunTemplateSpec{Containers: []CloudRunContainer{{Image: img}}},
			},
		},
		Status: CloudRunServiceStatus{
			LatestReadyRevisionName:   rev,
			LatestCreatedRevisionName: rev,
			ObservedGeneration:        new(int64(3)),
			Conditions:                []CloudRunCondition{{Type: "Ready", Status: "True"}},
			Traffic:                   traffic,
		},
	}
}

func TestDeployAndVerifyDeploymentFlows(t *testing.T) {
	t.Parallel()
	target := DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www"}
	img := target.ImageRepository() + "@sha256:" + strings.Repeat("a", 64)
	commit := strings.Repeat("b", 40)

	var rev, tag string
	calls := 0
	runner := func(_ context.Context, args []string) int {
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "--revision-suffix="); ok {
				tag = after
				rev = target.ServiceName + "-" + tag
			}
		}
		return 0
	}
	describe := func(context.Context, DeploymentTarget) (*CloudRunService, error) {
		calls++
		if calls == 1 {
			// Initial describe before candidate creation returns prior serving revision.
			return sampleServiceDoc(img, commit, "www-prior", "cand", true), nil
		}
		return sampleServiceDoc(img, commit, rev, tag, calls > 2), nil
	}
	noopProbe := func(context.Context, string, time.Duration) error { return nil }
	noopPublic := func(context.Context) error { return nil }
	var smokedRef string
	okSmoke := func(_ context.Context, ref string) error {
		smokedRef = ref
		return nil
	}

	// Happy path calls SmokeImage directly instead of shelling out to mise run test:image.
	if err := deployWithDeps(t.Context(), img, commit, target, runner, okSmoke, describe, noopProbe, noopPublic, nil); err != nil {
		t.Fatalf("deploy happy path failed: %v", err)
	}
	if smokedRef != img {
		t.Fatalf("expected smokeFn(%q), got %q", img, smokedRef)
	}
	if err := deployWithDeps(t.Context(), img, commit, target, runner, func(context.Context, string) error {
		return errors.New("container crashed")
	}, describe, noopProbe, noopPublic, nil); err == nil || !strings.Contains(err.Error(), "test:image failed") {
		t.Fatalf("expected smoke failure error, got %v", err)
	}

	// Post-promotion public probe failure surfaces rollback hint with prior revision.
	calls = 0
	if err := deployWithDeps(t.Context(), img, commit, target, runner, okSmoke, describe, noopProbe, func(context.Context) error {
		return errors.New("public health failed")
	}, nil); err == nil || !strings.Contains(err.Error(), "mise run rollback www-prior") {
		t.Fatalf("expected rollback hint for www-prior, got %v", err)
	}

	// Candidate verification failure cleans up tag and aborts promotion.
	calls = 0
	var cleaned bool
	failRunner := func(_ context.Context, args []string) int {
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "--revision-suffix="); ok {
				tag = after
				rev = target.ServiceName + "-" + tag
			}
			if strings.HasPrefix(a, "--remove-tags=") {
				cleaned = true
			}
		}
		return 0
	}
	if err := deployWithDeps(t.Context(), img, commit, target, failRunner, okSmoke, describe, func(context.Context, string, time.Duration) error {
		return errors.New("probe down")
	}, noopPublic, nil); err == nil || !cleaned {
		t.Fatalf("expected rollback cleanup on candidate failure, err=%v cleaned=%v", err, cleaned)
	}

	// Candidate tag cleanup must still get an uncanceled context when parent ctx is canceled.
	calls = 0
	var cleanupCtxErr error
	var cleanupCalled bool
	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelRunner := func(rctx context.Context, args []string) int {
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "--revision-suffix="); ok {
				tag = after
				rev = target.ServiceName + "-" + tag
			}
			if strings.HasPrefix(a, "--remove-tags=") {
				cleanupCalled = true
				cleanupCtxErr = rctx.Err()
			}
		}
		return 0
	}
	if err := deployWithDeps(cancelCtx, img, commit, target, cancelRunner, okSmoke, describe, func(context.Context, string, time.Duration) error {
		cancel()
		return errors.New("canceled mid-verify")
	}, noopPublic, nil); err == nil || !cleanupCalled || cleanupCtxErr != nil {
		t.Fatalf("expected uncanceled cleanup context, err=%v called=%v cleanupCtxErr=%v", err, cleanupCalled, cleanupCtxErr)
	}

	// VerifyDeployment happy & error.
	env := map[string]string{
		"REGION":       "europe-west1",
		"PROJECT_ID":   "www-fmind-dev",
		"REPOSITORY":   "app",
		"SERVICE_NAME": "www",
		"IMAGE_REF":    img,
		"GITHUB_SHA":   commit,
	}
	if err := verifyDeploymentWithDeps(t.Context(), func(k string) string { return env[k] }, func(context.Context, DeploymentTarget) (*CloudRunService, error) {
		return sampleServiceDoc(img, commit, "www-00001-abc", "cand", true), nil
	}, noopPublic, nil); err != nil {
		t.Fatalf("verifyDeploymentWithDeps failed: %v", err)
	}

	// Rollback shifts traffic directly to a ready prior revision without requiring latestCreatedRevisionName match.
	var outBuf bytes.Buffer
	var ranRollback []string
	goodRev := &CloudRunRevision{
		Metadata: CloudRunObjectMeta{
			Annotations: map[string]string{"autoscaling.knative.dev/minScale": "0", "autoscaling.knative.dev/maxScale": "5", "run.googleapis.com/cpu-throttling": "true"},
		},
		Spec:   CloudRunTemplateSpec{Containers: []CloudRunContainer{{Image: img}}},
		Status: CloudRunRevisionStatus{Conditions: []CloudRunCondition{{Type: "Ready", Status: "True"}}},
	}
	rolledSvc := sampleServiceDoc(img, commit, "www-newer-broken", "", false)
	rolledSvc.Status.Traffic = []CloudRunTrafficTarget{{RevisionName: "www-00001-good", Percent: 100}}
	if err := rollbackWithDeps(t.Context(), "www-00001-good", target,
		func(_ context.Context, args []string) int {
			ranRollback = args
			return 0
		},
		func(context.Context, string, DeploymentTarget) (*CloudRunRevision, error) { return goodRev, nil },
		func(context.Context, DeploymentTarget) (*CloudRunService, error) { return rolledSvc, nil },
		noopPublic,
		&outBuf,
	); err != nil {
		t.Fatalf("rollbackWithDeps failed: %v", err)
	}
	if !strings.Contains(strings.Join(ranRollback, " "), "--to-revisions=www-00001-good=100") || !strings.Contains(outBuf.String(), "Rolled back www to www-00001-good") {
		t.Fatalf("unexpected rollback command=%v out=%q", ranRollback, outBuf.String())
	}
	if err := rollbackWithDeps(t.Context(), "other-svc-0001", target, runner, nil, nil, noopPublic, &outBuf); err == nil {
		t.Fatal("expected rollback to reject mismatched service revision name")
	}
}

func TestProbeAndProbeMCP(t *testing.T) {
	t.Parallel()
	var gotProtocolVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/.well-known/mcp/server-card.json":
			w.Header().Set("Content-Type", "application/mcp-server-card+json")
			_, _ = w.Write([]byte(`{"name":"www","serverInfo":{"name":"www"}}`))
		case "/api/profile":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"alternate_name":"Fmind"}`))
		case "/api/news":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"editions":[]}`))
		case "/mcp":
			var req struct {
				Params struct {
					ProtocolVersion string `json:"protocolVersion"`
				} `json:"params"`
			}
			if err := json.UnmarshalRead(r.Body, &req); err == nil {
				gotProtocolVersion = req.Params.ProtocolVersion
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"www"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := Probe(t.Context(), srv.URL, 5*time.Second); err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if err := ProbeMCP(t.Context(), srv.URL, 5*time.Second); err != nil {
		t.Fatalf("ProbeMCP failed: %v", err)
	}
	if versions := mcp.SupportedProtocolVersions(); len(versions) > 0 && gotProtocolVersion != versions[0] {
		t.Fatalf("ProbeMCP protocolVersion = %q, want latest SDK version %q", gotProtocolVersion, versions[0])
	}

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()
	if err := ProbeMCP(t.Context(), badSrv.URL, 5*time.Second); err == nil {
		t.Fatal("ProbeMCP should fail on HTTP 500")
	}
	if err := probeOnePath(t.Context(), badSrv.Client(), badSrv.URL, "/health"); err == nil {
		t.Fatal("probeOnePath should fail on HTTP 500")
	}
	// streamCmdRunner exit codes.
	runner := streamCmdRunner(io.Discard, io.Discard)
	if rc := runner(t.Context(), []string{"true"}); rc != 0 {
		t.Errorf("streamCmdRunner(true) = %d, want 0", rc)
	}
	if rc := runner(t.Context(), []string{"false"}); rc == 0 {
		t.Error("streamCmdRunner(false) expected non-zero")
	}
	if rc := runner(t.Context(), []string{"nonexistent-binary-www-test"}); rc != 1 {
		t.Errorf("streamCmdRunner(missing) = %d, want 1", rc)
	}
}
