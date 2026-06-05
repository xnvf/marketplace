package control

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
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

type marketplaceRoutingRuntimeOptions struct {
	SessionStickyEnabled               bool
	SessionStickyTTL                   time.Duration
	ChannelSelectionStrategy           string
	ResponseHeaderPassthroughEnabled   bool
	ResponseHeaderPassthroughAllowlist []string
	WebSocketAuthEnabled               bool
}

type marketplaceStickyRoute struct {
	ChannelID string
	ExpiresAt time.Time
}

var marketplaceStickyRoutes = struct {
	sync.Mutex
	m map[string]marketplaceStickyRoute
}{m: map[string]marketplaceStickyRoute{}}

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
	settings, err := s.store.GetMarketplaceSystemSettings(ctx)
	if err != nil {
		return nil, nil, shared.MarketplaceSystemSettings{}, err
	}
	channels, err := s.store.ListMarketplaceChannels(ctx)
	if err != nil {
		return nil, nil, shared.MarketplaceSystemSettings{}, err
	}

	s.mktCache.mu.Lock()
	s.mktCache.models = append([]shared.MarketplaceModel(nil), models...)
	s.mktCache.channels = append([]shared.MarketplaceChannel(nil), channels...)
	s.mktCache.settings = settings
	s.mktCache.expires = now.Add(marketplaceRuntimeCacheTTL)
	s.mktCache.mu.Unlock()
	return models, channels, settings, nil
}

func (s *Server) marketplaceRoutingOptions(ctx context.Context) marketplaceRoutingRuntimeOptions {
	opts := marketplaceRoutingRuntimeOptions{
		SessionStickyTTL:                   10 * time.Minute,
		ChannelSelectionStrategy:           marketplaceChannelSelectionPriorityWeighted,
		ResponseHeaderPassthroughAllowlist: []string{"x-request-id", "x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests"},
		WebSocketAuthEnabled:               true,
	}
	if s == nil || s.store == nil {
		return opts
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_routing_session_sticky_enabled"); strings.EqualFold(strings.TrimSpace(raw), "true") {
		opts.SessionStickyEnabled = true
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_routing_session_sticky_ttl_seconds"); strings.TrimSpace(raw) != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && secs >= 30 && secs <= 86400 {
			opts.SessionStickyTTL = time.Duration(secs) * time.Second
		}
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_routing_channel_selection_strategy"); strings.TrimSpace(raw) != "" {
		opts.ChannelSelectionStrategy = normalizeMarketplaceChannelSelectionStrategy(raw)
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_routing_response_header_passthrough_enabled"); strings.EqualFold(strings.TrimSpace(raw), "true") {
		opts.ResponseHeaderPassthroughEnabled = true
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_routing_response_header_passthrough_allowlist"); strings.TrimSpace(raw) != "" {
		if normalized, err := normalizeMarketplaceHeaderAllowlistOption(raw); err == nil {
			var allow []string
			if json.Unmarshal([]byte(normalized), &allow) == nil {
				opts.ResponseHeaderPassthroughAllowlist = allow
			}
		}
	}
	if raw, _ := s.store.GetRuntimeValue(ctx, "marketplace_websocket_auth_enabled"); strings.TrimSpace(raw) != "" {
		opts.WebSocketAuthEnabled = strings.EqualFold(strings.TrimSpace(raw), "true")
	}
	return opts
}

func marketplaceStickyRouteKey(r *http.Request, body []byte, keyID, modelName string) string {
	parts := []string{}
	for _, header := range []string{"X-Session-Id", "OpenAI-Conversation-Id", "Conversation-Id", "X-Request-Session"} {
		if value := strings.TrimSpace(r.Header.Get(header)); value != "" {
			parts = append(parts, strings.ToLower(header)+":"+value)
			break
		}
	}
	if len(parts) == 0 {
		var payload map[string]any
		if json.Unmarshal(body, &payload) == nil {
			if user := strings.TrimSpace(stringValue(payload["user"])); user != "" {
				parts = append(parts, "user:"+user)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.TrimSpace(keyID) + "|" + strings.TrimSpace(modelName) + "|" + strings.Join(parts, "|")
}

func preferStickyRelayCandidate(candidates []marketplaceRelayCandidate, stickyKey string, now time.Time) []marketplaceRelayCandidate {
	stickyKey = strings.TrimSpace(stickyKey)
	if stickyKey == "" || len(candidates) <= 1 {
		return candidates
	}
	marketplaceStickyRoutes.Lock()
	route, ok := marketplaceStickyRoutes.m[stickyKey]
	if ok && !route.ExpiresAt.IsZero() && route.ExpiresAt.Before(now) {
		delete(marketplaceStickyRoutes.m, stickyKey)
		ok = false
	}
	marketplaceStickyRoutes.Unlock()
	if !ok || strings.TrimSpace(route.ChannelID) == "" {
		return candidates
	}
	for idx, candidate := range candidates {
		if candidate.ChannelID == route.ChannelID {
			out := append([]marketplaceRelayCandidate{candidate}, candidates[:idx]...)
			out = append(out, candidates[idx+1:]...)
			return out
		}
	}
	return candidates
}

func rememberStickyRelayCandidate(stickyKey string, candidate marketplaceRelayCandidate, ttl time.Duration, now time.Time) {
	stickyKey = strings.TrimSpace(stickyKey)
	if stickyKey == "" || strings.TrimSpace(candidate.ChannelID) == "" {
		return
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	marketplaceStickyRoutes.Lock()
	marketplaceStickyRoutes.m[stickyKey] = marketplaceStickyRoute{ChannelID: candidate.ChannelID, ExpiresAt: now.Add(ttl)}
	marketplaceStickyRoutes.Unlock()
}

func orderMarketplaceRelayCandidatesByStrategy(candidates []marketplaceRelayCandidate, strategy, routeKey string) []marketplaceRelayCandidate {
	if len(candidates) <= 1 {
		return candidates
	}
	indexByID := map[string]marketplaceRelayCandidate{}
	channels := make([]shared.MarketplaceChannel, 0, len(candidates))
	fallbacks := []marketplaceRelayCandidate{}
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.ChannelID) == "" {
			fallbacks = append(fallbacks, candidate)
			continue
		}
		indexByID[candidate.ChannelID] = candidate
		channels = append(channels, candidate.Channel)
	}
	orderedChannels := orderMarketplaceChannelsByStrategy(channels, strategy, routeKey)
	out := make([]marketplaceRelayCandidate, 0, len(candidates))
	for _, ch := range orderedChannels {
		if candidate, ok := indexByID[ch.ID]; ok {
			out = append(out, candidate)
		}
	}
	out = append(out, fallbacks...)
	return out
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

type geminiRequestInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiRequestFileData struct {
	MimeType string `json:"mimeType"`
	FileURI  string `json:"fileUri"`
}

type geminiRequestPart struct {
	Text       string                   `json:"text,omitempty"`
	InlineData *geminiRequestInlineData `json:"inlineData,omitempty"`
	FileData   *geminiRequestFileData   `json:"fileData,omitempty"`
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

func openAIReasoningEffortFromRequestBody(data []byte) string {
	var payload struct {
		ReasoningEffort string `json:"reasoning_effort"`
		Reasoning       struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(firstNonEmpty(payload.ReasoningEffort, payload.Reasoning.Effort))
}

func marketplaceReasoningEffortBudget(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal", "none":
		return 0
	case "low":
		return 2048
	case "high":
		return 16384
	case "medium", "":
		return 8192
	default:
		return 8192
	}
}

func intFromAny(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		i, err := x.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

func boolFromAny(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	default:
		return false, false
	}
}

func stringFromAny(v any) string { return strings.TrimSpace(fmt.Sprint(v)) }

func marketplaceBillingDetailJSON(model shared.MarketplaceModel, charge marketplaceUsageCharge, group shared.MarketplaceUserGroup, rateGroup shared.MarketplaceRateGroup) string {
	inputPrice := model.InputPricePer1K
	if inputPrice <= 0 {
		inputPrice = model.PricePer1K
	}
	outputPrice := model.OutputPricePer1K
	if outputPrice <= 0 {
		outputPrice = model.PricePer1K
	}
	detail := map[string]any{
		"tier":                     "standard",
		"billing_unit":             charge.BillingUnit,
		"billable_units":           charge.BillableUnits,
		"input_price_per_million":  inputPrice * 1000,
		"output_price_per_million": outputPrice * 1000,
		"input_revenue":            charge.InputRevenue,
		"output_revenue":           charge.OutputRevenue,
		"total_revenue":            charge.TotalRevenue,
		"cached_tokens":            charge.CachedTokens,
		"cache_write_tokens":       charge.CacheWriteTokens,
	}
	if group.ID != "" {
		detail["user_group"] = group.Name
	}
	if rateGroup.ID != "" {
		detail["rate_group"] = rateGroup.Name
		detail["rate_group_input_ratio"] = rateGroup.InputRatio
		detail["rate_group_output_ratio"] = rateGroup.OutputRatio
		detail["rate_group_cache_ratio"] = rateGroup.CacheRatio
	}
	out, err := json.Marshal(detail)
	if err != nil {
		return "{}"
	}
	return string(out)
}

func (s *Server) marketplaceEffectiveUserPolicy(ctx context.Context, user shared.MarketplaceUser) (shared.MarketplaceUserGroup, shared.MarketplaceRateGroup, error) {
	var base shared.MarketplaceUserGroup
	groupID := strings.TrimSpace(user.GroupID)
	if groupID == "" {
		groupID = "default"
	}
	if groupID != "" {
		group, err := s.store.GetMarketplaceUserGroup(ctx, groupID)
		if err != nil {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy user group %q: %w", groupID, err)
		}
		if !group.Enabled {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy user group %q disabled", groupID)
		}
		base = group
	}
	modelGroups := make([]shared.MarketplaceUserGroup, 0, len(user.ModelGroupIDs))
	for _, id := range user.ModelGroupIDs {
		if strings.TrimSpace(id) == "" || strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(user.GroupID)) {
			continue
		}
		group, err := s.store.GetMarketplaceUserGroup(ctx, id)
		if err != nil {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy model group %q: %w", id, err)
		}
		if !group.Enabled {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy model group %q disabled", id)
		}
		modelGroups = append(modelGroups, group)
	}
	effective := mergeMarketplaceUserGroups(base, modelGroups)
	var rateGroup shared.MarketplaceRateGroup
	if strings.TrimSpace(user.RateGroupID) != "" {
		group, err := s.store.GetMarketplaceRateGroup(ctx, user.RateGroupID)
		if err != nil {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy rate group %q: %w", user.RateGroupID, err)
		}
		if !group.Enabled {
			return shared.MarketplaceUserGroup{}, shared.MarketplaceRateGroup{}, fmt.Errorf("effective policy rate group %q disabled", user.RateGroupID)
		}
		rateGroup = group
	}
	return effective, rateGroup, nil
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

func writeMarketplaceGatewayProxyResponseWithStatus(w http.ResponseWriter, resp *http.Response, statusCode int, opts marketplaceRoutingRuntimeOptions) []byte {
	setOpenAICORSHeaders(w.Header())
	if contentType := strings.TrimSpace(resp.Header.Get("Content-Type")); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	copyMarketplaceResponseHeaders(w.Header(), resp.Header, opts.ResponseHeaderPassthroughEnabled, opts.ResponseHeaderPassthroughAllowlist)
	w.WriteHeader(statusCode)
	return copyAndCapture(w, resp.Body, maxGatewayUsageCapture)
}

func (s *Server) handleMarketplaceWebSocket(w http.ResponseWriter, r *http.Request) {
	opts := s.marketplaceRoutingOptions(r.Context())
	if opts.WebSocketAuthEnabled {
		token := bearerTokenFromRequest(r)
		if token == "" {
			token = strings.TrimSpace(r.URL.Query().Get("access_token"))
		}
		if token == "" {
			writeOpenAIError(w, http.StatusUnauthorized, "missing bearer token", "invalid_request_error")
			return
		}
		key, err := s.store.GetMarketplaceKeyWithQuota(r.Context(), token)
		if err != nil || !key.Enabled {
			writeOpenAIError(w, http.StatusUnauthorized, "invalid key", "invalid_request_error")
			return
		}
		clientIP, _ := requestClientHost(r)
		if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
			writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
			return
		}
		user, err := s.store.GetMarketplaceUser(r.Context(), key.UserID)
		if err != nil {
			writeOpenAIError(w, http.StatusUnauthorized, "invalid key user", "invalid_request_error")
			return
		}
		if err := marketplaceUserCanStartRequest(user); err != nil {
			writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
			return
		}
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeOpenAIError(w, http.StatusBadRequest, "websocket upgrade required", "invalid_request_error")
		return
	}
	writeOpenAIError(w, http.StatusNotImplemented, "websocket relay is not implemented", "api_error")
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
	endpoint, err := buildPoolEndpoint(pool.Endpoint, "/api/pool/ai/proxy", r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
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

func buildPoolEndpoint(rawBase, fixedPath, rawQuery string) (string, error) {
	fixedPath = strings.TrimSpace(fixedPath)
	if fixedPath == "" || !strings.HasPrefix(fixedPath, "/") || strings.HasPrefix(fixedPath, "//") {
		return "", fmt.Errorf("pool endpoint path is invalid")
	}
	if strings.Contains(fixedPath, "://") || strings.ContainsAny(fixedPath, "?#") {
		return "", fmt.Errorf("pool endpoint path must be fixed")
	}
	for _, part := range strings.Split(fixedPath, "/") {
		if part == ".." || part == "." {
			return "", fmt.Errorf("pool endpoint path traversal is not allowed")
		}
	}
	rawQuery = strings.TrimSpace(rawQuery)
	if strings.ContainsAny(rawQuery, "?#") {
		return "", fmt.Errorf("pool endpoint query is invalid")
	}
	queryValues, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", fmt.Errorf("pool endpoint query is invalid: %w", err)
	}
	base, err := parsePoolBaseEndpoint(rawBase)
	if err != nil {
		return "", err
	}
	base.Path = strings.TrimRight(base.Path, "/") + fixedPath
	base.RawQuery = queryValues.Encode()
	return base.String(), nil
}

func parsePoolBaseEndpoint(rawBase string) (*url.URL, error) {
	normalized := normalizeHTTPEndpoint(rawBase)
	base, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("pool endpoint is invalid: %w", err)
	}
	if base.Scheme != "http" && base.Scheme != "https" {
		return nil, fmt.Errorf("pool endpoint scheme is not allowed")
	}
	if strings.TrimSpace(base.Host) == "" {
		return nil, fmt.Errorf("pool endpoint host is required")
	}
	if base.User != nil {
		return nil, fmt.Errorf("pool endpoint userinfo is not allowed")
	}
	if base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("pool endpoint query and fragment are not allowed")
	}
	for _, part := range strings.Split(base.EscapedPath(), "/") {
		if part == ".." || part == "." || strings.EqualFold(part, "%2e") || strings.EqualFold(part, "%2e%2e") {
			return nil, fmt.Errorf("pool endpoint path traversal is not allowed")
		}
	}
	return base, nil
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

func copyMarketplaceResponseHeaders(dst, src http.Header, enabled bool, allowlist []string) {
	if !enabled {
		return
	}
	allowed := map[string]bool{}
	for _, key := range normalizeMarketplaceResponseHeaderAllowlist(allowlist) {
		allowed[strings.ToLower(key)] = true
	}
	if len(allowed) == 0 {
		return
	}
	for key, values := range src {
		normalized := strings.ToLower(strings.TrimSpace(key))
		if !allowed[normalized] || !marketplaceResponseHeaderMayPass(normalized) {
			continue
		}
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				dst.Add(key, value)
			}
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
	// Global per-IP rate limiting (prevents volumetric attacks)
	clientIP, _ := requestClientHost(r)
	if tracker := getGlobalIPRateTracker(); tracker != nil {
		if allowed, reason := tracker.AllowAndRecordIP(clientIP); !allowed {
			writeOpenAIError(w, http.StatusTooManyRequests, reason, "invalid_request_error")
			return
		}
	}

	key, err := s.store.GetMarketplaceKeyWithQuota(r.Context(), bearerTokenFromRequest(r))
	if err != nil || !key.Enabled {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key", "invalid_request_error")
		return
	}
	clientIP, _ = requestClientHost(r)
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	var userGroup shared.MarketplaceUserGroup
	user, userErr := s.store.GetMarketplaceUser(r.Context(), key.UserID)
	if userErr != nil {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key user", "invalid_request_error")
		return
	}
	if err := marketplaceUserCanStartRequest(user); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	userGroup, _, policyErr := s.marketplaceEffectiveUserPolicy(r.Context(), user)
	if policyErr != nil {
		writeOpenAIError(w, http.StatusBadGateway, policyErr.Error(), "api_error")
		return
	}
	models, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	channels, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	providers, err := s.store.ListMarketplaceProviders(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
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
	// Global per-IP rate limiting (prevents volumetric attacks)
	clientIP, _ := requestClientHost(r)
	if tracker := getGlobalIPRateTracker(); tracker != nil {
		if allowed, reason := tracker.AllowAndRecordIP(clientIP); !allowed {
			writeOpenAIError(w, http.StatusTooManyRequests, reason, "invalid_request_error")
			return
		}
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
	clientIP, _ = requestClientHost(r)
	if err := marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC()); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	var userGroup shared.MarketplaceUserGroup
	user, userErr := s.store.GetMarketplaceUser(r.Context(), key.UserID)
	if userErr != nil {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid key user", "invalid_request_error")
		return
	}
	if err := marketplaceUserCanStartRequest(user); err != nil {
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "invalid_request_error")
		return
	}
	userGroup, _, policyErr := s.marketplaceEffectiveUserPolicy(r.Context(), user)
	if policyErr != nil {
		writeOpenAIError(w, http.StatusBadGateway, policyErr.Error(), "api_error")
		return
	}
	models, err := s.store.ListMarketplaceModels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	channels, err := s.store.ListMarketplaceChannels(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
	providers, err := s.store.ListMarketplaceProviders(r.Context())
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "api_error")
		return
	}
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
	var logFirstTokenMs int64
	logAPIKeyIndex := -1
	logRouteReason := ""
	logRequestPath := r.URL.Path
	logReasoningEffort := ""
	logBillingDetailJSON := "{}"
	logPrechargeStatus := "not_required"
	logSettlementStatus := "not_required"
	logSettlementErrors := []string{}
	recordSettlementErr := func(stage string, err error) {
		if err == nil {
			return
		}
		stage = strings.TrimSpace(stage)
		if stage == "" {
			stage = "unknown"
		}
		logSettlementErrors = append(logSettlementErrors, stage+": "+redactMarketplaceSecretPatterns(err.Error()))
	}
	logRequest := func(statusCode int, errMessage string) {
		errText := strings.TrimSpace(errMessage)
		if len(logSettlementErrors) > 0 {
			settlementText := "settlement write failed: " + strings.Join(logSettlementErrors, "; ")
			if errText == "" {
				errText = settlementText
			} else {
				errText += "; " + settlementText
			}
		}
		_ = s.store.CreateMarketplaceRequestLog(r.Context(), shared.MarketplaceRequestLog{
			RequestID: requestID, UpstreamRequestID: r.Header.Get("X-Cqyd-Upstream-Request-Id"), UserID: logUserID, KeyID: logKeyID, Model: logModel,
			ChannelID: logChannelID, ProviderID: logProviderID, ChannelName: logChannelName, ProviderName: logProviderName, UserGroupID: logUserGroupID, UserGroupName: logUserGroupName, ClientIP: logClientIP, Stream: logStream, RetryCount: logRetryCount, Phase: "final", AttemptIndex: logRetryCount, RouteReason: logRouteReason, UpstreamStatusCode: logUpstreamStatusCode, APIKeyIndex: logAPIKeyIndex, PrechargeStatus: logPrechargeStatus, SettlementStatus: logSettlementStatus, StatusCode: statusCode,
			ElapsedMs: time.Since(started).Milliseconds(), FirstTokenMs: logFirstTokenMs, RequestPath: logRequestPath, ReasoningEffort: logReasoningEffort, BillingDetailJSON: logBillingDetailJSON, ErrorType: classifyMarketplaceRequestError(statusCode, errText), ErrorMessage: redactMarketplaceSecretPatterns(errText),
		})
	}
	logAttempt := func(attemptIndex, upstreamStatus, statusCode int, elapsed time.Duration, errMessage string) {
		_ = s.store.CreateMarketplaceRequestLog(r.Context(), shared.MarketplaceRequestLog{
			RequestID: requestID, UpstreamRequestID: r.Header.Get("X-Cqyd-Upstream-Request-Id"), UserID: logUserID, KeyID: logKeyID, Model: logModel,
			ChannelID: logChannelID, ProviderID: logProviderID, ChannelName: logChannelName, ProviderName: logProviderName, UserGroupID: logUserGroupID, UserGroupName: logUserGroupName, ClientIP: logClientIP, Stream: logStream, RetryCount: logRetryCount, Phase: "attempt", AttemptIndex: attemptIndex, RouteReason: logRouteReason, UpstreamStatusCode: upstreamStatus, APIKeyIndex: logAPIKeyIndex, PrechargeStatus: logPrechargeStatus, SettlementStatus: logSettlementStatus, StatusCode: statusCode,
			ElapsedMs: elapsed.Milliseconds(), FirstTokenMs: elapsed.Milliseconds(), RequestPath: logRequestPath, ReasoningEffort: logReasoningEffort, BillingDetailJSON: logBillingDetailJSON, ErrorType: classifyMarketplaceRequestError(statusCode, errMessage), ErrorMessage: redactMarketplaceSecretPatterns(strings.TrimSpace(errMessage)),
		})
	}
	// Global per-IP rate limiting (prevents volumetric attacks)
	clientIP, _ := requestClientHost(r)
	if tracker := getGlobalIPRateTracker(); tracker != nil {
		if allowed, reason := tracker.AllowAndRecordIP(clientIP); !allowed {
			writeOpenAIError(w, http.StatusTooManyRequests, reason, "invalid_request_error")
			return
		}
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
	userGroup, userRateGroup, policyErr := s.marketplaceEffectiveUserPolicy(r.Context(), user)
	if policyErr != nil {
		logRequest(http.StatusBadGateway, policyErr.Error())
		writeOpenAIError(w, http.StatusBadGateway, policyErr.Error(), "api_error")
		return
	}
	if userGroup.ID != "" {
		logUserGroupID = userGroup.ID
		logUserGroupName = userGroup.Name
	}
	clientIP, _ = requestClientHost(r)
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

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.marketplaceRequestBodyLimitBytes(r.Context())))
	if err != nil {
		logRequest(http.StatusBadRequest, err.Error())
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	logStream = openAIRequestWantsStream(body)
	logReasoningEffort = openAIReasoningEffortFromRequestBody(body)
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
	routingOptions := s.marketplaceRoutingOptions(r.Context())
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
	requestInputModalities := openAIRequestInputModalities(r.URL.Path, contentType, body)
	if err := marketplaceModelSupportsInputModalities(mktModel, requestInputModalities); err != nil {
		logRequest(http.StatusBadRequest, err.Error())
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	provider, pErr := s.store.GetMarketplaceProvider(r.Context(), mktModel.ProviderID)
	tries := marketplaceRelayCandidates(resolved, modelName, channels, mktModel, provider, pErr == nil, userGroup)
	tries, routeModalityErr := marketplaceRelayCandidatesSupportingInputModalities(tries, resolved, modelName, requestInputModalities)
	routeKey := resolved.InternalModel
	tries = orderMarketplaceRelayCandidatesByStrategy(tries, routingOptions.ChannelSelectionStrategy, routeKey)
	stickyKey := ""
	if routingOptions.SessionStickyEnabled {
		stickyKey = marketplaceStickyRouteKey(r, body, key.ID, resolved.InternalModel)
		tries = preferStickyRelayCandidate(tries, stickyKey, time.Now().UTC())
	}
	if len(tries) == 0 {
		logRequest(http.StatusNotFound, firstNonEmpty(routeModalityErr, "model not available: "+modelName))
		writeOpenAIError(w, http.StatusNotFound, firstNonEmpty(routeModalityErr, "model not available: "+modelName), "invalid_request_error")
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
		if err := s.store.ReleaseMarketplaceQuotaReservation(r.Context(), key.UserID, resolved.InternalModel, reservedQuotaTokens); err != nil {
			recordSettlementErr("quota_release", err)
			return
		}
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
		if _, err := s.store.AdjustMarketplaceUserBalance(r.Context(), key.UserID, precharged, "refund", "marketplace failed refund: "+resolved.InternalModel+" ("+reason+")", "system"); err != nil {
			recordSettlementErr("refund", err)
			logSettlementStatus = "refund_failed"
			return
		}
		logSettlementStatus = "refunded"
	}
	if marketplaceModelRequiresPositiveBalance(mktModel) {
		logPrechargeStatus = "estimated"
		logSettlementStatus = "pending"
		precharged = applyMarketplaceRateGroupToPrecharge(estimateMarketplacePrecharge(mktModel, body), userRateGroup)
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
		if err := marketplaceChannelSupportsInputModalities(try.Channel, upstreamModel, resolved.InternalModel, modelName, requestInputModalities); err != nil {
			upstreamErr = err
			continue
		}
		if err := marketplaceAdapterSupportsInputModalities(adapter, requestInputModalities); err != nil {
			upstreamErr = err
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
			writeMarketplaceGatewayProxyResponseWithStatus(w, resp, mappedStatus, routingOptions)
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
				copyMarketplaceResponseHeaders(w.Header(), resp.Header, routingOptions.ResponseHeaderPassthroughEnabled, routingOptions.ResponseHeaderPassthroughAllowlist)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(mappedStatus)
				_, _ = w.Write(converted)
				captured = converted
			} else {
				captured = raw
				setOpenAICORSHeaders(w.Header())
				if contentType := strings.TrimSpace(resp.Header.Get("Content-Type")); contentType != "" {
					w.Header().Set("Content-Type", contentType)
				}
				copyMarketplaceResponseHeaders(w.Header(), resp.Header, routingOptions.ResponseHeaderPassthroughEnabled, routingOptions.ResponseHeaderPassthroughAllowlist)
				w.WriteHeader(mappedStatus)
				_, _ = w.Write(raw)
			}
		}

		usage := openAIUsageFromResponse(captured)
		promptTk, compTk := int(usage.PromptTokens), int(usage.CompletionTokens)
		totalTk := promptTk + compTk

		charge := applyMarketplaceRateGroupToCharge(applyMarketplaceUserGroupPriceRatio(calculateMarketplaceUsageCharge(mktModel, promptTk, compTk, reqBody, captured), userGroup), userRateGroup)
		logFirstTokenMs = lastAttemptElapsed.Milliseconds()
		logBillingDetailJSON = marketplaceBillingDetailJSON(mktModel, charge, userGroup, userRateGroup)

		if err := s.store.CreateMarketplaceUsage(r.Context(), shared.MarketplaceUsage{
			UserID: key.UserID, KeyID: key.ID, Model: resolved.InternalModel,
			ProviderID: providerID, ChannelID: channelID,
			PromptTokens: promptTk, CompletionTokens: compTk, TotalTokens: totalTk,
			BillingUnit: charge.BillingUnit, BillableUnits: charge.BillableUnits, UnitCost: charge.UnitCost, UnitRevenue: charge.UnitRevenue, CachedTokens: charge.CachedTokens, CacheWriteTokens: charge.CacheWriteTokens,
			InputCost: charge.InputCost, OutputCost: charge.OutputCost, TotalCost: charge.TotalCost,
			InputRevenue: charge.InputRevenue, OutputRevenue: charge.OutputRevenue, TotalRevenue: charge.TotalRevenue, Profit: charge.Profit, IsCached: charge.IsCached,
		}); err != nil {
			recordSettlementErr("usage", err)
			logSettlementStatus = "usage_failed"
		}
		if charge.TotalRevenue > 0 || precharged > 0 {
			_, delta := marketplacePrechargeSettlement(precharged, charge.TotalRevenue)
			if delta > 0 {
				if _, err := s.store.AdjustMarketplaceUserBalance(r.Context(), key.UserID, delta, "settle_refund", "marketplace settle refund: "+resolved.InternalModel, "system"); err != nil {
					recordSettlementErr("settle_refund", err)
					logSettlementStatus = "refund_failed"
				} else {
					logSettlementStatus = "refunded"
				}
			} else if delta < 0 {
				if _, err := s.store.DeductMarketplaceUserBalance(r.Context(), key.UserID, -delta, "marketplace settle: "+resolved.InternalModel, key.ID); err != nil {
					recordSettlementErr("settle_deduct", err)
					logSettlementStatus = "deduct_failed"
				} else {
					logSettlementStatus = "deducted"
				}
			} else {
				logSettlementStatus = "settled"
			}
		}
		if charge.TotalRevenue > 0 {
			if err := s.store.IncrementMarketplaceKeyMoneyUsed(r.Context(), key.ID, charge.TotalRevenue); err != nil {
				recordSettlementErr("key_money", err)
			}
		}
		if err := s.store.MarkMarketplaceKeyUsed(r.Context(), key.ID, totalTk, clientIP); err != nil {
			recordSettlementErr("key_usage", err)
		}
		if routingOptions.SessionStickyEnabled {
			rememberStickyRelayCandidate(stickyKey, try, routingOptions.SessionStickyTTL, time.Now().UTC())
		}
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
		bill, billErr := s.store.GetMarketplaceBill(r.Context(), key.UserID, now.Year(), int(now.Month()))
		if billErr != nil && !errors.Is(billErr, sql.ErrNoRows) {
			recordSettlementErr("bill", billErr)
		}
		bill.UserID = key.UserID
		bill.Year = now.Year()
		bill.Month = int(now.Month())
		bill.TotalRequests++
		bill.TotalTokens += int64(totalTk)
		bill.TotalCost += charge.TotalRevenue
		if err := s.store.UpsertMarketplaceBill(r.Context(), bill); err != nil {
			recordSettlementErr("bill", err)
		}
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
				continue
			}
			if text, ok := m["input_text"].(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "")
	case map[string]any:
		if text, ok := value["text"].(string); ok {
			return text
		}
		if text, ok := value["input_text"].(string); ok {
			return text
		}
		if inner, ok := value["content"]; ok {
			return openAIContentText(inner)
		}
		return ""
	default:
		return ""
	}
}

func openAIRequestInputModalities(path, contentType string, body []byte) []string {
	mods := map[string]struct{}{}
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			mods[value] = struct{}{}
		}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data") {
		switch marketplaceCapabilityFromPath(path) {
		case "audio":
			add("audio")
		case "image":
			add("text")
			add("image")
		default:
			add("text")
		}
		return sortedMarketplaceModalities(mods)
	}
	var payload struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
		Input  any `json:"input"`
		Prompt any `json:"prompt"`
	}
	_ = json.Unmarshal(body, &payload)
	for _, msg := range payload.Messages {
		for _, mod := range openAIContentModalities(msg.Content) {
			add(mod)
		}
	}
	for _, mod := range openAIContentModalities(payload.Input) {
		add(mod)
	}
	for _, mod := range openAIContentModalities(payload.Prompt) {
		add(mod)
	}
	if len(mods) == 0 {
		add("text")
	}
	return sortedMarketplaceModalities(mods)
}

func sortedMarketplaceModalities(mods map[string]struct{}) []string {
	order := []string{"text", "image", "video", "audio", "embedding", "rerank"}
	out := make([]string, 0, len(mods))
	for _, item := range order {
		if _, ok := mods[item]; ok {
			out = append(out, item)
			delete(mods, item)
		}
	}
	for item := range mods {
		out = append(out, item)
	}
	return normalizeStringList(out)
}

func openAIContentModalities(content any) []string {
	mods := map[string]struct{}{}
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			mods[value] = struct{}{}
		}
	}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case string:
			add("text")
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			typeName := strings.ToLower(strings.TrimSpace(stringValue(v["type"])))
			switch typeName {
			case "text", "input_text":
				add("text")
			case "image_url", "input_image":
				add("image")
			case "video_url", "input_video":
				add("video")
			case "audio_url", "input_audio":
				add("audio")
			}
			if _, ok := v["text"]; ok {
				add("text")
			}
			if _, ok := v["input_text"]; ok {
				add("text")
			}
			if _, ok := v["image_url"]; ok {
				add("image")
			}
			if _, ok := v["video_url"]; ok {
				add("video")
			}
			if _, ok := v["input_image"]; ok {
				add("image")
			}
			if _, ok := v["input_video"]; ok {
				add("video")
			}
			if content, ok := v["content"]; ok {
				walk(content)
			}
			if mimeType := strings.ToLower(strings.TrimSpace(stringValue(v["mime_type"]))); strings.HasPrefix(mimeType, "image/") {
				add("image")
			} else if strings.HasPrefix(mimeType, "video/") {
				add("video")
			} else if strings.HasPrefix(mimeType, "audio/") {
				add("audio")
			}
		}
	}
	walk(content)
	return sortedMarketplaceModalities(mods)
}

func stringValue(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func marketplaceModelSupportsInputModalities(model shared.MarketplaceModel, required []string) error {
	allowed := marketplaceModelInputModalities(model)
	for _, item := range required {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" || stringSliceContains(allowed, item) {
			continue
		}
		return fmt.Errorf("model %s does not support %s input", firstNonEmpty(model.DisplayName, model.Name), item)
	}
	return nil
}

func marketplaceModelInputModalities(model shared.MarketplaceModel) []string {
	allowed := []string{"text"}
	for _, item := range model.InputModalities {
		item = strings.ToLower(strings.TrimSpace(item))
		if item != "" {
			allowed = appendUniqueString(allowed, item)
		}
	}
	for _, tag := range model.CapabilityTags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if strings.HasPrefix(tag, "input:") {
			allowed = appendUniqueString(allowed, strings.TrimSpace(strings.TrimPrefix(tag, "input:")))
		}
		if tag == "vision" || tag == "image" {
			allowed = appendUniqueString(allowed, "image")
		}
		if tag == "video" {
			allowed = appendUniqueString(allowed, "video")
		}
		if tag == "audio" {
			allowed = appendUniqueString(allowed, "audio")
		}
	}
	modelType := strings.ToLower(strings.TrimSpace(model.Type))
	if model.SupportsVision || modelType == "vision" || modelType == "image" {
		allowed = appendUniqueString(allowed, "image")
	}
	if modelType == "video" {
		allowed = appendUniqueString(allowed, "video")
	}
	if modelType == "audio" {
		allowed = appendUniqueString(allowed, "audio")
	}
	return normalizeStringList(allowed)
}

func marketplaceRelayCandidatesSupportingInputModalities(candidates []marketplaceRelayCandidate, resolved marketplaceModelMappingResolution, requestedModel string, required []string) ([]marketplaceRelayCandidate, string) {
	out := make([]marketplaceRelayCandidate, 0, len(candidates))
	lastErr := ""
	for _, candidate := range candidates {
		upstreamModel := marketplaceCandidateUpstreamModel(candidate, resolved, requestedModel)
		adapter := marketplaceAdapterForProvider(candidate.ProviderType)
		if err := marketplaceChannelSupportsInputModalities(candidate.Channel, upstreamModel, resolved.InternalModel, requestedModel, required); err != nil {
			lastErr = err.Error()
			continue
		}
		if err := marketplaceAdapterSupportsInputModalities(adapter, required); err != nil {
			lastErr = err.Error()
			continue
		}
		out = append(out, candidate)
	}
	return out, lastErr
}

func marketplaceChannelSupportsInputModalities(ch shared.MarketplaceChannel, upstreamModel, internalModel, requestedModel string, required []string) error {
	if ch.ModelOptions == nil || len(ch.ModelOptions) == 0 {
		return nil
	}
	option, ok := marketplaceChannelModelOptionFor(ch.ModelOptions, upstreamModel, internalModel, requestedModel)
	if !ok || len(option.InputModalities) == 0 {
		return nil
	}
	allowed := normalizeStringList(option.InputModalities)
	if len(allowed) == 0 {
		return nil
	}
	for _, item := range required {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" || stringSliceContains(allowed, item) {
			continue
		}
		return fmt.Errorf("channel %s model %s does not support %s input", firstNonEmpty(ch.Name, ch.ID), firstNonEmpty(upstreamModel, internalModel, requestedModel), item)
	}
	return nil
}

func marketplaceChannelModelOptionFor(options map[string]shared.MarketplaceChannelModelOption, names ...string) (shared.MarketplaceChannelModelOption, bool) {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		for key, option := range options {
			if strings.EqualFold(strings.TrimSpace(key), name) {
				return option, true
			}
		}
	}
	return shared.MarketplaceChannelModelOption{}, false
}

func marketplaceAdapterSupportsInputModalities(adapter marketplaceProviderAdapter, required []string) error {
	allowed := []string{"text"}
	provider := ""
	if concrete, ok := adapter.(marketplaceAdapter); ok {
		provider = concrete.provider
	}
	switch adapter.Name() {
	case "claude":
		allowed = []string{"text", "image"}
	case "gemini":
		allowed = []string{"text", "image", "video", "audio"}
	default:
		if strings.EqualFold(provider, "ollama") {
			allowed = []string{"text", "image"}
		} else {
			allowed = []string{"text", "image", "video", "audio"}
		}
	}
	for _, item := range required {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" || stringSliceContains(allowed, item) {
			continue
		}
		return fmt.Errorf("provider %s does not support %s input", firstNonEmpty(adapter.Name(), provider), item)
	}
	return nil
}

func openAIDataURLParts(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), "data:") {
		return "", "", false
	}
	header, data, ok := strings.Cut(strings.TrimPrefix(raw, "data:"), ",")
	if !ok {
		return "", "", false
	}
	mimeType := strings.TrimSpace(strings.Split(header, ";")[0])
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return mimeType, data, true
}

func openAIMediaURLFromPart(part map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := part[key]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case map[string]any:
			if urlValue := strings.TrimSpace(stringValue(v["url"])); urlValue != "" {
				return urlValue
			}
			if urlValue := strings.TrimSpace(stringValue(v["image_url"])); urlValue != "" {
				return urlValue
			}
			if urlValue := strings.TrimSpace(stringValue(v["video_url"])); urlValue != "" {
				return urlValue
			}
			if urlValue := strings.TrimSpace(stringValue(v["audio_url"])); urlValue != "" {
				return urlValue
			}
		}
	}
	return ""
}

func openAIAudioInlineDataFromPart(part map[string]any) (string, string, bool) {
	value, ok := part["input_audio"]
	if !ok {
		value = part["audio"]
	}
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "", "", false
		}
		if mimeType, data, ok := openAIDataURLParts(v); ok {
			return mimeType, data, true
		}
		return "audio/mpeg", strings.TrimSpace(v), true
	case map[string]any:
		data := strings.TrimSpace(stringValue(v["data"]))
		if data == "" {
			return "", "", false
		}
		format := strings.ToLower(strings.TrimSpace(firstNonEmpty(stringValue(v["format"]), stringValue(v["mime_type"]), stringValue(v["mimeType"]))))
		if strings.HasPrefix(format, "audio/") {
			return format, data, true
		}
		switch format {
		case "wav", "wave":
			return "audio/wav", data, true
		case "mp3", "mpeg":
			return "audio/mpeg", data, true
		case "m4a":
			return "audio/mp4", data, true
		case "ogg":
			return "audio/ogg", data, true
		case "flac":
			return "audio/flac", data, true
		default:
			return "audio/mpeg", data, true
		}
	default:
		return "", "", false
	}
}

func inferMarketplaceMediaMime(raw, fallback string) string {
	if mimeType, _, ok := openAIDataURLParts(raw); ok {
		return mimeType
	}
	low := strings.ToLower(strings.TrimSpace(raw))
	for suffix, mimeType := range map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".gif":  "image/gif",
		".mp4":  "video/mp4",
		".mov":  "video/quicktime",
		".webm": "video/webm",
		".mp3":  "audio/mpeg",
		".wav":  "audio/wav",
	} {
		if strings.Contains(low, suffix) {
			return mimeType
		}
	}
	return fallback
}

func openAIChatRequestToClaudeMessages(body []byte, upstreamModel string) ([]byte, error) {
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		MaxTokens       int            `json:"max_tokens"`
		Temperature     *float64       `json:"temperature,omitempty"`
		Stream          bool           `json:"stream,omitempty"`
		ReasoningEffort string         `json:"reasoning_effort,omitempty"`
		Reasoning       map[string]any `json:"reasoning,omitempty"`
		Thinking        map[string]any `json:"thinking,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 1024
	}
	type claudeMessage struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	out := struct {
		Model       string          `json:"model"`
		System      string          `json:"system,omitempty"`
		Messages    []claudeMessage `json:"messages"`
		MaxTokens   int             `json:"max_tokens"`
		Temperature *float64        `json:"temperature,omitempty"`
		Stream      bool            `json:"stream,omitempty"`
		Thinking    map[string]any  `json:"thinking,omitempty"`
	}{Model: upstreamModel, MaxTokens: req.MaxTokens, Temperature: req.Temperature, Stream: req.Stream}
	if len(req.Thinking) > 0 {
		out.Thinking = req.Thinking
	} else {
		effort := firstNonEmpty(req.ReasoningEffort, stringValue(req.Reasoning["effort"]))
		if budget := marketplaceReasoningEffortBudget(effort); budget > 0 {
			out.Thinking = map[string]any{"type": "enabled", "budget_tokens": budget}
		}
	}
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
			if _, ok := msg.Content.(string); ok {
				out.Messages = append(out.Messages, claudeMessage{Role: msg.Role, Content: content})
				continue
			}
			blocks, err := openAIContentToClaudeBlocks(msg.Content)
			if err != nil {
				return nil, err
			}
			if len(blocks) == 0 && content != "" {
				out.Messages = append(out.Messages, claudeMessage{Role: msg.Role, Content: content})
			} else {
				out.Messages = append(out.Messages, claudeMessage{Role: msg.Role, Content: blocks})
			}
		}
	}
	return json.Marshal(out)
}

func openAIContentToClaudeBlocks(content any) ([]map[string]any, error) {
	switch value := content.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return nil, nil
		}
		return []map[string]any{{"type": "text", "text": value}}, nil
	case []any:
		blocks := make([]map[string]any, 0, len(value))
		for _, item := range value {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typeName := strings.ToLower(strings.TrimSpace(stringValue(m["type"])))
			if typeName == "" && m["text"] != nil {
				typeName = "text"
			}
			switch typeName {
			case "text", "input_text":
				text := firstNonEmpty(stringValue(m["text"]), stringValue(m["input_text"]))
				if strings.TrimSpace(text) != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": text})
				}
			case "image_url", "input_image":
				urlValue := openAIMediaURLFromPart(m, "image_url", "input_image")
				if urlValue == "" {
					continue
				}
				if mimeType, data, ok := openAIDataURLParts(urlValue); ok {
					blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mimeType, "data": data}})
				} else {
					blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": urlValue}})
				}
			case "video_url", "input_video":
				return nil, fmt.Errorf("claude adapter does not support video input")
			case "audio_url", "input_audio":
				return nil, fmt.Errorf("claude adapter does not support audio input")
			}
		}
		return blocks, nil
	default:
		return nil, nil
	}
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
		Temperature     *float64       `json:"temperature,omitempty"`
		MaxTokens       int            `json:"max_tokens"`
		ReasoningEffort string         `json:"reasoning_effort,omitempty"`
		Reasoning       map[string]any `json:"reasoning,omitempty"`
		ExtraBody       map[string]any `json:"extra_body,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	type content struct {
		Role  string              `json:"role"`
		Parts []geminiRequestPart `json:"parts"`
	}
	out := struct {
		SystemInstruction *struct {
			Parts []geminiRequestPart `json:"parts"`
		} `json:"systemInstruction,omitempty"`
		Contents         []content      `json:"contents"`
		GenerationConfig map[string]any `json:"generationConfig,omitempty"`
	}{}
	for _, msg := range req.Messages {
		parts := openAIContentToGeminiParts(msg.Content)
		if len(parts) == 0 {
			continue
		}
		if msg.Role == "system" {
			if out.SystemInstruction == nil {
				out.SystemInstruction = &struct {
					Parts []geminiRequestPart `json:"parts"`
				}{}
			}
			out.SystemInstruction.Parts = append(out.SystemInstruction.Parts, parts...)
			continue
		}
		role := "user"
		if msg.Role == "assistant" {
			role = "model"
		}
		out.Contents = append(out.Contents, content{Role: role, Parts: parts})
	}
	cfg := map[string]any{}
	if req.Temperature != nil {
		cfg["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		cfg["maxOutputTokens"] = req.MaxTokens
	}
	if google, ok := req.ExtraBody["google"].(map[string]any); ok {
		if thinking, ok := google["thinking_config"].(map[string]any); ok {
			geminiThinking := map[string]any{}
			if budget, exists := thinking["thinking_budget"]; exists {
				if value, ok := intFromAny(budget); ok {
					geminiThinking["thinkingBudget"] = value
					geminiThinking["includeThoughts"] = value > 0
				}
			}
			if include, exists := thinking["include_thoughts"]; exists {
				if value, ok := boolFromAny(include); ok {
					geminiThinking["includeThoughts"] = value
				}
			}
			if level := stringValue(thinking["thinking_level"]); level != "" {
				geminiThinking["thinkingLevel"] = level
			}
			if len(geminiThinking) > 0 {
				cfg["thinkingConfig"] = geminiThinking
			}
		}
	}
	if _, exists := cfg["thinkingConfig"]; !exists {
		effort := firstNonEmpty(req.ReasoningEffort, stringValue(req.Reasoning["effort"]))
		if budget := marketplaceReasoningEffortBudget(effort); budget > 0 {
			cfg["thinkingConfig"] = map[string]any{"thinkingBudget": budget, "includeThoughts": true}
		}
	}
	if len(cfg) > 0 {
		out.GenerationConfig = cfg
	}
	return json.Marshal(out)
}

func openAIContentToGeminiParts(content any) []geminiRequestPart {
	parts := []geminiRequestPart{}
	addMedia := func(urlValue, fallbackMime string) {
		urlValue = strings.TrimSpace(urlValue)
		if urlValue == "" {
			return
		}
		if mimeType, data, ok := openAIDataURLParts(urlValue); ok {
			parts = append(parts, geminiRequestPart{InlineData: &geminiRequestInlineData{MimeType: mimeType, Data: data}})
			return
		}
		parts = append(parts, geminiRequestPart{FileData: &geminiRequestFileData{MimeType: inferMarketplaceMediaMime(urlValue, fallbackMime), FileURI: urlValue}})
	}
	addInlineAudio := func(m map[string]any) bool {
		mimeType, data, ok := openAIAudioInlineDataFromPart(m)
		if !ok {
			return false
		}
		parts = append(parts, geminiRequestPart{InlineData: &geminiRequestInlineData{MimeType: mimeType, Data: data}})
		return true
	}
	switch value := content.(type) {
	case string:
		if strings.TrimSpace(value) != "" {
			parts = append(parts, geminiRequestPart{Text: value})
		}
	case []any:
		for _, item := range value {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typeName := strings.ToLower(strings.TrimSpace(stringValue(m["type"])))
			if typeName == "" && m["text"] != nil {
				typeName = "text"
			}
			switch typeName {
			case "text", "input_text":
				text := firstNonEmpty(stringValue(m["text"]), stringValue(m["input_text"]))
				if strings.TrimSpace(text) != "" {
					parts = append(parts, geminiRequestPart{Text: text})
				}
			case "image_url", "input_image":
				addMedia(openAIMediaURLFromPart(m, "image_url", "input_image"), "image/png")
			case "video_url", "input_video":
				addMedia(openAIMediaURLFromPart(m, "video_url", "input_video"), "video/mp4")
			case "audio_url":
				addMedia(openAIMediaURLFromPart(m, "audio_url"), "audio/mpeg")
			case "input_audio":
				if !addInlineAudio(m) {
					addMedia(openAIMediaURLFromPart(m, "input_audio"), "audio/mpeg")
				}
			}
		}
	}
	return parts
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
