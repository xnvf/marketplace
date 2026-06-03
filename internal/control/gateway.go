package control

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"marketplace/internal/serverdb"
	"marketplace/internal/shared"
)

const maxGatewayUsageCapture = 4 << 20
const marketplaceRuntimeCacheTTL = 2 * time.Second

type marketplaceRuntimeCache struct {
	mu       sync.RWMutex
	expires  time.Time
	models   []shared.MarketplaceModel
	channels []shared.MarketplaceChannel
	settings shared.MarketplaceSystemSettings
}

func (s *Server) marketplaceRuntimeSnapshot(ctx context.Context) ([]shared.MarketplaceModel, []shared.MarketplaceChannel, shared.MarketplaceSystemSettings, error) {
	now := time.Now()
	s.mktCache.mu.RLock()
	if now.Before(s.mktCache.expires) {
		models := append([]shared.MarketplaceModel(nil), s.mktCache.models...)
		channels := append([]shared.MarketplaceChannel(nil), s.mktCache.channels...)
		settings := s.mktCache.settings
		s.mktCache.mu.RUnlock()
		return models, channels, settings, nil
	}
	s.mktCache.mu.RUnlock()

	models, err := s.store.ListMarketplaceModels(ctx)
	if err != nil {
		return nil, nil, shared.MarketplaceSystemSettings{}, err
	}
	settings, _ := s.store.GetMarketplaceSystemSettings(ctx)
	channels, _ := s.store.ListMarketplaceChannels(ctx)

	s.mktCache.mu.Lock()
	s.mktCache.models = append([]shared.MarketplaceModel(nil), models...)
	s.mktCache.channels = append([]shared.MarketplaceChannel(nil), channels...)
	s.mktCache.settings = settings
	s.mktCache.expires = now.Add(marketplaceRuntimeCacheTTL)
	s.mktCache.mu.Unlock()
	return models, channels, settings, nil
}

type openAIUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
}

type openAIModelList struct {
	Object string        `json:"object"`
	Data   []openAIModel `json:"data"`
}

type openAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type gatewayServiceContext struct {
	Key     shared.AIServiceKey
	Service shared.AIServiceInstance
}

type openAIErrorPayload struct {
	Error openAIError `json:"error"`
}

type openAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param,omitempty"`
	Code    string `json:"code,omitempty"`
}

func writeOpenAIError(w http.ResponseWriter, status int, message string, errorType string) {
	if strings.TrimSpace(errorType) == "" {
		errorType = "invalid_request_error"
	}
	setOpenAICORSHeaders(w.Header())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(openAIErrorPayload{
		Error: openAIError{
			Message: message,
			Type:    errorType,
		},
	})
}

func setOpenAICORSHeaders(header http.Header) {
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, OpenAI-Beta, OpenAI-Organization")
}

func writeOpenAICORSPreflight(w http.ResponseWriter) {
	setOpenAICORSHeaders(w.Header())
	w.WriteHeader(http.StatusNoContent)
}

func bearerTokenFromRequest(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	parts := strings.Fields(auth)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func openAIUsageFromResponse(data []byte) openAIUsage {
	if usage, ok := openAIUsageFromJSON(data); ok {
		return usage
	}
	var last openAIUsage
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		idx := bytes.Index(line, []byte("data:"))
		if idx < 0 {
			continue
		}
		payload := bytes.TrimSpace(line[idx+len("data:"):])
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		if usage, ok := openAIUsageFromJSON(payload); ok {
			last = usage
		}
	}
	return last
}

func openAIUsageFromJSON(data []byte) (openAIUsage, bool) {
	var payload struct {
		Usage struct {
			PromptTokens             int64 `json:"prompt_tokens"`
			CompletionTokens         int64 `json:"completion_tokens"`
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			TotalTokens              int64 `json:"total_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			PromptTokensDetails      struct {
				CachedTokens        int64 `json:"cached_tokens"`
				CacheReadTokens     int64 `json:"cache_read_tokens"`
				CacheCreationTokens int64 `json:"cache_creation_tokens"`
			} `json:"prompt_tokens_details"`
			InputTokensDetails struct {
				CachedTokens        int64 `json:"cached_tokens"`
				CacheReadTokens     int64 `json:"cache_read_tokens"`
				CacheCreationTokens int64 `json:"cache_creation_tokens"`
			} `json:"input_tokens_details"`
			InputTokenDetails struct {
				CacheRead     int64 `json:"cache_read"`
				CacheCreation int64 `json:"cache_creation"`
			} `json:"input_token_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return openAIUsage{}, false
	}
	cachedTokens := payload.Usage.PromptTokensDetails.CachedTokens
	if cachedTokens == 0 {
		cachedTokens = payload.Usage.PromptTokensDetails.CacheReadTokens
	}
	if cachedTokens == 0 {
		cachedTokens = payload.Usage.InputTokensDetails.CachedTokens
	}
	if cachedTokens == 0 {
		cachedTokens = payload.Usage.InputTokensDetails.CacheReadTokens
	}
	if cachedTokens == 0 {
		cachedTokens = payload.Usage.InputTokenDetails.CacheRead
	}
	if cachedTokens == 0 {
		cachedTokens = payload.Usage.CacheReadInputTokens
	}
	cacheWriteTokens := payload.Usage.PromptTokensDetails.CacheCreationTokens
	if cacheWriteTokens == 0 {
		cacheWriteTokens = payload.Usage.InputTokensDetails.CacheCreationTokens
	}
	if cacheWriteTokens == 0 {
		cacheWriteTokens = payload.Usage.InputTokenDetails.CacheCreation
	}
	if cacheWriteTokens == 0 {
		cacheWriteTokens = payload.Usage.CacheCreationInputTokens
	}
	promptTokens := payload.Usage.PromptTokens
	if promptTokens == 0 {
		promptTokens = payload.Usage.InputTokens
	}
	completionTokens := payload.Usage.CompletionTokens
	if completionTokens == 0 {
		completionTokens = payload.Usage.OutputTokens
	}
	usage := openAIUsage{
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		TotalTokens:      payload.Usage.TotalTokens,
		CachedTokens:     cachedTokens,
		CacheWriteTokens: cacheWriteTokens,
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage, usage.PromptTokens > 0 || usage.CompletionTokens > 0 || usage.TotalTokens > 0
}

func openAIModelFromRequest(data []byte) string {
	return openAIModelFromRequestBody("application/json", data)
}

func openAIModelFromRequestBody(contentType string, data []byte) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data") {
		if model := openAIModelFromMultipart(contentType, data); model != "" {
			return model
		}
	}
	var payload struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

func openAIModelFromMultipart(contentType string, data []byte) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return ""
	}
	reader := multipart.NewReader(bytes.NewReader(data), boundary)
	form, err := reader.ReadForm(1 << 20)
	if err != nil {
		return ""
	}
	defer form.RemoveAll()
	if values := form.Value["model"]; len(values) > 0 {
		return strings.TrimSpace(values[0])
	}
	return ""
}

func openAIModelsResponse(service shared.AIServiceInstance) openAIModelList {
	return openAIModelList{
		Object: "list",
		Data: []openAIModel{
			openAIModelResponse(service),
		},
	}
}

func backendModelNameForSpec(spec shared.AIServiceDeploySpec) string {
	if alias := strings.TrimSpace(spec.ModelAlias); alias != "" {
		return alias
	}
	if path := strings.TrimSpace(spec.ModelMountPath); path != "" {
		return path
	}
	if spec.Env != nil {
		if path := strings.TrimSpace(spec.Env["CQYD_MODEL_LOCAL_PATH"]); path != "" {
			return path
		}
	}
	return ""
}

func rewriteOpenAIRequestModelForBackend(body []byte, publicModel string, spec shared.AIServiceDeploySpec) ([]byte, bool) {
	backendModel := backendModelNameForSpec(spec)
	publicModel = strings.TrimSpace(publicModel)
	if backendModel == "" || publicModel == "" || backendModel == publicModel {
		return body, false
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, false
	}
	current, ok := payload["model"].(string)
	if !ok || strings.TrimSpace(current) == "" || strings.TrimSpace(current) != publicModel {
		return body, false
	}
	payload["model"] = backendModel
	out, err := json.Marshal(payload)
	if err != nil {
		return body, false
	}
	return out, true
}

func buildGatewayServiceViews(services []shared.AIServiceInstance, organizations []shared.Organization) []shared.GatewayServiceView {
	orgNames := make(map[string]string, len(organizations))
	for _, org := range organizations {
		orgNames[strings.TrimSpace(org.ID)] = strings.TrimSpace(org.Name)
	}
	views := make([]shared.GatewayServiceView, 0, len(services))
	for _, service := range services {
		views = append(views, shared.GatewayServiceView{
			ID:                service.ID,
			Name:              service.Name,
			OrganizationID:    service.OrganizationID,
			OrganizationName:  orgNames[strings.TrimSpace(service.OrganizationID)],
			ModelAlias:        service.ModelAlias,
			CurrentRevisionID: service.CurrentRevisionID,
			DesiredState:      service.DesiredState,
			Replicas:          service.Replicas,
			Enabled:           service.Enabled,
			CreatedAt:         service.CreatedAt,
			UpdatedAt:         service.UpdatedAt,
		})
	}
	return views
}

func openAIModelResponse(service shared.AIServiceInstance) openAIModel {
	created := service.CreatedAt.Unix()
	if created < 0 {
		created = 0
	}
	return openAIModel{
		ID:      service.ModelAlias,
		Object:  "model",
		Created: created,
		OwnedBy: service.OrganizationID,
	}
}

func (s *Server) gatewayServiceFromRequest(r *http.Request) (gatewayServiceContext, int, string) {
	token := bearerTokenFromRequest(r)
	if token == "" {
		return gatewayServiceContext{}, http.StatusUnauthorized, "missing bearer token"
	}
	key, err := s.store.GetAIServiceKeyByValue(r.Context(), token)
	if err != nil || !key.Enabled {
		return gatewayServiceContext{}, http.StatusUnauthorized, "invalid service key"
	}
	service, err := s.store.GetAIServiceInstance(r.Context(), key.ServiceInstanceID)
	if err != nil || !service.Enabled {
		return gatewayServiceContext{}, http.StatusNotFound, "service not found"
	}
	return gatewayServiceContext{Key: key, Service: service}, 0, ""
}

func isMarketplaceToken(token string) bool {
	return strings.HasPrefix(strings.TrimSpace(token), "cqyd-mkt-")
}

func marketplaceCapabilityFromPath(path string) string {
	path = strings.TrimSpace(path)
	switch {
	case path == "/v1/chat/completions":
		return "chat"
	case path == "/v1/completions":
		return "completion"
	case path == "/v1/embeddings":
		return "embedding"
	case path == "/v1/responses":
		return "responses"
	case strings.HasPrefix(path, "/v1/images/"):
		return "image"
	case strings.HasPrefix(path, "/v1/audio/"):
		return "audio"
	case path == "/v1/rerank" || path == "/v1/reranks":
		return "rerank"
	default:
		return "unknown"
	}
}

func marketplaceProxyTargetPath(path string) string {
	switch marketplaceCapabilityFromPath(path) {
	case "chat":
		return "/v1/chat/completions"
	case "completion":
		return "/v1/completions"
	case "embedding":
		return "/v1/embeddings"
	case "responses":
		return "/v1/responses"
	case "image":
		return path
	case "audio":
		return path
	case "rerank":
		return path
	default:
		return ""
	}
}

func writeMarketplaceUnsupportedCapability(w http.ResponseWriter, path string) {
	capability := marketplaceCapabilityFromPath(path)
	if capability == "unknown" {
		capability = strings.Trim(strings.TrimPrefix(path, "/v1/"), "/")
	}
	if capability == "" {
		capability = "unknown"
	}
	writeOpenAIError(w, http.StatusNotImplemented, fmt.Sprintf("marketplace capability %s is not enabled yet", capability), "invalid_request_error")
}

func marketplaceProxyRequestURL(base, targetPath string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		targetPath = "/v1/chat/completions"
	}
	return appendMarketplacePath(base, targetPath)
}

func (s *Server) handleOpenAIModels(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	tokenValue := bearerTokenFromRequest(r)
	if isMarketplaceToken(tokenValue) {
		writeOpenAIError(w, http.StatusUnauthorized, "marketplace keys are only accepted by Marketplace", "invalid_request_error")
		return
	}
	ctx, status, message := s.gatewayServiceFromRequest(r)
	if status != 0 {
		writeOpenAIError(w, status, message, "invalid_request_error")
		return
	}
	setOpenAICORSHeaders(w.Header())
	writeJSON(w, openAIModelsResponse(ctx.Service))
}

func (s *Server) handleOpenAIModelDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	modelID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/")
	if modelID == "" {
		writeOpenAIError(w, http.StatusBadRequest, "model id is required", "invalid_request_error")
		return
	}
	ctx, status, message := s.gatewayServiceFromRequest(r)
	if status != 0 {
		writeOpenAIError(w, status, message, "invalid_request_error")
		return
	}
	if modelID != ctx.Service.ModelAlias {
		writeOpenAIError(w, http.StatusNotFound, "model not found", "invalid_request_error")
		return
	}
	setOpenAICORSHeaders(w.Header())
	writeJSON(w, openAIModelResponse(ctx.Service))
}

func (s *Server) handleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}

	if isMarketplaceToken(bearerTokenFromRequest(r)) {
		writeOpenAIError(w, http.StatusUnauthorized, "marketplace keys are only accepted by Marketplace", "invalid_request_error")
		return
	}
	s.handleOpenAIMeteredProxy(w, r, "/v1/chat/completions")
}

func (s *Server) handleOpenAICompletions(w http.ResponseWriter, r *http.Request) {
	if isMarketplaceToken(bearerTokenFromRequest(r)) {
		writeOpenAIError(w, http.StatusUnauthorized, "marketplace keys are only accepted by Marketplace", "invalid_request_error")
		return
	}
	s.handleOpenAIMeteredProxy(w, r, "/v1/completions")
}

func (s *Server) handleOpenAIEmbeddings(w http.ResponseWriter, r *http.Request) {
	if isMarketplaceToken(bearerTokenFromRequest(r)) {
		writeOpenAIError(w, http.StatusUnauthorized, "marketplace keys are only accepted by Marketplace", "invalid_request_error")
		return
	}
	s.handleOpenAIMeteredProxy(w, r, "/v1/embeddings")
}

func (s *Server) handleOpenAIMeteredProxy(w http.ResponseWriter, r *http.Request, targetPath string) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	serviceCtx, authStatus, message := s.gatewayServiceFromRequest(r)
	if authStatus != 0 {
		writeOpenAIError(w, authStatus, message, "invalid_request_error")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.handleOpenAIServiceKeyProxy(w, r, serviceCtx, targetPath, body)
}

func (s *Server) handleOpenAIServiceKeyProxy(w http.ResponseWriter, r *http.Request, authCtx gatewayServiceContext, targetPath string, body []byte) {
	key := authCtx.Key
	service := authCtx.Service
	if strings.TrimSpace(service.CurrentRevisionID) == "" {
		writeOpenAIError(w, http.StatusConflict, "service has no current revision", "service_unavailable_error")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(service.DesiredState), "running") {
		writeOpenAIError(w, http.StatusConflict, "service is not running", "service_unavailable_error")
		return
	}
	if ok, err := s.organizationHasTokenQuota(r.Context(), service.OrganizationID); err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	} else if !ok {
		writeOpenAIError(w, http.StatusPaymentRequired, "organization token quota exhausted", "insufficient_quota")
		return
	}
	if requestedModel := openAIModelFromRequest(body); requestedModel != "" && requestedModel != service.ModelAlias {
		writeOpenAIError(w, http.StatusBadRequest, fmt.Sprintf("model %q is not served by this key", requestedModel), "invalid_request_error")
		return
	}
	resp, service, err := s.proxyOpenAIToInternalService(r, service, targetPath, bytes.NewReader(body))
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	defer resp.Body.Close()
	captured := writeGatewayProxyResponse(w, resp)
	usage := openAIUsageFromResponse(captured)
	meteringCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.store.RecordAIUsage(meteringCtx, shared.AIUsageRecordRequest{
		OrganizationID:    service.OrganizationID,
		ServiceInstanceID: service.ID,
		ServiceKeyID:      key.ID,
		TargetType:        "internal_service",
		ModelAlias:        service.ModelAlias,
		PromptTokens:      usage.PromptTokens,
		CompletionTokens:  usage.CompletionTokens,
		TotalTokens:       usage.TotalTokens,
		Source:            "openai_gateway",
		MeteringStatus:    meteringStatusForUsage(usage),
	})
	_ = s.store.TouchAIServiceKeyLastUsed(meteringCtx, key.ID)
}

func meteringStatusForUsage(usage openAIUsage) string {
	if usage.TotalTokens == 0 {
		return "missing_usage"
	}
	return "actual"
}

func writeGatewayProxyResponse(w http.ResponseWriter, resp *http.Response) []byte {
	return writeGatewayProxyResponseWithStatus(w, resp, resp.StatusCode)
}

func writeGatewayProxyResponseWithStatus(w http.ResponseWriter, resp *http.Response, statusCode int) []byte {
	setOpenAICORSHeaders(w.Header())
	copyGatewayHeaders(w.Header(), resp.Header)
	w.WriteHeader(statusCode)
	return copyAndCapture(w, resp.Body, maxGatewayUsageCapture)
}

func (s *Server) proxyOpenAIToInternalService(r *http.Request, service shared.AIServiceInstance, targetPath string, body io.Reader) (*http.Response, shared.AIServiceInstance, error) {
	revision, err := s.store.GetAIServiceRevision(r.Context(), service.CurrentRevisionID)
	if err != nil {
		return nil, service, fmt.Errorf("current revision not found")
	}
	var spec shared.AIServiceDeploySpec
	if err := json.Unmarshal([]byte(revision.DeploySpecJSON), &spec); err != nil {
		return nil, service, fmt.Errorf("current revision deploy spec is invalid")
	}
	if reqBody, ok := body.(*bytes.Reader); ok {
		buf, _ := io.ReadAll(reqBody)
		if rewritten, changed := rewriteOpenAIRequestModelForBackend(buf, service.ModelAlias, spec); changed {
			body = bytes.NewReader(rewritten)
		} else {
			body = bytes.NewReader(buf)
		}
	}
	resp, err := s.proxyOpenAIToPool(r, service.PoolID, spec, targetPath, body)
	return resp, service, err
}

func (s *Server) organizationHasTokenQuota(ctx context.Context, organizationID string) (bool, error) {
	quota, err := s.store.GetAIOrganizationQuota(ctx, organizationID)
	if err != nil {
		if err == sql.ErrNoRows {
			return true, nil
		}
		return false, err
	}
	if !quota.Enabled {
		return true, nil
	}
	used, err := s.store.SumAIUsageTokensSince(ctx, organizationID, aiQuotaMonthStart(time.Now().UTC()))
	if err != nil {
		return false, err
	}
	return aiTokenQuotaAllows(quota.MonthlyTokenQuota, used), nil
}

func (s *Server) proxyOpenAIToPool(r *http.Request, poolID string, spec shared.AIServiceDeploySpec, targetPath string, body io.Reader) (*http.Response, error) {
	pool, err := s.store.GetManagedPool(r.Context(), poolID)
	if err != nil {
		return nil, fmt.Errorf("pool not found: %s", poolID)
	}
	baseEndpoint, err := url.Parse(s.normalizePoolEndpoint(pool.Endpoint))
	if err != nil {
		return nil, err
	}
	endpoint := poolAIProxyEndpoint(baseEndpoint, r.URL.RawQuery)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, body)
	if err != nil {
		return nil, err
	}
	copyGatewayHeaders(req.Header, r.Header)
	req.Header.Set("X-Cqyd-Token", pool.Token)
	req.Header.Set("X-Cqyd-AI-Namespace", spec.Namespace)
	req.Header.Set("X-Cqyd-AI-Service", spec.K8sServiceName)
	req.Header.Set("X-Cqyd-AI-Port", fmt.Sprintf("%d", spec.Port))
	req.Header.Set("X-Cqyd-AI-Path", targetPath)
	return s.httpClient.Do(req)
}

func poolAIProxyEndpoint(base *url.URL, rawQuery string) string {
	next := *base
	next.Path = strings.TrimRight(next.Path, "/") + "/api/pool/ai/proxy"
	next.RawQuery = rawQuery
	return next.String()
}

func copyGatewayHeaders(dst, src http.Header) {
	for key, values := range src {
		switch strings.ToLower(key) {
		case "authorization", "connection", "content-length", "host", "transfer-encoding":
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func buildMarketplaceUpstreamRequest(ctx context.Context, method, requestURL, contentType string, sourceHeaders http.Header, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	copyGatewayHeaders(req.Header, sourceHeaders)
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	return req, nil
}

func copyAndCapture(w http.ResponseWriter, body io.Reader, limit int) []byte {
	flusher, _ := w.(http.Flusher)
	if limit <= 0 {
		limit = maxGatewayUsageCapture
	}
	tailLimit := limit
	var tail []byte
	buf := make([]byte, 32*1024)
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			tail = append(tail, chunk...)
			if len(tail) > tailLimit {
				tail = append([]byte(nil), tail[len(tail)-tailLimit:]...)
			}
			_, _ = w.Write(chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			break
		}
	}
	return append([]byte(nil), tail...)
}

var mktRateLimiters sync.Map // key: key_id, value: *rateLimiter

type rateLimiter struct {
	mu       sync.Mutex
	tokens   float64
	lastTime time.Time
}

func (rl *rateLimiter) allow(perMin int) bool {
	if perMin <= 0 {
		return true
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	if rl.lastTime.IsZero() {
		rl.lastTime = now
	}
	burst := float64(perMin)
	if rl.tokens > burst {
		rl.tokens = burst
	}
	elapsed := now.Sub(rl.lastTime).Minutes()
	if elapsed > 0 {
		rl.tokens += elapsed * burst
		if rl.tokens > burst {
			rl.tokens = burst
		}
		rl.lastTime = now
	}
	if rl.tokens >= 1 {
		rl.tokens -= 1
		rl.lastTime = now
		return true
	}
	return false
}

func (s *Server) handleMarketplaceOpenAIModels(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	key, err := s.store.GetMarketplaceKeyWithQuota(r.Context(), bearerTokenFromRequest(r))
	if err != nil || !key.Enabled {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key", "invalid_request_error")
		return
	}
	clientIP, _ := requestClientHost(r)
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	var userGroup shared.MarketplaceUserGroup
	if user, userErr := s.store.GetMarketplaceUser(r.Context(), key.UserID); userErr == nil && strings.TrimSpace(user.GroupID) != "" {
		if group, groupErr := s.store.GetMarketplaceUserGroup(r.Context(), user.GroupID); groupErr == nil {
			userGroup = group
		}
	}
	models, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	channels, _ := s.store.ListMarketplaceChannels(r.Context())
	providers, _ := s.store.ListMarketplaceProviders(r.Context())
	visibleModels := marketplaceModelsRoutableToKey(marketplaceModelsVisibleToKey(models, key, userGroup), channels, providers, userGroup)
	items := make([]openAIModel, 0, len(models))
	for _, model := range visibleModels {
		items = append(items, openAIModel{ID: firstNonEmpty(model.DisplayName, model.Name), Object: "model", Created: time.Now().Unix(), OwnedBy: firstNonEmpty(model.Provider, "marketplace")})
	}
	setOpenAICORSHeaders(w.Header())
	writeJSON(w, openAIModelList{Object: "list", Data: items})
}

func (s *Server) handleMarketplaceOpenAIModelDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		writeOpenAICORSPreflight(w)
		return
	}
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	modelID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/")
	if modelID == "" {
		writeOpenAIError(w, http.StatusBadRequest, "model id is required", "invalid_request_error")
		return
	}
	key, err := s.store.GetMarketplaceKeyWithQuota(r.Context(), bearerTokenFromRequest(r))
	if err != nil || !key.Enabled {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key", "invalid_request_error")
		return
	}
	clientIP, _ := requestClientHost(r)
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	var userGroup shared.MarketplaceUserGroup
	if user, userErr := s.store.GetMarketplaceUser(r.Context(), key.UserID); userErr == nil && strings.TrimSpace(user.GroupID) != "" {
		if group, groupErr := s.store.GetMarketplaceUserGroup(r.Context(), user.GroupID); groupErr == nil {
			userGroup = group
		}
	}
	models, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	channels, _ := s.store.ListMarketplaceChannels(r.Context())
	providers, _ := s.store.ListMarketplaceProviders(r.Context())
	visibleModels := marketplaceModelsRoutableToKey(marketplaceModelsVisibleToKey(models, key, userGroup), channels, providers, userGroup)
	for _, model := range visibleModels {
		publicName := firstNonEmpty(model.DisplayName, model.Name)
		if modelID == publicName || modelID == model.Name {
			setOpenAICORSHeaders(w.Header())
			writeJSON(w, openAIModel{ID: publicName, Object: "model", Created: time.Now().Unix(), OwnedBy: firstNonEmpty(model.Provider, "marketplace")})
			return
		}
	}
	writeOpenAIError(w, http.StatusNotFound, "model not found", "invalid_request_error")
}

func rewriteOpenAIRequestModelName(body []byte, requestedModel, upstreamModel string) []byte {
	out, _ := rewriteOpenAIRequestModelNameForContent("application/json", body, requestedModel, upstreamModel)
	return out
}

func rewriteOpenAIRequestModelNameForContent(contentType string, body []byte, requestedModel, upstreamModel string) ([]byte, string) {
	requestedModel = strings.TrimSpace(requestedModel)
	upstreamModel = strings.TrimSpace(upstreamModel)
	if requestedModel == "" || upstreamModel == "" || requestedModel == upstreamModel {
		return body, contentType
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data") {
		if out, outContentType, ok := rewriteOpenAIMultipartModelName(contentType, body, requestedModel, upstreamModel); ok {
			return out, outContentType
		}
		return body, contentType
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, contentType
	}
	if _, ok := payload["model"]; !ok {
		return body, contentType
	}
	payload["model"] = upstreamModel
	out, err := json.Marshal(payload)
	if err != nil {
		return body, contentType
	}
	return out, contentType
}

func rewriteOpenAIMultipartModelName(contentType string, body []byte, requestedModel, upstreamModel string) ([]byte, string, bool) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return body, contentType, false
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return body, contentType, false
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	form, err := reader.ReadForm(32 << 20)
	if err != nil {
		return body, contentType, false
	}
	defer form.RemoveAll()
	if values := form.Value["model"]; len(values) == 0 || strings.TrimSpace(values[0]) != requestedModel {
		return body, contentType, false
	}
	var out bytes.Buffer
	writer := multipart.NewWriter(&out)
	for key, values := range form.Value {
		for _, value := range values {
			if key == "model" && strings.TrimSpace(value) == requestedModel {
				value = upstreamModel
			}
			if err := writer.WriteField(key, value); err != nil {
				return body, contentType, false
			}
		}
	}
	for key, files := range form.File {
		for _, fileHeader := range files {
			src, err := fileHeader.Open()
			if err != nil {
				return body, contentType, false
			}
			part, err := writer.CreateFormFile(key, fileHeader.Filename)
			if err != nil {
				src.Close()
				return body, contentType, false
			}
			if _, err := io.Copy(part, src); err != nil {
				src.Close()
				return body, contentType, false
			}
			src.Close()
		}
	}
	if err := writer.Close(); err != nil {
		return body, contentType, false
	}
	return out.Bytes(), writer.FormDataContentType(), true
}

func marketplaceChannelAPIKey(ch shared.MarketplaceChannel) string {
	key, _ := marketplaceChannelAPIKeySelection(ch)
	return key
}

func marketplaceChannelAPIKeySelection(ch shared.MarketplaceChannel) (string, int) {
	keys := marketplaceAvailableChannelAPIKeys(ch)
	if len(keys) == 0 {
		if len(ch.APIKeys) > 0 {
			return "", -1
		}
		return strings.TrimSpace(ch.APIKey), -1
	}
	if strings.EqualFold(ch.APIKeyMode, "polling") {
		idx := int((ch.SuccessCount + ch.FailureCount) % int64(len(keys)))
		return keys[idx], idx
	}
	idx := time.Now().Nanosecond() % len(keys)
	return keys[idx], idx
}

func marketplaceAvailableChannelAPIKeys(ch shared.MarketplaceChannel) []string {
	keys := make([]string, 0, len(ch.APIKeys))
	states := marketplaceChannelAPIKeyStates(ch)
	for idx, key := range ch.APIKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if idx < len(states) && !states[idx].Enabled {
			continue
		}
		keys = append(keys, trimmed)
	}
	return keys
}

func applyMarketplaceChannelParamOverride(body []byte, values map[string]any) []byte {
	if len(values) == 0 {
		return body
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	for key, value := range values {
		k := strings.TrimSpace(key)
		if k == "" || strings.EqualFold(k, "stream") || value == nil {
			continue
		}
		payload[k] = value
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return out
}

func applyMarketplaceChannelHeaderOverride(header http.Header, values map[string]string) {
	for key, value := range values {
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(value)
		if k == "" || v == "" || strings.EqualFold(k, "authorization") || strings.EqualFold(k, "x-api-key") {
			continue
		}
		header.Set(k, v)
	}
}

func marketplaceMappedStatusCode(values map[string]int, status int) int {
	if len(values) == 0 {
		return status
	}
	if mapped, ok := values[fmt.Sprintf("%d", status)]; ok && mapped >= 100 && mapped <= 599 {
		return mapped
	}
	return status
}

func (s *Server) handleMarketplaceOpenAIProxy(w http.ResponseWriter, r *http.Request) {
	setOpenAICORSHeaders(w.Header())
	requestID := "mktrq-" + randomStr(12)
	started := time.Now()
	w.Header().Set("X-Request-Id", requestID)
	var logUserID, logKeyID, logModel, logChannelID, logProviderID string
	var logChannelName, logProviderName, logUserGroupID, logUserGroupName, logClientIP string
	var logStream bool
	var logRetryCount int
	var logUpstreamStatusCode int
	logAPIKeyIndex := -1
	logRouteReason := ""
	logPrechargeStatus := "not_required"
	logSettlementStatus := "not_required"
	logRequest := func(statusCode int, errMessage string) {
		_ = s.store.CreateMarketplaceRequestLog(r.Context(), shared.MarketplaceRequestLog{
			RequestID: requestID, UpstreamRequestID: r.Header.Get("X-Cqyd-Upstream-Request-Id"), UserID: logUserID, KeyID: logKeyID, Model: logModel,
			ChannelID: logChannelID, ProviderID: logProviderID, ChannelName: logChannelName, ProviderName: logProviderName, UserGroupID: logUserGroupID, UserGroupName: logUserGroupName, ClientIP: logClientIP, Stream: logStream, RetryCount: logRetryCount, Phase: "final", AttemptIndex: logRetryCount, RouteReason: logRouteReason, UpstreamStatusCode: logUpstreamStatusCode, APIKeyIndex: logAPIKeyIndex, PrechargeStatus: logPrechargeStatus, SettlementStatus: logSettlementStatus, StatusCode: statusCode,
			ElapsedMs: time.Since(started).Milliseconds(), ErrorType: classifyMarketplaceRequestError(statusCode, errMessage), ErrorMessage: redactMarketplaceSecretPatterns(strings.TrimSpace(errMessage)),
		})
	}
	logAttempt := func(attemptIndex, upstreamStatus, statusCode int, elapsed time.Duration, errMessage string) {
		_ = s.store.CreateMarketplaceRequestLog(r.Context(), shared.MarketplaceRequestLog{
			RequestID: requestID, UpstreamRequestID: r.Header.Get("X-Cqyd-Upstream-Request-Id"), UserID: logUserID, KeyID: logKeyID, Model: logModel,
			ChannelID: logChannelID, ProviderID: logProviderID, ChannelName: logChannelName, ProviderName: logProviderName, UserGroupID: logUserGroupID, UserGroupName: logUserGroupName, ClientIP: logClientIP, Stream: logStream, RetryCount: logRetryCount, Phase: "attempt", AttemptIndex: attemptIndex, RouteReason: logRouteReason, UpstreamStatusCode: upstreamStatus, APIKeyIndex: logAPIKeyIndex, PrechargeStatus: logPrechargeStatus, SettlementStatus: logSettlementStatus, StatusCode: statusCode,
			ElapsedMs: elapsed.Milliseconds(), ErrorType: classifyMarketplaceRequestError(statusCode, errMessage), ErrorMessage: redactMarketplaceSecretPatterns(strings.TrimSpace(errMessage)),
		})
	}
	tokenValue := bearerTokenFromRequest(r)
	if tokenValue == "" {
		logRequest(http.StatusUnauthorized, "missing bearer token")
		writeOpenAIError(w, http.StatusUnauthorized, "missing bearer token", "invalid_request_error")
		return
	}

	key, err := s.store.GetMarketplaceKeyWithQuota(r.Context(), tokenValue)
	if err == nil {
		logKeyID = key.ID
		logUserID = key.UserID
	}
	if err != nil || !key.Enabled {
		logRequest(http.StatusUnauthorized, "invalid key")
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key", "invalid_request_error")
		return
	}
	user, err := s.store.GetMarketplaceUser(r.Context(), key.UserID)
	if err != nil {
		logRequest(http.StatusUnauthorized, "invalid key user")
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key user", "invalid_request_error")
		return
	}
	if err := marketplaceUserCanStartRequest(user); err != nil {
		logRequest(http.StatusForbidden, err.Error())
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	var userGroup shared.MarketplaceUserGroup
	if strings.TrimSpace(user.GroupID) != "" {
		if group, groupErr := s.store.GetMarketplaceUserGroup(r.Context(), user.GroupID); groupErr == nil {
			userGroup = group
			logUserGroupID = group.ID
			logUserGroupName = group.Name
		}
	}
	clientIP, _ := requestClientHost(r)
	logClientIP = clientIP
	riskSettings, _ := s.store.GetMarketplaceRiskSettings(r.Context())
	if err := marketplaceRiskAllowsIP(riskSettings, clientIP); err != nil {
		logRequest(http.StatusForbidden, err.Error())
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	if riskSettings.Enabled {
		failureWindow := time.Duration(riskSettings.FailureWindowMinutes) * time.Minute
		userWindow := time.Duration(riskSettings.UserRequestWindowMinutes) * time.Minute
		if failureWindow <= 0 {
			failureWindow = 10 * time.Minute
		}
		if userWindow <= 0 {
			userWindow = 5 * time.Minute
		}
		recentFailures, _ := s.store.CountMarketplaceRequestLogsSince(r.Context(), "", key.ID, 400, time.Now().UTC().Add(-failureWindow))
		recentUserRequests, _ := s.store.CountMarketplaceRequestLogsSince(r.Context(), key.UserID, "", 0, time.Now().UTC().Add(-userWindow))
		if err := marketplaceRiskAllowsCounters(riskSettings, recentFailures, recentUserRequests); err != nil {
			logRequest(http.StatusTooManyRequests, err.Error())
			writeOpenAIError(w, http.StatusTooManyRequests, err.Error(), "invalid_request_error")
			return
		}
	}
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
		logRequest(http.StatusForbidden, err.Error())
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}

	// Rate limit check
	rateLimitPerMin := key.RateLimitPerMin
	if userGroup.RateLimitPerMin > 0 && (rateLimitPerMin == 0 || userGroup.RateLimitPerMin < rateLimitPerMin) {
		rateLimitPerMin = userGroup.RateLimitPerMin
	}
	if rateLimitPerMin > 0 {
		allowed, err := s.store.ReserveMarketplaceRateLimit(r.Context(), serverdb.MarketplaceRateWindowScope("key", key.ID), rateLimitPerMin, time.Now().UTC())
		if err != nil {
			logRequest(http.StatusBadGateway, err.Error())
			writeOpenAIError(w, http.StatusBadGateway, "rate limit check failed", "api_error")
			return
		}
		if !allowed {
			logRequest(http.StatusTooManyRequests, "rate limit exceeded")
			writeOpenAIError(w, http.StatusTooManyRequests, "rate limit exceeded", "invalid_request_error")
			return
		}
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, marketplaceMaxRequestBodyBytes))
	if err != nil {
		logRequest(http.StatusBadRequest, err.Error())
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	logStream = openAIRequestWantsStream(body)
	if err := marketplaceRiskAllowsRequestBody(riskSettings, body); err != nil {
		logRequest(http.StatusForbidden, err.Error())
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}

	contentType := r.Header.Get("Content-Type")
	modelName := openAIModelFromRequestBody(contentType, body)
	logModel = modelName
	if modelName == "" {
		logRequest(http.StatusBadRequest, "model is required")
		writeOpenAIError(w, http.StatusBadRequest, "model is required", "invalid_request_error")
		return
	}

	requestTokenEstimate := estimateOpenAIRequestTokensForContent(r.URL.Path, contentType, body)
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, requestTokenEstimate, time.Now().UTC()); err != nil {
		status := http.StatusForbidden
		if strings.Contains(err.Error(), "quota") {
			status = http.StatusTooManyRequests
		}
		logRequest(status, err.Error())
		writeOpenAIError(w, status, err.Error(), "invalid_request_error")
		return
	}
	effectiveTPM := key.TPM
	if userGroup.TPM > 0 && (effectiveTPM == 0 || userGroup.TPM < effectiveTPM) {
		effectiveTPM = userGroup.TPM
	}
	if effectiveTPM > 0 {
		keyForTPM := key
		keyForTPM.TPM = effectiveTPM
		recentTokens, _ := s.store.MarketplaceKeyTokensUsedSince(r.Context(), key.ID, time.Now().UTC().Add(-time.Minute))
		if err := marketplaceKeyCanStartRequest(keyForTPM, clientIP, recentTokens, requestTokenEstimate, time.Now().UTC()); err != nil {
			logRequest(http.StatusTooManyRequests, err.Error())
			writeOpenAIError(w, http.StatusTooManyRequests, err.Error(), "invalid_request_error")
			return
		}
	}

	models, channels, systemSettings, err := s.marketplaceRuntimeSnapshot(r.Context())
	if err != nil {
		logRequest(http.StatusBadGateway, err.Error())
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	channelCooldown := marketplaceChannelCooldown(systemSettings)
	channels = availableMarketplaceChannelsWithCooldown(channels, time.Now().UTC(), channelCooldown)
	resolved, ok := resolveMarketplaceModelMapping(modelName, models, channels, "")
	if !ok {
		logRequest(http.StatusNotFound, "model not found: "+modelName)
		writeOpenAIError(w, http.StatusNotFound, "model not found: "+modelName, "invalid_request_error")
		return
	}
	if !marketplaceModelAllowedByKey(key.ModelAllowlist, resolved) {
		logRequest(http.StatusForbidden, "model not allowed: "+modelName)
		writeOpenAIError(w, http.StatusForbidden, "model not allowed: "+modelName, "invalid_request_error")
		return
	}
	if err := marketplaceUserGroupAllows(userGroup, resolved, ""); err != nil && strings.Contains(err.Error(), "model") {
		logRequest(http.StatusForbidden, err.Error())
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	if abilityChannels, abilityErr := s.store.ListMarketplaceAbilityChannels(r.Context(), resolved.InternalModel, userGroup.ID); abilityErr == nil && len(abilityChannels) > 0 {
		channels = availableMarketplaceChannelsWithCooldown(abilityChannels, time.Now().UTC(), channelCooldown)
		if abilityResolved, abilityOK := resolveMarketplaceModelMapping(modelName, models, channels, ""); abilityOK {
			resolved = abilityResolved
		}
	}
	mktModel, err := s.store.GetMarketplaceModelByName(r.Context(), resolved.InternalModel)
	if err != nil {
		logRequest(http.StatusNotFound, "model not found: "+resolved.InternalModel)
		writeOpenAIError(w, http.StatusNotFound, "model not found: "+resolved.InternalModel, "invalid_request_error")
		return
	}
	reservedQuotaTokens := int(requestTokenEstimate)
	quotaReserved := false
	if quotaOK, quotaErr := s.store.ReserveMarketplaceQuota(r.Context(), key.UserID, resolved.InternalModel, reservedQuotaTokens); quotaErr != nil {
		logRequest(http.StatusBadGateway, "quota check failed: "+quotaErr.Error())
		writeOpenAIError(w, http.StatusBadGateway, "quota check failed", "api_error")
		return
	} else if !quotaOK {
		logRequest(http.StatusTooManyRequests, "model quota exceeded")
		writeOpenAIError(w, http.StatusTooManyRequests, "model quota exceeded", "insufficient_quota")
		return
	} else {
		quotaReserved = reservedQuotaTokens > 0
	}
	releaseQuotaReservation := func() {
		if !quotaReserved {
			return
		}
		_ = s.store.ReleaseMarketplaceQuotaReservation(r.Context(), key.UserID, resolved.InternalModel, reservedQuotaTokens)
		quotaReserved = false
	}
	if marketplaceModelRequiresPositiveBalance(mktModel) && user.Balance <= 0 {
		releaseQuotaReservation()
		logRequest(http.StatusPaymentRequired, "insufficient balance")
		writeOpenAIError(w, http.StatusPaymentRequired, "insufficient balance", "insufficient_quota")
		return
	}
	precharged := 0.0
	refundPrecharge := func(reason string) {
		if precharged <= 0 || logSettlementStatus == "refunded" {
			return
		}
		_, _ = s.store.AdjustMarketplaceUserBalance(r.Context(), key.UserID, precharged, "refund", "marketplace failed refund: "+resolved.InternalModel+" ("+reason+")", "system")
		logSettlementStatus = "refunded"
	}
	if marketplaceModelRequiresPositiveBalance(mktModel) {
		logPrechargeStatus = "estimated"
		logSettlementStatus = "pending"
		precharged = estimateMarketplacePrecharge(mktModel, body)
		if precharged > 0 {
			if err := marketplaceKeyCanSpendMoney(key, precharged); err != nil {
				releaseQuotaReservation()
				logPrechargeStatus = "failed"
				logSettlementStatus = "not_settled"
				logRequest(http.StatusPaymentRequired, err.Error())
				writeOpenAIError(w, http.StatusPaymentRequired, err.Error(), "insufficient_quota")
				return
			}
			if _, err := s.store.DeductMarketplaceUserBalance(r.Context(), key.UserID, precharged, "marketplace precharge: "+resolved.InternalModel, key.ID); err != nil {
				releaseQuotaReservation()
				logPrechargeStatus = "failed"
				logSettlementStatus = "not_settled"
				logRequest(http.StatusPaymentRequired, "insufficient balance")
				writeOpenAIError(w, http.StatusPaymentRequired, "insufficient balance", "insufficient_quota")
				return
			}
			logPrechargeStatus = "charged"
		} else {
			logPrechargeStatus = "skipped"
		}
	}

	// Route through channels with retry/fallback
	var upstreamURL, apiKey, channelID, providerID string
	var upstreamErr error

	provider, pErr := s.store.GetMarketplaceProvider(r.Context(), mktModel.ProviderID)
	tries := marketplaceRelayCandidates(resolved, modelName, channels, mktModel, provider, pErr == nil, userGroup)

	if len(tries) == 0 {
		releaseQuotaReservation()
		refundPrecharge("no available upstream")
		logRequest(http.StatusNotFound, "model not available: "+modelName)
		writeOpenAIError(w, http.StatusNotFound, "model not available: "+modelName, "invalid_request_error")
		return
	}

	policy := marketplaceRetryPolicyFromSystemSettings(systemSettings)
	channelFailureThreshold := marketplaceChannelFailureThreshold(systemSettings)
	client := marketplaceSecureHTTPClient(policy.RequestTimeout)
	attemptSeq := 0

	// Try each upstream until one succeeds
	for _, try := range tries {
		channelID = try.ChannelID
		providerID = try.ProviderID
		logChannelID = channelID
		logProviderID = providerID
		logChannelName = strings.TrimSpace(try.Channel.Name)
		logProviderName = firstNonEmpty(strings.TrimSpace(provider.Name), strings.TrimSpace(try.ProviderType))
		logRouteReason = firstNonEmpty(try.RouteReason, "channel")
		logAPIKeyIndex = try.APIKeyIndex
		logUpstreamStatusCode = 0
		if channelID != "" && logChannelName == "" {
			logChannelName = channelID
		}
		upstreamURL = try.BaseURL
		apiKey = try.APIKey

		// Apply model mapping: rewrite public request model to the selected upstream model.
		upstreamModel := marketplaceCandidateUpstreamModel(try, resolved, modelName)
		targetPath := marketplaceProxyTargetPath(r.URL.Path)
		capability := marketplaceCapabilityFromPath(r.URL.Path)
		if targetPath == "" {
			releaseQuotaReservation()
			refundPrecharge("unsupported capability")
			logRequest(http.StatusNotImplemented, "unsupported marketplace capability: "+capability)
			writeMarketplaceUnsupportedCapability(w, r.URL.Path)
			return
		}
		reqBody, upstreamContentType := rewriteOpenAIRequestModelNameForContent(contentType, body, modelName, upstreamModel)
		reqBody = applyMarketplaceChannelParamOverride(reqBody, try.ParamOverride)
		adapter := marketplaceAdapterForProvider(try.ProviderType)
		if !adapter.Supports(capability) {
			upstreamErr = fmt.Errorf("provider %s does not support %s", try.ProviderType, capability)
			continue
		}
		convertedPath, convertedBody, convErr := adapter.ConvertRequest(targetPath, reqBody, upstreamModel)
		if convErr != nil {
			upstreamErr = convErr
			continue
		}
		targetPath = convertedPath
		reqBody = convertedBody

		var resp *http.Response
		var doErr error
		var respCancel context.CancelFunc
		lastAttemptIndex := 0
		lastAttemptElapsed := time.Duration(0)
		callStarted := time.Now()
		for attempt := 0; attempt <= policy.MaxRetries; attempt++ {
			attemptSeq++
			currentAttempt := attemptSeq
			attemptStarted := time.Now()
			if attempt > 0 {
				logRetryCount++
			}
			ctx, cancel := context.WithTimeout(r.Context(), policy.RequestTimeout)
			requestURL := adapter.RequestURL(upstreamURL, targetPath, apiKey)
			if requestURL == "" {
				cancel()
				upstreamErr = fmt.Errorf("upstream base_url rejected")
				logAttempt(currentAttempt, 0, http.StatusBadGateway, time.Since(attemptStarted), upstreamErr.Error())
				break
			}
			upstreamReq, reqErr := buildMarketplaceUpstreamRequest(ctx, http.MethodPost, requestURL, upstreamContentType, r.Header, reqBody)
			if reqErr != nil {
				cancel()
				upstreamErr = reqErr
				logAttempt(currentAttempt, 0, http.StatusBadGateway, time.Since(attemptStarted), reqErr.Error())
				break
			}
			applyMarketplaceChannelHeaderOverride(upstreamReq.Header, try.HeaderOverride)
			adapter.ApplyAuth(upstreamReq.Header, apiKey)
			resp, doErr = client.Do(upstreamReq)
			if doErr != nil {
				cancel()
				upstreamErr = doErr
				logAttempt(currentAttempt, 0, http.StatusBadGateway, time.Since(attemptStarted), doErr.Error())
				if attempt < policy.MaxRetries {
					continue
				}
				break
			}
			if marketplaceShouldRetryStatus(resp.StatusCode, policy) && attempt < policy.MaxRetries {
				mappedRetryStatus := marketplaceMappedStatusCode(try.StatusMap, resp.StatusCode)
				if upstreamRequestID := firstNonEmpty(resp.Header.Get("X-Request-Id"), resp.Header.Get("X-Request-ID"), resp.Header.Get("X-OpenAI-Request-ID"), resp.Header.Get("Cf-Ray")); upstreamRequestID != "" {
					r.Header.Set("X-Cqyd-Upstream-Request-Id", upstreamRequestID)
				}
				io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				cancel()
				upstreamErr = fmt.Errorf("upstream returned %d", mappedRetryStatus)
				logAttempt(currentAttempt, resp.StatusCode, mappedRetryStatus, time.Since(attemptStarted), upstreamErr.Error())
				continue
			}
			logUpstreamStatusCode = resp.StatusCode
			lastAttemptIndex = currentAttempt
			lastAttemptElapsed = time.Since(attemptStarted)
			respCancel = cancel
			break
		}
		if respCancel != nil {
			defer respCancel()
		}
		if doErr != nil {
			if try.ChannelID != "" {
				latencyMs := time.Since(callStarted).Milliseconds()
				_ = s.store.RecordMarketplaceChannelKeyCall(r.Context(), try.ChannelID, apiKey, latencyMs, false, doErr.Error())
				failed := nextMarketplaceChannelFailureState(try.Channel, doErr.Error(), time.Now().UTC(), channelFailureThreshold, channelCooldown)
				failed.LastLatencyMs = latencyMs
				_ = s.store.UpdateMarketplaceChannelRuntimeState(r.Context(), failed)
			}
			continue
		}
		if resp == nil {
			continue
		}

		mappedStatus := marketplaceMappedStatusCode(try.StatusMap, resp.StatusCode)
		if upstreamRequestID := firstNonEmpty(resp.Header.Get("X-Request-Id"), resp.Header.Get("X-Request-ID"), resp.Header.Get("X-OpenAI-Request-ID"), resp.Header.Get("Cf-Ray")); upstreamRequestID != "" {
			r.Header.Set("X-Cqyd-Upstream-Request-Id", upstreamRequestID)
		}
		if !marketplaceIsUpstreamSuccess(mappedStatus) {
			if marketplaceShouldTryNextChannelStatus(mappedStatus) {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				if respCancel != nil {
					respCancel()
					respCancel = nil
				}
				msg := fmt.Sprintf("upstream returned %d", mappedStatus)
				if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
					msg += ": " + trimmed
				}
				upstreamErr = fmt.Errorf("%s", msg)
				logAttempt(lastAttemptIndex, resp.StatusCode, mappedStatus, lastAttemptElapsed, upstreamErr.Error())
				if try.ChannelID != "" {
					latencyMs := time.Since(callStarted).Milliseconds()
					_ = s.store.RecordMarketplaceChannelKeyCall(r.Context(), try.ChannelID, apiKey, latencyMs, false, upstreamErr.Error())
					failed := nextMarketplaceChannelFailureState(try.Channel, upstreamErr.Error(), time.Now().UTC(), channelFailureThreshold, channelCooldown)
					failed.LastLatencyMs = latencyMs
					_ = s.store.UpdateMarketplaceChannelRuntimeState(r.Context(), failed)
				}
				continue
			}
			defer resp.Body.Close()
			defer func() {
				if respCancel != nil {
					respCancel()
				}
			}()
			if try.ChannelID != "" {
				latencyMs := time.Since(callStarted).Milliseconds()
				_ = s.store.RecordMarketplaceChannelKeyCall(r.Context(), try.ChannelID, apiKey, latencyMs, false, fmt.Sprintf("upstream returned %d", mappedStatus))
			}
			if precharged > 0 {
				refundPrecharge("upstream returned non-success")
			}
			releaseQuotaReservation()
			logAttempt(lastAttemptIndex, resp.StatusCode, mappedStatus, lastAttemptElapsed, fmt.Sprintf("upstream returned %d", mappedStatus))
			logRequest(mappedStatus, fmt.Sprintf("upstream returned %d", mappedStatus))
			writeGatewayProxyResponseWithStatus(w, resp, mappedStatus)
			return
		}

		defer resp.Body.Close()
		defer func() {
			if respCancel != nil {
				respCancel()
			}
		}()
		if try.ChannelID != "" {
			latencyMs := time.Since(callStarted).Milliseconds()
			_ = s.store.RecordMarketplaceChannelKeyCall(r.Context(), try.ChannelID, apiKey, latencyMs, true, "")
			healthy := nextMarketplaceChannelSuccessState(try.Channel, time.Now().UTC())
			healthy.LastLatencyMs = latencyMs
			_ = s.store.UpdateMarketplaceChannelRuntimeState(r.Context(), healthy)
		}
		logAttempt(lastAttemptIndex, resp.StatusCode, mappedStatus, lastAttemptElapsed, "")
		var captured []byte
		if adapter.Name() == "claude" && targetPath == "/v1/messages" && openAIRequestWantsStream(body) {
			captured = writeClaudeStreamAsOpenAI(w, resp.Body, modelName)
		} else if adapter.Name() == "gemini" && strings.Contains(targetPath, ":streamGenerateContent") && openAIRequestWantsStream(body) {
			captured = writeGeminiStreamAsOpenAI(w, resp.Body, modelName)
		} else {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxGatewayUsageCapture))
			converted, convertedOK, convErr := adapter.ConvertResponseBody(targetPath, raw, modelName)
			if convErr == nil && convertedOK {
				setOpenAICORSHeaders(w.Header())
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(mappedStatus)
				_, _ = w.Write(converted)
				captured = converted
			} else {
				captured = raw
				setOpenAICORSHeaders(w.Header())
				copyGatewayHeaders(w.Header(), resp.Header)
				w.WriteHeader(mappedStatus)
				_, _ = w.Write(raw)
			}
		}

		usage := openAIUsageFromResponse(captured)
		promptTk, compTk := int(usage.PromptTokens), int(usage.CompletionTokens)
		totalTk := promptTk + compTk

		charge := applyMarketplaceUserGroupPriceRatio(calculateMarketplaceUsageCharge(mktModel, promptTk, compTk, reqBody, captured), userGroup)

		s.store.CreateMarketplaceUsage(r.Context(), shared.MarketplaceUsage{
			UserID: key.UserID, KeyID: key.ID, Model: resolved.InternalModel,
			ProviderID: providerID, ChannelID: channelID,
			PromptTokens: promptTk, CompletionTokens: compTk, TotalTokens: totalTk,
			BillingUnit: charge.BillingUnit, BillableUnits: charge.BillableUnits, UnitCost: charge.UnitCost, UnitRevenue: charge.UnitRevenue, CachedTokens: charge.CachedTokens, CacheWriteTokens: charge.CacheWriteTokens,
			InputCost: charge.InputCost, OutputCost: charge.OutputCost, TotalCost: charge.TotalCost,
			InputRevenue: charge.InputRevenue, OutputRevenue: charge.OutputRevenue, TotalRevenue: charge.TotalRevenue, Profit: charge.Profit, IsCached: charge.IsCached,
		})
		if charge.TotalRevenue > 0 || precharged > 0 {
			_, delta := marketplacePrechargeSettlement(precharged, charge.TotalRevenue)
			if delta > 0 {
				_, _ = s.store.AdjustMarketplaceUserBalance(r.Context(), key.UserID, delta, "settle_refund", "marketplace settle refund: "+resolved.InternalModel, "system")
				logSettlementStatus = "refunded"
			} else if delta < 0 {
				_, _ = s.store.DeductMarketplaceUserBalance(r.Context(), key.UserID, -delta, "marketplace settle: "+resolved.InternalModel, key.ID)
				logSettlementStatus = "deducted"
			} else {
				logSettlementStatus = "settled"
			}
		}
		if charge.TotalRevenue > 0 {
			_ = s.store.IncrementMarketplaceKeyMoneyUsed(r.Context(), key.ID, charge.TotalRevenue)
		}
		s.store.MarkMarketplaceKeyUsed(r.Context(), key.ID, totalTk, clientIP)
		quotaLogMessage := ""
		if quotaOK, quotaErr := s.store.SettleMarketplaceQuotaReservation(r.Context(), key.UserID, resolved.InternalModel, reservedQuotaTokens, totalTk); quotaErr != nil {
			quotaLogMessage = "quota settlement failed: " + quotaErr.Error()
			logSettlementStatus = "quota_failed"
		} else if !quotaOK {
			quotaLogMessage = "quota exceeded during settlement"
			logSettlementStatus = "quota_exceeded"
		} else {
			quotaReserved = false
		}
		now := time.Now().UTC()
		bill, _ := s.store.GetMarketplaceBill(r.Context(), key.UserID, now.Year(), int(now.Month()))
		bill.UserID = key.UserID
		bill.Year = now.Year()
		bill.Month = int(now.Month())
		bill.TotalRequests++
		bill.TotalTokens += int64(totalTk)
		bill.TotalCost += charge.TotalRevenue
		s.store.UpsertMarketplaceBill(r.Context(), bill)
		logRequest(mappedStatus, quotaLogMessage)
		return
	}

	if upstreamErr == nil {
		upstreamErr = fmt.Errorf("no upstream response")
	}
	if precharged > 0 {
		refundPrecharge("all upstreams failed")
	} else if marketplaceModelRequiresPositiveBalance(mktModel) {
		logSettlementStatus = "not_settled"
	}
	releaseQuotaReservation()
	logRequest(http.StatusBadGateway, "all upstreams failed: "+upstreamErr.Error())
	writeOpenAIError(w, http.StatusBadGateway, "all upstreams failed: "+upstreamErr.Error(), "api_error")
}

func openAIContentText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := m["text"].(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "")
	default:
		return ""
	}
}

func openAIChatRequestToClaudeMessages(body []byte, upstreamModel string) ([]byte, error) {
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		MaxTokens   int      `json:"max_tokens"`
		Temperature *float64 `json:"temperature,omitempty"`
		Stream      bool     `json:"stream,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 1024
	}
	type claudeMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	out := struct {
		Model       string          `json:"model"`
		System      string          `json:"system,omitempty"`
		Messages    []claudeMessage `json:"messages"`
		MaxTokens   int             `json:"max_tokens"`
		Temperature *float64        `json:"temperature,omitempty"`
		Stream      bool            `json:"stream,omitempty"`
	}{Model: upstreamModel, MaxTokens: req.MaxTokens, Temperature: req.Temperature, Stream: req.Stream}
	for _, msg := range req.Messages {
		content := openAIContentText(msg.Content)
		switch msg.Role {
		case "system":
			if out.System == "" {
				out.System = content
			} else if content != "" {
				out.System += "\n" + content
			}
		case "assistant", "user":
			out.Messages = append(out.Messages, claudeMessage{Role: msg.Role, Content: content})
		}
	}
	return json.Marshal(out)
}

func claudeMessagesResponseToOpenAIChat(body []byte, publicModel string) ([]byte, error) {
	var resp struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	parts := make([]string, 0, len(resp.Content))
	for _, item := range resp.Content {
		if item.Type == "text" && item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	finishReason := "stop"
	if resp.StopReason == "max_tokens" {
		finishReason = "length"
	}
	out := map[string]any{
		"id":      firstNonEmpty(resp.ID, "chatcmpl-claude"),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   publicModel,
		"choices": []map[string]any{{
			"index":         0,
			"finish_reason": finishReason,
			"message": map[string]any{
				"role":    "assistant",
				"content": strings.Join(parts, ""),
			},
		}},
		"usage": map[string]any{
			"prompt_tokens":     resp.Usage.InputTokens,
			"completion_tokens": resp.Usage.OutputTokens,
			"total_tokens":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	return json.Marshal(out)
}

func claudeStreamUsageFromEvent(event string, data []byte) (int, int) {
	event = strings.TrimSpace(event)
	switch event {
	case "message_start":
		var payload struct {
			Message struct {
				Usage struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return 0, 0
		}
		return payload.Message.Usage.InputTokens, payload.Message.Usage.OutputTokens
	case "message_delta":
		var payload struct {
			Usage struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return 0, 0
		}
		return 0, payload.Usage.OutputTokens
	default:
		return 0, 0
	}
}

func openAIChunkWithUsage(chunk []byte, promptTokens, completionTokens int) []byte {
	if promptTokens <= 0 && completionTokens <= 0 {
		return chunk
	}
	var payload map[string]any
	if err := json.Unmarshal(chunk, &payload); err != nil {
		return chunk
	}
	payload["usage"] = map[string]any{
		"prompt_tokens":     promptTokens,
		"completion_tokens": completionTokens,
		"total_tokens":      promptTokens + completionTokens,
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return chunk
	}
	return out
}

func appendCapturedSSE(captured []byte, chunk []byte) []byte {
	captured = append(captured, []byte("data: ")...)
	captured = append(captured, chunk...)
	captured = append(captured, []byte("\n\n")...)
	return captured
}

func claudeStreamEventToOpenAIChunk(event string, data []byte, publicModel string) ([]byte, bool) {
	event = strings.TrimSpace(event)
	switch event {
	case "content_block_delta":
		var payload struct {
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal(data, &payload); err != nil || payload.Delta.Text == "" {
			return nil, false
		}
		out := map[string]any{
			"id":      "chatcmpl-claude-stream",
			"object":  "chat.completion.chunk",
			"created": time.Now().Unix(),
			"model":   publicModel,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": payload.Delta.Text}, "finish_reason": nil}},
		}
		buf, _ := json.Marshal(out)
		return buf, true
	case "message_stop":
		out := map[string]any{
			"id":      "chatcmpl-claude-stream",
			"object":  "chat.completion.chunk",
			"created": time.Now().Unix(),
			"model":   publicModel,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		}
		buf, _ := json.Marshal(out)
		return buf, true
	default:
		return nil, false
	}
}

func openAIRequestWantsStream(body []byte) bool {
	var payload struct {
		Stream bool `json:"stream"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return payload.Stream
}

func estimateOpenAIRequestTokens(path string, body []byte) int64 {
	return estimateOpenAIRequestTokensForContent(path, "application/json", body)
}

func estimateOpenAIRequestTokensForContent(path, contentType string, body []byte) int64 {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data") {
		tokens := int64(len(body) / 1024)
		if tokens < 1 && len(body) > 0 {
			tokens = 1
		}
		return tokens
	}
	var payload struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
		Input     any `json:"input"`
		Prompt    any `json:"prompt"`
		MaxTokens int `json:"max_tokens"`
	}
	_ = json.Unmarshal(body, &payload)
	textLen := 0
	for _, msg := range payload.Messages {
		textLen += len([]rune(openAIContentText(msg.Content)))
	}
	textLen += len([]rune(openAIContentText(payload.Input)))
	textLen += len([]rune(openAIContentText(payload.Prompt)))
	if textLen == 0 {
		textLen = len([]rune(string(body)))
	}
	tokens := int64(textLen / 4)
	if tokens < 1 && len(body) > 0 {
		tokens = 1
	}
	if strings.Contains(path, "/chat/completions") || strings.Contains(path, "/completions") || strings.Contains(path, "/responses") {
		if payload.MaxTokens > 0 {
			tokens += int64(payload.MaxTokens)
		}
	}
	return tokens
}

func writeClaudeStreamAsOpenAI(w http.ResponseWriter, body io.Reader, publicModel string) []byte {
	setOpenAICORSHeaders(w.Header())
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	event := ""
	promptTokens := 0
	completionTokens := 0
	var captured []byte
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		if prompt, completion := claudeStreamUsageFromEvent(event, []byte(data)); prompt > 0 || completion > 0 {
			if prompt > 0 {
				promptTokens = prompt
			}
			if completion > 0 {
				completionTokens = completion
			}
		}
		chunk, ok := claudeStreamEventToOpenAIChunk(event, []byte(data), publicModel)
		if !ok {
			continue
		}
		if event == "message_stop" {
			chunk = openAIChunkWithUsage(chunk, promptTokens, completionTokens)
		}
		captured = appendCapturedSSE(captured, chunk)
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(chunk)
		_, _ = w.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if flusher != nil {
		flusher.Flush()
	}
	return captured
}

func geminiStreamLineToOpenAIChunk(line []byte, publicModel string) ([]byte, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || bytes.Equal(line, []byte("[DONE]")) {
		return nil, false
	}
	if bytes.HasPrefix(line, []byte("data:")) {
		line = bytes.TrimSpace(line[len("data:"):])
	}
	if len(line) == 0 || bytes.Equal(line, []byte("[DONE]")) {
		return nil, false
	}
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || len(resp.Candidates) == 0 {
		return nil, false
	}
	parts := make([]string, 0, len(resp.Candidates[0].Content.Parts))
	for _, p := range resp.Candidates[0].Content.Parts {
		parts = append(parts, p.Text)
	}
	content := strings.Join(parts, "")
	finishReason := any(nil)
	if resp.Candidates[0].FinishReason != "" && content == "" {
		finishReason = geminiFinishReason(resp.Candidates[0].FinishReason)
	}
	out := map[string]any{
		"id":      "chatcmpl-gemini-stream",
		"object":  "chat.completion.chunk",
		"created": time.Now().Unix(),
		"model":   publicModel,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": finishReason}},
	}
	if content != "" {
		out["choices"] = []map[string]any{{"index": 0, "delta": map[string]any{"content": content}, "finish_reason": nil}}
	}
	if resp.UsageMetadata.PromptTokenCount > 0 || resp.UsageMetadata.CandidatesTokenCount > 0 || resp.UsageMetadata.TotalTokenCount > 0 {
		out["usage"] = map[string]any{
			"prompt_tokens":     resp.UsageMetadata.PromptTokenCount,
			"completion_tokens": resp.UsageMetadata.CandidatesTokenCount,
			"total_tokens":      resp.UsageMetadata.TotalTokenCount,
		}
	}
	buf, _ := json.Marshal(out)
	return buf, true
}

func writeGeminiStreamAsOpenAI(w http.ResponseWriter, body io.Reader, publicModel string) []byte {
	setOpenAICORSHeaders(w.Header())
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var captured []byte
	for scanner.Scan() {
		chunk, ok := geminiStreamLineToOpenAIChunk([]byte(scanner.Text()), publicModel)
		if !ok {
			continue
		}
		captured = appendCapturedSSE(captured, chunk)
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(chunk)
		_, _ = w.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if flusher != nil {
		flusher.Flush()
	}
	return captured
}

func openAIChatRequestToGeminiGenerateContent(body []byte) ([]byte, error) {
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		Temperature *float64 `json:"temperature,omitempty"`
		MaxTokens   int      `json:"max_tokens"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	type part struct {
		Text string `json:"text"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	out := struct {
		SystemInstruction *struct {
			Parts []part `json:"parts"`
		} `json:"systemInstruction,omitempty"`
		Contents         []content      `json:"contents"`
		GenerationConfig map[string]any `json:"generationConfig,omitempty"`
	}{}
	for _, msg := range req.Messages {
		text := openAIContentText(msg.Content)
		if text == "" {
			continue
		}
		if msg.Role == "system" {
			if out.SystemInstruction == nil {
				out.SystemInstruction = &struct {
					Parts []part `json:"parts"`
				}{}
			}
			out.SystemInstruction.Parts = append(out.SystemInstruction.Parts, part{Text: text})
			continue
		}
		role := "user"
		if msg.Role == "assistant" {
			role = "model"
		}
		out.Contents = append(out.Contents, content{Role: role, Parts: []part{{Text: text}}})
	}
	cfg := map[string]any{}
	if req.Temperature != nil {
		cfg["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		cfg["maxOutputTokens"] = req.MaxTokens
	}
	if len(cfg) > 0 {
		out.GenerationConfig = cfg
	}
	return json.Marshal(out)
}

func geminiResponseToOpenAIChat(body []byte, publicModel string) ([]byte, error) {
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	content := ""
	finish := "stop"
	if len(resp.Candidates) > 0 {
		finish = geminiFinishReason(resp.Candidates[0].FinishReason)
		parts := make([]string, 0, len(resp.Candidates[0].Content.Parts))
		for _, p := range resp.Candidates[0].Content.Parts {
			parts = append(parts, p.Text)
		}
		content = strings.Join(parts, "")
	}
	out := map[string]any{"id": "chatcmpl-gemini", "object": "chat.completion", "created": time.Now().Unix(), "model": publicModel, "choices": []map[string]any{{"index": 0, "finish_reason": finish, "message": map[string]any{"role": "assistant", "content": content}}}, "usage": map[string]any{"prompt_tokens": resp.UsageMetadata.PromptTokenCount, "completion_tokens": resp.UsageMetadata.CandidatesTokenCount, "total_tokens": resp.UsageMetadata.TotalTokenCount}}
	return json.Marshal(out)
}

func geminiFinishReason(reason string) string {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "content_filter"
	default:
		return "stop"
	}
}

func openAIChatRequestToOllamaChat(body []byte, upstreamModel string) ([]byte, error) {
	var req struct {
		Messages    []map[string]any `json:"messages"`
		Temperature *float64         `json:"temperature,omitempty"`
		MaxTokens   int              `json:"max_tokens"`
		Stream      bool             `json:"stream,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	options := map[string]any{}
	if req.Temperature != nil {
		options["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		options["num_predict"] = req.MaxTokens
	}
	out := map[string]any{
		"model":    strings.TrimSpace(upstreamModel),
		"messages": req.Messages,
		"stream":   req.Stream,
	}
	if len(options) > 0 {
		out["options"] = options
	}
	return json.Marshal(out)
}

func ollamaChatResponseToOpenAIChat(body []byte, publicModel string) ([]byte, error) {
	var resp struct {
		Model   string `json:"model"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		Done            bool `json:"done"`
		PromptEvalCount int  `json:"prompt_eval_count"`
		EvalCount       int  `json:"eval_count"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	role := strings.TrimSpace(resp.Message.Role)
	if role == "" {
		role = "assistant"
	}
	finishReason := "stop"
	if !resp.Done {
		finishReason = "length"
	}
	out := map[string]any{
		"id":      "chatcmpl-ollama",
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   publicModel,
		"choices": []map[string]any{{
			"index":         0,
			"finish_reason": finishReason,
			"message": map[string]any{
				"role":    role,
				"content": resp.Message.Content,
			},
		}},
		"usage": map[string]any{
			"prompt_tokens":     resp.PromptEvalCount,
			"completion_tokens": resp.EvalCount,
			"total_tokens":      resp.PromptEvalCount + resp.EvalCount,
		},
	}
	return json.Marshal(out)
}
