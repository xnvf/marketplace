package control

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"marketplace/internal/shared"
)

type responseStatusRecorder struct {
	http.ResponseWriter
	statusCode   int
	bytesWritten int64
}

func (r *responseStatusRecorder) WriteHeader(statusCode int) {
	if r.statusCode == 0 || r.statusCode == http.StatusOK {
		r.statusCode = statusCode
	}
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *responseStatusRecorder) Write(data []byte) (int, error) {
	if r.statusCode == 0 {
		r.statusCode = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(data)
	r.bytesWritten += int64(n)
	return n, err
}

func (s *Server) withOperationLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &responseStatusRecorder{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(rec, r)
		if shouldSkipOperationLog(r.URL.Path) {
			return
		}
		userID, _ := s.auth.HandleSessionUser(r)
		sourceIP, _ := requestClientHost(r)
		entry := shared.OperationLog{
			UserID:         userID,
			Method:         r.Method,
			Path:           safeLogPath(r.URL.Path),
			Module:         requestLogModuleFromPath(r.URL.Path),
			StatusCode:     rec.statusCode,
			DurationMillis: time.Since(start).Milliseconds(),
			BytesWritten:   rec.bytesWritten,
			SourceIP:       sourceIP,
			UserAgent:      r.UserAgent(),
		}
		if rec.statusCode >= 400 {
			entry.ErrorMessage = http.StatusText(rec.statusCode)
		}
		go func() { _ = s.store.InsertOperationLog(context.Background(), entry) }()
	})
}

func shouldSkipOperationLog(path string) bool {
	return strings.HasPrefix(path, "/downloads/") || strings.HasPrefix(path, "/favicon")
}

func safeLogPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return "/"
	}
	return path
}

func requestLogModuleFromPath(path string) string {
	switch {
	case strings.HasPrefix(path, "/api/workspace/"):
		return "workspace"
	case strings.HasPrefix(path, "/v1/"):
		return "openai_gateway"
	case strings.HasPrefix(path, "/api/admin/gateway/"):
		return "api_gateway"
	case strings.HasPrefix(path, "/api/admin/ai/"):
		return "ai_platform"
	case strings.HasPrefix(path, "/api/admin/enroll/") || strings.Contains(path, "/enroll/"):
		return "enrollment"
	case strings.HasPrefix(path, "/api/admin/diagnostics"):
		return "diagnostics"
	case strings.HasPrefix(path, "/api/admin/"):
		return "admin"
	case strings.HasPrefix(path, "/api/auth/"):
		return "auth"
	case strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/dashboard/") || strings.HasPrefix(path, "/workspace/"):
		return "frontend"
	default:
		return "other"
	}
}

func (s *Server) handleAdminOperationLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	limit := atoiSafe(strings.TrimSpace(r.URL.Query().Get("limit")))
	offset := atoiSafe(strings.TrimSpace(r.URL.Query().Get("offset")))
	items, err := s.store.ListOperationLogs(r.Context(), limit, offset, strings.TrimSpace(r.URL.Query().Get("module")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, items)
}

func (s *Server) handleAdminDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	modules := s.collectDiagnostics(r.Context())
	writeJSON(w, buildDiagnosticReport(modules, time.Now().UTC()))
}

func (s *Server) collectDiagnostics(ctx context.Context) []shared.DiagnosticModule {
	modules := []shared.DiagnosticModule{
		{Name: "主控", Key: "control", Checks: []shared.DiagnosticCheck{
			s.timedCheck("运行配置", func() error { _ = s.currentSettings(); return nil }),
			s.timedCheck("资源池登记表", func() error { _, err := s.store.ListManagedPools(ctx); return err }),
			s.timedCheck("组织与项目空间", func() error { _, err := s.store.ListProjectSpaces(ctx, ""); return err }),
		}},
		{Name: "AI 与 API 网关", Key: "ai_gateway", Checks: []shared.DiagnosticCheck{
			s.timedCheck("模型资产", func() error { _, err := s.store.ListAIModelReleases(ctx); return err }),
			s.timedCheck("运行服务", func() error { _, err := s.store.ListAIServiceInstances(ctx, ""); return err }),
			s.timedCheck("服务Key", func() error { _, err := s.store.ListAIServiceInstances(ctx, ""); return err }),
			s.timedCheck("最近用量", func() error { _, err := s.store.ListAIUsage(ctx, "", 5); return err }),
		}},
	}
	pools, err := s.store.ListManagedPools(ctx)
	poolChecks := []shared.DiagnosticCheck{s.checkFromError("资源池列表", err, 0)}
	for _, pool := range pools {
		pool := pool
		poolChecks = append(poolChecks, s.timedCheck("副主控 "+pool.Name+" /health", func() error {
			if strings.TrimSpace(pool.Endpoint) == "" {
				return fmt.Errorf("endpoint is empty")
			}
			endpoint := strings.TrimRight(s.normalizePoolEndpoint(pool.Endpoint), "/") + "/pool/health"
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return err
			}
			if strings.TrimSpace(pool.Token) != "" {
				req.Header.Set("X-Cqyd-Token", pool.Token)
			}
			resp, err := s.httpClient.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 300 {
				return fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			return nil
		}))
	}
	modules = append(modules, shared.DiagnosticModule{Name: "资源池与副主控", Key: "pools", Checks: poolChecks})
	return finalizeDiagnosticModules(modules)
}

func (s *Server) timedCheck(name string, fn func() error) shared.DiagnosticCheck {
	start := time.Now()
	err := fn()
	return s.checkFromError(name, err, time.Since(start).Milliseconds())
}

func (s *Server) checkFromError(name string, err error, durationMillis int64) shared.DiagnosticCheck {
	if err != nil {
		return shared.DiagnosticCheck{Name: name, Status: "error", Message: err.Error(), DurationMillis: durationMillis}
	}
	return shared.DiagnosticCheck{Name: name, Status: "ok", DurationMillis: durationMillis}
}

func finalizeDiagnosticModules(modules []shared.DiagnosticModule) []shared.DiagnosticModule {
	for i := range modules {
		status := "ok"
		for _, check := range modules[i].Checks {
			switch check.Status {
			case "error":
				status = "error"
			case "warn":
				if status != "error" {
					status = "warn"
				}
			}
		}
		modules[i].Status = status
	}
	return modules
}

func buildDiagnosticReport(modules []shared.DiagnosticModule, generatedAt time.Time) shared.DiagnosticReport {
	modules = finalizeDiagnosticModules(modules)
	report := shared.DiagnosticReport{Status: "ok", GeneratedAt: generatedAt, Modules: modules}
	for _, module := range modules {
		for _, check := range module.Checks {
			report.TotalChecks++
			switch check.Status {
			case "error":
				report.ErrorChecks++
				report.Status = "error"
			case "warn":
				report.WarnChecks++
				if report.Status != "error" {
					report.Status = "warn"
				}
			default:
				report.OKChecks++
			}
		}
	}
	return report
}

func selectReachableEndpoint(ctx context.Context, client *http.Client, candidates []shared.ConnectionEndpointCandidate, probePath, token string) (shared.ConnectionEndpointCandidate, []shared.ConnectionEndpointCandidate) {
	ordered := prioritizeConnectionCandidates(candidates)
	checked := make([]shared.ConnectionEndpointCandidate, 0, len(ordered))
	var first shared.ConnectionEndpointCandidate
	for i, candidate := range ordered {
		if i == 0 {
			first = candidate
		}
		probe := probeConnectionEndpoint(ctx, client, candidate, probePath, token)
		checked = append(checked, probe)
		if probe.Reachable {
			probe.Selected = true
			checked[len(checked)-1] = probe
			return probe, checked
		}
	}
	if len(checked) > 0 {
		first = checked[0]
	}
	return first, checked
}

func prioritizeConnectionCandidates(candidates []shared.ConnectionEndpointCandidate) []shared.ConnectionEndpointCandidate {
	out := make([]shared.ConnectionEndpointCandidate, 0, len(candidates))
	seen := map[string]struct{}{}
	for _, preferredScope := range []string{"private", "public", "local", "unknown"} {
		for _, candidate := range candidates {
			candidate.URL = strings.TrimRight(normalizeHTTPEndpoint(candidate.URL), "/")
			if candidate.URL == "" {
				continue
			}
			if _, ok := seen[candidate.URL]; ok {
				continue
			}
			scope := strings.ToLower(strings.TrimSpace(candidate.Scope))
			if scope == "" {
				scope = classifyEndpointScope(candidate.URL)
				candidate.Scope = scope
			}
			if scope != preferredScope {
				continue
			}
			seen[candidate.URL] = struct{}{}
			out = append(out, candidate)
		}
	}
	return out
}

func probeConnectionEndpoint(ctx context.Context, client *http.Client, candidate shared.ConnectionEndpointCandidate, probePath, token string) shared.ConnectionEndpointCandidate {
	start := time.Now()
	candidate.URL = strings.TrimRight(normalizeHTTPEndpoint(candidate.URL), "/")
	candidate.Status = "unreachable"
	if candidate.URL == "" {
		candidate.Message = "endpoint is empty"
		return candidate
	}
	if strings.TrimSpace(probePath) == "" {
		probePath = "/"
	}
	probeURL := candidate.URL + "/" + strings.TrimLeft(probePath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		candidate.Message = err.Error()
		return candidate
	}
	if strings.TrimSpace(token) != "" {
		req.Header.Set("X-Cqyd-Token", token)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	candidate.DurationMillis = time.Since(start).Milliseconds()
	if err != nil {
		candidate.Message = err.Error()
		return candidate
	}
	defer resp.Body.Close()
	if resp.StatusCode < 500 {
		candidate.Reachable = true
		candidate.Status = "reachable"
		candidate.Message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return candidate
	}
	candidate.Message = fmt.Sprintf("HTTP %d", resp.StatusCode)
	return candidate
}

func classifyEndpointScope(endpoint string) string {
	u, err := url.Parse(normalizeHTTPEndpoint(endpoint))
	if err != nil {
		return "unknown"
	}
	host := strings.Trim(u.Hostname(), "[]")
	if isLocalHost(host) {
		return "local"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "public"
	}
	if ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return "private"
	}
	return "public"
}

func isLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func allowLocalCommunicationEndpoints() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CQYD_ALLOW_LOCAL_ENDPOINTS"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func validateRoutableHTTPEndpoint(endpoint, label string) (string, error) {
	endpoint = strings.TrimRight(normalizeHTTPEndpoint(endpoint), "/")
	if endpoint == "" {
		return "", fmt.Errorf("%s required", label)
	}
	u, err := url.Parse(endpoint)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return "", fmt.Errorf("%s invalid: %s", label, endpoint)
	}
	host := strings.Trim(u.Hostname(), "[]")
	if allowLocalCommunicationEndpoints() {
		return endpoint, nil
	}
	if isLocalHost(host) || host == "0.0.0.0" || host == "::" {
		return "", fmt.Errorf("%s must be reachable from another host, got %s; set CQYD_ALLOW_LOCAL_ENDPOINTS=1 only for single-machine development", label, endpoint)
	}
	return endpoint, nil
}
