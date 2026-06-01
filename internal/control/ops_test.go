package control

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"marketplace/internal/config"
	"marketplace/internal/shared"
)

func TestResponseStatusRecorderCapturesStatusAndBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	wrapped := &responseStatusRecorder{ResponseWriter: rec, statusCode: http.StatusOK}

	wrapped.WriteHeader(http.StatusCreated)
	_, _ = wrapped.Write([]byte("created"))

	if wrapped.statusCode != http.StatusCreated {
		t.Fatalf("status = %d", wrapped.statusCode)
	}
	if wrapped.bytesWritten != int64(len("created")) {
		t.Fatalf("bytes = %d", wrapped.bytesWritten)
	}
}

func TestRequestLogModuleFromPath(t *testing.T) {
	cases := map[string]string{
		"/v1/models":              "openai_gateway",
		"/api/workspace/services": "workspace",
		"/v1/chat/completions":    "openai_gateway",
		"/admin/":                 "frontend",
	}
	for path, want := range cases {
		if got := requestLogModuleFromPath(path); got != want {
			t.Fatalf("module(%s) = %s, want %s", path, got, want)
		}
	}
}

func TestImageProgressAliasIgnoresTemplateName(t *testing.T) {
	first := imageProgressAlias("debug-template", "vllm/vllm-openai:latest")
	second := imageProgressAlias("production-template", "docker.io/vllm/vllm-openai:latest")
	if first != second {
		t.Fatalf("same image should use same progress alias, got %q and %q", first, second)
	}
	if strings.Contains(first, "debug-template") || strings.Contains(first, "production-template") {
		t.Fatalf("image progress alias must not include template name: %q", first)
	}
}

func TestRequestClientHostIgnoresForwardedForByDefault(t *testing.T) {
	t.Setenv("CQYD_TRUST_PROXY_HEADERS", "")
	t.Setenv("cqyd_TRUST_PROXY_HEADERS", "")
	t.Setenv("cqyd_SERVER_TRUST_PROXY_HEADERS", "")
	req := httptest.NewRequest(http.MethodGet, "/api/admin/pools", nil)
	req.RemoteAddr = "10.0.0.8:4567"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	got, err := requestClientHost(req)
	if err != nil {
		t.Fatal(err)
	}
	if got != "10.0.0.8" {
		t.Fatalf("client host = %s, want remote addr", got)
	}
}

func TestRequestClientHostUsesForwardedForWhenTrusted(t *testing.T) {
	t.Setenv("CQYD_TRUST_PROXY_HEADERS", "true")
	req := httptest.NewRequest(http.MethodGet, "/api/admin/pools", nil)
	req.RemoteAddr = "10.0.0.8:4567"
	req.Header.Set("X-Forwarded-For", "203.0.113.99, 10.0.0.8")
	got, err := requestClientHost(req)
	if err != nil {
		t.Fatal(err)
	}
	if got != "203.0.113.99" {
		t.Fatalf("client host = %s, want forwarded host", got)
	}
}

func TestTaskCallbackURLUsesConfiguredReachableEndpoint(t *testing.T) {
	s := &Server{
		settings: shared.ServerRuntimeSettings{ControlCallbackEndpoint: "http://140.245.56.25:28080"},
		cfg:      config.ServerConfig{ListenAddr: "0.0.0.0:28080"},
	}
	got := s.taskCallbackURL(context.Background(), shared.ManagedPool{ID: "pool-a001"})
	if got != "http://140.245.56.25:28080/api/pools/task-result" {
		t.Fatalf("callback url = %q", got)
	}
}

func TestCallbackURLFromEndpointRejectsLoopback(t *testing.T) {
	for _, endpoint := range []string{"http://127.0.0.1:28080", "localhost:28080"} {
		if got := callbackURLFromEndpoint(endpoint); got != "" {
			t.Fatalf("loopback endpoint %q produced callback %q", endpoint, got)
		}
	}
}

func TestBuildDiagnosticReportSummarizesFailedChecks(t *testing.T) {
	report := buildDiagnosticReport([]shared.DiagnosticModule{
		{Name: "主控", Checks: []shared.DiagnosticCheck{{Name: "数据库", Status: "ok"}, {Name: "对象存储", Status: "error", Message: "unreachable"}}},
		{Name: "副主控", Checks: []shared.DiagnosticCheck{{Name: "资源池", Status: "warn"}}},
	}, time.Unix(10, 0).UTC())
	if report.Status != "error" {
		t.Fatalf("status = %s", report.Status)
	}
	if report.TotalChecks != 3 || report.ErrorChecks != 1 || report.WarnChecks != 1 {
		t.Fatalf("counters = %#v", report)
	}
}

func TestSelectReachableEndpointPrefersPrivateCandidate(t *testing.T) {
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer private.Close()
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer public.Close()

	candidates := []shared.ConnectionEndpointCandidate{
		{Name: "public", URL: public.URL, Scope: "public"},
		{Name: "private", URL: private.URL, Scope: "private"},
	}
	selected, checked := selectReachableEndpoint(context.Background(), http.DefaultClient, candidates, "/pool/health", "")
	if selected.URL != private.URL {
		t.Fatalf("selected endpoint = %q, want private %q; checked=%+v", selected.URL, private.URL, checked)
	}
	if !selected.Reachable || selected.Status != "reachable" {
		t.Fatalf("selected not marked reachable: %+v", selected)
	}
}

func TestSelectReachableEndpointFallsBackToPublicCandidate(t *testing.T) {
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer public.Close()

	candidates := []shared.ConnectionEndpointCandidate{
		{Name: "private", URL: "http://127.0.0.1:1", Scope: "private"},
		{Name: "public", URL: public.URL, Scope: "public"},
	}
	selected, checked := selectReachableEndpoint(context.Background(), http.DefaultClient, candidates, "/pool/health", "")
	if selected.URL != public.URL {
		t.Fatalf("selected endpoint = %q, want public %q; checked=%+v", selected.URL, public.URL, checked)
	}
}

func TestShouldExposeLocalEndpointIPSkipsContainerAndClusterNetworks(t *testing.T) {
	cases := map[string]bool{
		"172.16.0.208":  true,
		"192.168.2.14":  true,
		"10.0.0.8":      true,
		"140.245.56.25": true,
		"172.17.0.1":    false,
		"172.30.0.1":    false,
		"10.42.0.1":     false,
		"10.43.0.1":     false,
	}
	for raw, want := range cases {
		if got := shouldExposeLocalEndpointIP(net.ParseIP(raw)); got != want {
			t.Fatalf("shouldExposeLocalEndpointIP(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestFetchPoolDashboardNodesUsesTokenRoute(t *testing.T) {
	var gotPath, gotToken string
	poold := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotToken = r.Header.Get("X-Cqyd-Token")
		if gotPath != "/pool/dashboard-nodes?hours=24" {
			t.Fatalf("path = %s", gotPath)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"node": map[string]any{"base": map[string]any{"id": "node-01", "name": "node-01"}}, "cpu_usage": 12.5}})
	}))
	defer poold.Close()

	s := &Server{httpClient: poold.Client()}
	items, err := s.fetchPoolDashboardNodes(context.Background(), config.PoolTarget{ID: "pool-a001", Endpoint: poold.URL, Token: "pool-token"}, 24)
	if err != nil {
		t.Fatal(err)
	}
	if gotToken != "pool-token" {
		t.Fatalf("token = %q", gotToken)
	}
	if len(items) != 1 || items[0]["cpu_usage"] == nil {
		t.Fatalf("items = %#v", items)
	}
}

func TestFetchPoolOperationLogsUsesTokenRoute(t *testing.T) {
	var gotPath, gotToken string
	poold := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotToken = r.Header.Get("X-Cqyd-Token")
		if gotPath != "/pool/operation-logs?limit=50" {
			t.Fatalf("path = %s", gotPath)
		}
		_ = json.NewEncoder(w).Encode([]shared.OperationLog{{ID: 7, Method: "GET", Path: "/pool/cache-inventory", StatusCode: 200}})
	}))
	defer poold.Close()

	s := &Server{httpClient: poold.Client()}
	items, err := s.fetchPoolOperationLogs(context.Background(), config.PoolTarget{ID: "pool-a001", Endpoint: poold.URL, Token: "pool-token"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if gotToken != "pool-token" {
		t.Fatalf("token = %q", gotToken)
	}
	if len(items) != 1 || items[0].ID != 7 {
		t.Fatalf("items = %#v", items)
	}
}

func TestFilterCacheInventoryForAssetsKeepsOnlyRegisteredBusinessAssets(t *testing.T) {
	modelID := "model-keep"
	imageID := stableControlImageReleaseID("vllm/vllm-openai:latest", "")
	inv := shared.PoolCacheInventory{
		PoolID: "pool-a001",
		Models: []shared.PoolModelCacheEntry{
			{ModelReleaseID: modelID, ModelAlias: "qwen", LocalPath: "/cache/qwen"},
			{ModelAlias: "smoke-model", LocalPath: "/cache/smoke"},
		},
		Images: []shared.PoolImageCacheEntry{
			{Ref: "docker.io/vllm/vllm-openai:latest", ImageDigest: "sha256:vllm", Status: "ready"},
			{Ref: "docker.io/rancher/mirrored-pause:3.6", ImageDigest: "sha256:pause", Status: "ready"},
			{Ref: "sha256:shortalias", ImageDigest: "sha256:vllm", Status: "ready"},
		},
		Nodes: []shared.NodeCacheInventory{{
			NodeID: "node-01",
			Models: []shared.NodeModelCacheEntry{{ModelReleaseID: modelID, Path: "/node/qwen-empty", Status: "present"}, {ModelReleaseID: modelID, Path: "/node/qwen", SizeBytes: 1024, Status: "ready"}, {Path: "/node/legacy"}},
			Images: []shared.PoolImageCacheEntry{{Ref: "docker.io/vllm/vllm-openai:latest", ImageDigest: "sha256:vllm"}, {Ref: "busybox:latest", ImageDigest: "sha256:busybox"}},
		}},
	}
	got := filterCacheInventoryForAssets(inv,
		[]shared.AIModelRelease{{ID: modelID, PoolID: "pool-a001"}},
		[]shared.AIServiceTemplate{{Name: "vllm-runtime", Image: "vllm/vllm-openai:latest", PoolID: "pool-a001"}},
		"pool-a001",
	)
	if len(got.Models) != 1 || got.Models[0].ModelReleaseID != modelID {
		t.Fatalf("models = %#v", got.Models)
	}
	if len(got.Images) != 1 || got.Images[0].ImageReleaseID != imageID || got.Images[0].Ref != "docker.io/vllm/vllm-openai:latest" {
		t.Fatalf("images = %#v", got.Images)
	}
	if got.Images[0].Name != "vllm-runtime" || got.Nodes[0].Images[0].Name != "vllm-runtime" {
		t.Fatalf("image names = pool %#v node %#v", got.Images, got.Nodes[0].Images)
	}
	if len(got.Nodes) != 1 || len(got.Nodes[0].Models) != 1 || len(got.Nodes[0].Images) != 1 {
		t.Fatalf("nodes = %#v", got.Nodes)
	}
}
