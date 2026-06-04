package control

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"marketplace/internal/shared"
)

const (
	marketplaceChannelSelectionPriorityWeighted = "priority_weighted"
	marketplaceChannelSelectionPriorityOnly     = "priority_only"
	marketplaceChannelSelectionWeighted         = "weighted"
	marketplaceChannelSelectionRoundRobin       = "round_robin"
)

var marketplaceRoundRobinRoutes = struct {
	sync.Mutex
	next map[string]int
}{next: map[string]int{}}

type marketplaceModelImportOption struct {
	Type             string   `json:"type"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	UpstreamModel    string   `json:"upstream_model"`
	DisplayName      string   `json:"display_name"`
}

type marketplaceModelImportRequest struct {
	Models                    []string                                `json:"models"`
	ModelMappings             map[string]string                       `json:"model_mappings"`
	ProviderID                string                                  `json:"provider_id"`
	RateGroupID               string                                  `json:"rate_group_id"`
	Type                      string                                  `json:"type"`
	InputModalities           []string                                `json:"input_modalities"`
	OutputModalities          []string                                `json:"output_modalities"`
	ModelOptions              map[string]marketplaceModelImportOption `json:"model_options"`
	InputPricePer1K           float64                                 `json:"input_price_per_1k"`
	CacheWritePricePer1K      float64                                 `json:"cache_write_price_per_1k"`
	CacheReadPricePer1K       float64                                 `json:"cache_read_price_per_1k"`
	OutputPricePer1K          float64                                 `json:"output_price_per_1k"`
	InputCostPer1K            float64                                 `json:"input_cost_per_1k"`
	CacheWriteCostPer1K       float64                                 `json:"cache_write_cost_per_1k"`
	CacheReadCostPer1K        float64                                 `json:"cache_read_cost_per_1k"`
	OutputCostPer1K           float64                                 `json:"output_cost_per_1k"`
	InputPricePerMillion      float64                                 `json:"input_price_per_million"`
	CacheWritePricePerMillion float64                                 `json:"cache_write_price_per_million"`
	CacheReadPricePerMillion  float64                                 `json:"cache_read_price_per_million"`
	OutputPricePerMillion     float64                                 `json:"output_price_per_million"`
	InputCostPerMillion       float64                                 `json:"input_cost_per_million"`
	CacheWriteCostPerMillion  float64                                 `json:"cache_write_cost_per_million"`
	CacheReadCostPerMillion   float64                                 `json:"cache_read_cost_per_million"`
	OutputCostPerMillion      float64                                 `json:"output_cost_per_million"`
	BillingUnit               string                                  `json:"billing_unit"`
	UnitPrice                 float64                                 `json:"unit_price"`
	UnitCost                  float64                                 `json:"unit_cost"`
	ContextLength             int                                     `json:"context_length"`
	MaxOutputTokens           int                                     `json:"max_output_tokens"`
	CapabilityTags            []string                                `json:"capability_tags"`
	VisibilityScope           string                                  `json:"visibility_scope"`
	DefaultParams             map[string]any                          `json:"default_params"`
}

type marketplaceModelBatchRequest struct {
	IDs                       []string `json:"ids"`
	Enabled                   *bool    `json:"enabled"`
	InputPricePer1K           *float64 `json:"input_price_per_1k"`
	CacheWritePricePer1K      *float64 `json:"cache_write_price_per_1k"`
	CacheReadPricePer1K       *float64 `json:"cache_read_price_per_1k"`
	OutputPricePer1K          *float64 `json:"output_price_per_1k"`
	InputCostPer1K            *float64 `json:"input_cost_per_1k"`
	CacheWriteCostPer1K       *float64 `json:"cache_write_cost_per_1k"`
	CacheReadCostPer1K        *float64 `json:"cache_read_cost_per_1k"`
	OutputCostPer1K           *float64 `json:"output_cost_per_1k"`
	InputPricePerMillion      *float64 `json:"input_price_per_million"`
	CacheWritePricePerMillion *float64 `json:"cache_write_price_per_million"`
	CacheReadPricePerMillion  *float64 `json:"cache_read_price_per_million"`
	OutputPricePerMillion     *float64 `json:"output_price_per_million"`
	InputCostPerMillion       *float64 `json:"input_cost_per_million"`
	CacheWriteCostPerMillion  *float64 `json:"cache_write_cost_per_million"`
	CacheReadCostPerMillion   *float64 `json:"cache_read_cost_per_million"`
	OutputCostPerMillion      *float64 `json:"output_cost_per_million"`
	UnitPrice                 *float64 `json:"unit_price"`
	UnitCost                  *float64 `json:"unit_cost"`
	BillingUnit               string   `json:"billing_unit"`
	RateGroupID               string   `json:"rate_group_id"`
	VisibilityScope           string   `json:"visibility_scope"`
}

type marketplaceModelExportResponse struct {
	Items []shared.MarketplaceModel `json:"items"`
	Total int                       `json:"total"`
}

type marketplaceChannelImportRequest struct {
	Channels []shared.MarketplaceChannel `json:"channels"`
}

type marketplaceChannelExportResponse struct {
	Items []shared.MarketplaceChannel `json:"items"`
	Total int                         `json:"total"`
}

type marketplaceRequestLogFilter struct {
	UserID     string
	Model      string
	ChannelID  string
	RequestID  string
	ErrorType  string
	Stream     *bool
	StatusCode int
	Limit      int
	Offset     int
}

func parseMarketplaceRequestLogTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", value, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", value, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid time")
}

func boolPtr(v bool) *bool {
	return &v
}

func marketplaceAuditEvent(action, resourceType, resourceID string, detail map[string]any) shared.AuditEvent {
	if detail == nil {
		detail = map[string]any{}
	}
	body, _ := json.Marshal(sanitizeMarketplaceAuditDetail(detail))
	return shared.AuditEvent{Action: strings.TrimSpace(action), ResourceType: strings.TrimSpace(resourceType), ResourceID: strings.TrimSpace(resourceID), DetailJSON: string(body)}
}

func marketplaceChannelAuditDetail(c shared.MarketplaceChannel) map[string]any {
	return map[string]any{
		"name":                c.Name,
		"provider_type":       c.ProviderType,
		"base_url":            c.BaseURL,
		"api_key":             c.APIKey,
		"api_keys":            c.APIKeys,
		"api_key_set":         marketplaceChannelHasConfiguredSecret(c),
		"api_key_mode":        c.APIKeyMode,
		"models":              c.Models,
		"model_options":       c.ModelOptions,
		"model_mapping":       c.ModelMapping,
		"status_code_mapping": c.StatusCodeMapping,
		"param_override":      c.ParamOverride,
		"header_override":     c.HeaderOverride,
		"tags":                c.Tags,
		"enabled":             c.Enabled,
		"health_status":       c.HealthStatus,
		"weight":              c.Weight,
		"priority":            c.Priority,
	}
}

func maskMarketplaceSecret(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) <= 8 {
		return "****"
	}
	prefixLen := 4
	if strings.HasPrefix(value, "cqyd-mkt-") {
		prefixLen = len("cqyd-mkt-")
	}
	if prefixLen > len(value)-4 {
		prefixLen = 4
	}
	return value[:prefixLen] + "****" + value[len(value)-4:]
}

func sanitizeMarketplaceKeyForList(k shared.MarketplaceKey) shared.MarketplaceKey {
	k.KeyPreview = maskMarketplaceSecret(k.KeyValue)
	k.KeyValue = ""
	return k
}

func marketplaceKeyUpdatePayload(existing, submitted shared.MarketplaceKey) shared.MarketplaceKey {
	submitted.ID = existing.ID
	submitted.UserID = existing.UserID
	submitted.KeyValue = existing.KeyValue
	submitted.TokenUsed = existing.TokenUsed
	submitted.MoneyUsed = existing.MoneyUsed
	submitted.LastUsedAt = existing.LastUsedAt
	submitted.LastUsedIP = existing.LastUsedIP
	submitted.CreatedAt = existing.CreatedAt
	if strings.TrimSpace(submitted.Name) == "" {
		submitted.Name = existing.Name
	}
	return submitted
}

func sanitizeMarketplaceKeysForList(items []shared.MarketplaceKey) []shared.MarketplaceKey {
	out := make([]shared.MarketplaceKey, 0, len(items))
	for _, item := range items {
		out = append(out, sanitizeMarketplaceKeyForList(item))
	}
	return out
}

func sanitizeMarketplaceAuditDetail(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, val := range v {
			if isMarketplaceSensitiveField(key) {
				out[key] = "[REDACTED]"
				continue
			}
			out[key] = sanitizeMarketplaceAuditDetail(val)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(v))
		for key, val := range v {
			if isMarketplaceSensitiveField(key) {
				out[key] = "[REDACTED]"
				continue
			}
			out[key] = sanitizeMarketplaceAuditDetail(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, sanitizeMarketplaceAuditDetail(item))
		}
		return out
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, redactMarketplaceSecretPatterns(item))
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, 0, len(v))
		for _, item := range v {
			clean, _ := sanitizeMarketplaceAuditDetail(item).(map[string]any)
			out = append(out, clean)
		}
		return out
	case string:
		return redactMarketplaceSecretPatterns(v)
	default:
		return value
	}
}

var marketplaceSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`(?i)(api[_ -]?key\s*[:=]\s*)[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`(?i)(token\s*[:=]\s*)[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`cqyd-mkt-[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`cqy_svc_[A-Za-z0-9._\-]{8,}`),
}

func redactMarketplaceSecretPatterns(value string) string {
	clean := value
	for _, pattern := range marketplaceSecretPatterns {
		clean = pattern.ReplaceAllStringFunc(clean, func(match string) string {
			lower := strings.ToLower(match)
			for _, prefix := range []string{"bearer ", "api_key:", "api key:", "api-key:", "api_key=", "api key=", "api-key=", "token:", "token="} {
				if strings.HasPrefix(lower, prefix) {
					return match[:len(prefix)] + "[REDACTED]"
				}
			}
			return "[REDACTED]"
		})
	}
	return clean
}

func sanitizeMarketplaceCSVIdentifier(value string) string {
	clean := redactMarketplaceSecretPatterns(strings.TrimSpace(value))
	if clean == "" || clean == "[REDACTED]" {
		return clean
	}
	for _, prefix := range []string{"mktu-", "mktc-", "mktk-", "mktm-", "mktp-", "mktq-"} {
		if strings.HasPrefix(clean, prefix) && len(clean) > len(prefix)+6 {
			return maskMarketplaceSecret(clean)
		}
	}
	return clean
}

func isMarketplaceSensitiveField(field string) bool {
	name := strings.ToLower(strings.TrimSpace(field))
	name = strings.ReplaceAll(name, "-", "_")
	switch name {
	case "api_key", "api_keys", "apikey", "authorization", "auth", "password", "secret", "key", "key_value", "token", "access_token", "refresh_token":
		return true
	}
	return strings.HasSuffix(name, "_api_key") || strings.HasSuffix(name, "_secret") || strings.HasSuffix(name, "_token")
}

type marketplacePlaygroundMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type marketplacePlaygroundRequest struct {
	Model        string                         `json:"model"`
	KeyID        string                         `json:"key_id,omitempty"`
	SystemPrompt string                         `json:"system_prompt"`
	Prompt       string                         `json:"prompt"`
	Messages     []marketplacePlaygroundMessage `json:"messages,omitempty"`
	Temperature  float64                        `json:"temperature"`
	MaxTokens    int                            `json:"max_tokens"`
	Stream       bool                           `json:"stream"`
	ToolTest     bool                           `json:"tool_test"`
}

type marketplaceRechargeOrderCreateRequest struct {
	PlanID        string `json:"plan_id"`
	PaymentMethod string `json:"payment_method"`
}

type marketplacePlaygroundResult struct {
	Model             string  `json:"model"`
	Content           string  `json:"content"`
	ReasoningContent  string  `json:"reasoning_content,omitempty"`
	KeyID             string  `json:"key_id,omitempty"`
	KeyName           string  `json:"key_name,omitempty"`
	RequestID         string  `json:"request_id,omitempty"`
	UpstreamRequestID string  `json:"upstream_request_id,omitempty"`
	ChannelID         string  `json:"channel_id"`
	ProviderID        string  `json:"provider_id"`
	ElapsedMs         int64   `json:"elapsed_ms"`
	PromptTokens      int     `json:"prompt_tokens"`
	CompletionTokens  int     `json:"completion_tokens"`
	TotalTokens       int     `json:"total_tokens"`
	Spend             float64 `json:"spend"`
	TotalCost         float64 `json:"total_cost"`
	TotalRevenue      float64 `json:"total_revenue"`
	Stream            bool    `json:"stream"`
	ToolTest          bool    `json:"tool_test"`
	Raw               any     `json:"raw,omitempty"`
}

type marketplacePlaygroundError struct {
	Message           string `json:"message"`
	ErrorType         string `json:"error_type,omitempty"`
	RequestID         string `json:"request_id,omitempty"`
	UpstreamRequestID string `json:"upstream_request_id,omitempty"`
	RawMessage        string `json:"raw_message,omitempty"`
}

func marketplacePlaygroundErrorResponse(status int, header http.Header, raw []byte) (int, marketplacePlaygroundError) {
	if status == 0 {
		status = http.StatusInternalServerError
	}
	message, errorType := marketplaceGatewayErrorMessage(raw)
	return status, marketplacePlaygroundError{
		Message:           marketplacePlaygroundFriendlyError(status, message, errorType),
		ErrorType:         errorType,
		RequestID:         strings.TrimSpace(header.Get("X-Request-Id")),
		UpstreamRequestID: strings.TrimSpace(header.Get("X-Cqyd-Upstream-Request-Id")),
		RawMessage:        redactMarketplaceSecretPatterns(message),
	}
}

func marketplaceGatewayErrorMessage(raw []byte) (string, string) {
	message := strings.TrimSpace(string(raw))
	errorType := ""
	var payload struct {
		Error any `json:"error"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &payload) == nil {
		switch errValue := payload.Error.(type) {
		case string:
			message = errValue
		case map[string]any:
			if v, ok := errValue["message"].(string); ok && strings.TrimSpace(v) != "" {
				message = v
			}
			if v, ok := errValue["type"].(string); ok {
				errorType = strings.TrimSpace(v)
			}
			if errorType == "" {
				if v, ok := errValue["code"].(string); ok {
					errorType = strings.TrimSpace(v)
				}
			}
		}
	}
	return redactMarketplaceSecretPatterns(message), errorType
}

func marketplacePlaygroundFriendlyError(status int, message, errorType string) string {
	low := strings.ToLower(message + " " + errorType)
	switch {
	case strings.Contains(low, "missing bearer token") || strings.Contains(low, "no bearer token"):
		return "渠道缺少上游密钥，或平台体验密钥没有正确进入网关。请到渠道管理确认已保存密钥，再重新检测。"
	case status == http.StatusUnauthorized || strings.Contains(low, "unauthorized") || strings.Contains(low, "invalid key"):
		return "上游认证失败。请检查渠道 API Key、Base URL 和模型权限。"
	case status == http.StatusForbidden || strings.Contains(low, "forbidden") || strings.Contains(low, "model not allowed"):
		return "上游或平台拒绝访问。通常是密钥无模型权限、用户组不可见或供应商策略限制。"
	case status == http.StatusPaymentRequired || strings.Contains(low, "insufficient balance") || strings.Contains(low, "insufficient_quota"):
		return "账户余额或配额不足。若这是免费模型，请检查模型资产的售价和计费单位配置。"
	case status == http.StatusNotFound || strings.Contains(low, "404") || strings.Contains(low, "page not found") || strings.Contains(low, "model not found"):
		return "模型或上游接口未找到。请确认模型资产已启用，并检查渠道 Base URL、模型映射和上游真实模型名。"
	case status == http.StatusTooManyRequests || strings.Contains(low, "rate limit"):
		return "请求触发限速。请稍后重试，或调整密钥 RPM/TPM 与渠道限流策略。"
	case status >= 500 || strings.Contains(low, "all upstreams failed"):
		return "上游调用失败，平台已记录请求日志。请使用请求 ID 在请求日志中定位最终渠道和上游错误。"
	}
	if strings.TrimSpace(message) != "" {
		return message
	}
	return "模型体验调用失败，请到请求日志中按请求 ID 定位原因。"
}

func buildMarketplacePlaygroundRequestBody(req marketplacePlaygroundRequest) []byte {
	messages := []map[string]any{}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": strings.TrimSpace(req.SystemPrompt)})
	}
	for _, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		switch role {
		case "system":
			if strings.TrimSpace(req.SystemPrompt) != "" {
				continue
			}
		case "assistant", "user", "tool":
		default:
			role = "user"
		}
		messages = append(messages, map[string]any{"role": role, "content": content})
	}
	if len(req.Messages) == 0 {
		messages = append(messages, map[string]any{"role": "user", "content": strings.TrimSpace(req.Prompt)})
	}
	payload := map[string]any{
		"model":       strings.TrimSpace(req.Model),
		"messages":    messages,
		"temperature": req.Temperature,
		"max_tokens":  req.MaxTokens,
		"stream":      req.Stream,
	}
	if req.MaxTokens <= 0 {
		delete(payload, "max_tokens")
	}
	if req.ToolTest {
		payload["tools"] = []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":        "cqyd_ping",
				"description": "返回一次连通性测试结果",
				"parameters":  map[string]any{"type": "object", "properties": map[string]any{"message": map[string]any{"type": "string"}}},
			},
		}}
		payload["tool_choice"] = "auto"
	}
	body, _ := json.Marshal(payload)
	return body
}

func marketplaceAPIKeyPreview(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return key
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func marketplaceChannelAPIKeyStates(c shared.MarketplaceChannel) []shared.MarketplaceChannelAPIKeyState {
	states := make([]shared.MarketplaceChannelAPIKeyState, len(c.APIKeys))
	for i, key := range c.APIKeys {
		states[i] = shared.MarketplaceChannelAPIKeyState{Index: i, Preview: marketplaceAPIKeyPreview(key), Enabled: true}
	}
	for _, state := range c.APIKeyStates {
		if state.Index < 0 || state.Index >= len(states) {
			continue
		}
		if strings.TrimSpace(state.Preview) == "" {
			state.Preview = states[state.Index].Preview
		}
		states[state.Index] = state
	}
	return states
}

func marketplaceChannelWithRecoveredAPIKeys(ch shared.MarketplaceChannel, now time.Time, cooldown time.Duration) shared.MarketplaceChannel {
	if len(ch.APIKeys) == 0 {
		return ch
	}
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	ch.APIKeyStates = marketplaceChannelAPIKeyStates(ch)
	changed := false
	for idx, state := range ch.APIKeyStates {
		if state.Enabled || state.DisabledAt.IsZero() || now.Sub(state.DisabledAt) < cooldown {
			continue
		}
		state.Enabled = true
		state.FailureCount = 0
		state.DisabledReason = ""
		state.DisabledAt = time.Time{}
		ch.APIKeyStates[idx] = state
		changed = true
	}
	if changed {
		refreshMarketplaceChannelAPIKeyInfo(&ch)
	}
	return ch
}

func marketplaceChannelHasAvailableAPIKey(ch shared.MarketplaceChannel) bool {
	if len(ch.APIKeys) == 0 {
		return strings.TrimSpace(ch.APIKey) != ""
	}
	for _, state := range marketplaceChannelAPIKeyStates(ch) {
		if state.Enabled {
			return true
		}
	}
	return false
}

func refreshMarketplaceChannelAPIKeyInfo(c *shared.MarketplaceChannel) {
	c.APIKeyStates = marketplaceChannelAPIKeyStates(*c)
	c.ChannelInfo.IsMultiKey = len(c.APIKeys) > 1
	c.ChannelInfo.MultiKeySize = len(c.APIKeys)
	c.ChannelInfo.MultiKeyMode = c.APIKeyMode
	available := 0
	disabled := 0
	for _, state := range c.APIKeyStates {
		if state.Enabled {
			available++
		} else {
			disabled++
		}
	}
	c.ChannelInfo.MultiKeyStatusList = map[string]int{"available": available, "disabled": disabled}
}

func normalizeMarketplaceChannelPayload(c shared.MarketplaceChannel, create bool) (shared.MarketplaceChannel, error) {
	c.Name = strings.TrimSpace(c.Name)
	c.ProviderType = strings.ToLower(strings.TrimSpace(c.ProviderType))
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.APIKeys = normalizeStringList(c.APIKeys)
	if c.APIKey == "" && len(c.APIKeys) > 0 {
		c.APIKey = c.APIKeys[0]
	}
	c.APIKeySet = c.APIKey != "" || len(c.APIKeys) > 0
	c.APIKeyMode = strings.ToLower(strings.TrimSpace(c.APIKeyMode))
	if c.APIKeyMode != "polling" {
		c.APIKeyMode = "random"
	}
	if c.Name == "" {
		return c, fmt.Errorf("name is required")
	}
	if c.ProviderType == "" {
		c.ProviderType = "openai"
	}
	if c.BaseURL == "" {
		return c, fmt.Errorf("base_url is required")
	}
	if err := validateMarketplaceUpstreamBaseURL(c.BaseURL); err != nil {
		return c, err
	}
	c.Models = normalizeStringList(c.Models)
	c.ModelOptions = normalizeMarketplaceChannelModelOptions(c.Models, c.ModelOptions)
	c.ModelMapping = normalizeStringMap(c.ModelMapping)
	c.StatusCodeMapping = normalizeStatusCodeMapping(c.StatusCodeMapping)
	c.ParamOverride = normalizeParamOverride(c.ParamOverride)
	c.HeaderOverride = normalizeHeaderOverride(c.HeaderOverride)
	c.Tags = normalizeStringList(c.Tags)
	c.Remark = strings.TrimSpace(c.Remark)
	refreshMarketplaceChannelAPIKeyInfo(&c)
	if c.Weight <= 0 {
		c.Weight = 1
	}
	if create {
		c.Enabled = true
		c.HealthStatus = marketplaceChannelStatusUnknown
	}
	status := marketplaceChannelStatus(c.HealthStatus)
	if !c.Enabled {
		if status == marketplaceChannelStatusAuthFailed {
			c.HealthStatus = marketplaceChannelStatusAuthFailed
		} else {
			c = nextMarketplaceChannelManualState(c, false, time.Time{})
		}
	} else if strings.TrimSpace(c.HealthStatus) == "" || status == marketplaceChannelStatusManualDisabled || status == marketplaceChannelStatusAuthFailed {
		c = nextMarketplaceChannelManualState(c, true, time.Time{})
	}
	modelsJSON, _ := json.Marshal(c.Models)
	c.ModelsJSON = string(modelsJSON)
	modelOptionsJSON, _ := json.Marshal(c.ModelOptions)
	c.ModelOptionsJSON = string(modelOptionsJSON)
	mappingJSON, _ := json.Marshal(c.ModelMapping)
	c.ModelMappingJSON = string(mappingJSON)
	statusJSON, _ := json.Marshal(c.StatusCodeMapping)
	c.StatusCodeMappingJSON = string(statusJSON)
	paramJSON, _ := json.Marshal(c.ParamOverride)
	c.ParamOverrideJSON = string(paramJSON)
	headerJSON, _ := json.Marshal(c.HeaderOverride)
	c.HeaderOverrideJSON = string(headerJSON)
	tagsJSON, _ := json.Marshal(c.Tags)
	c.TagsJSON = string(tagsJSON)
	return c, nil
}

func normalizeMarketplaceChannelModelOptions(models []string, options map[string]shared.MarketplaceChannelModelOption) map[string]shared.MarketplaceChannelModelOption {
	out := map[string]shared.MarketplaceChannelModelOption{}
	if len(models) == 0 {
		return out
	}
	for _, name := range models {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		option := options[name]
		input := normalizeMarketplaceModalities(strings.Join(option.InputModalities, ","))
		output := normalizeMarketplaceModalities(strings.Join(option.OutputModalities, ","))
		if len(option.InputModalities) == 0 && len(option.OutputModalities) == 0 && strings.TrimSpace(option.Type) == "" {
			input, output = inferMarketplaceModelModalitiesFromName(name)
		}
		out[name] = shared.MarketplaceChannelModelOption{
			Type:             normalizeMarketplaceModalType(option.Type, input, output),
			InputModalities:  input,
			OutputModalities: output,
		}
	}
	return out
}

const (
	marketplaceChannelStatusUnknown        = "unknown"
	marketplaceChannelStatusEnabled        = "enabled"
	marketplaceChannelStatusHealthy        = "healthy"
	marketplaceChannelStatusError          = "error"
	marketplaceChannelStatusAuthFailed     = "auto_disabled"
	marketplaceChannelStatusManualDisabled = "manually_disabled"
	marketplaceChannelStatusCircuitOpen    = "circuit_open"
	marketplaceChannelStatusDegraded       = "degraded"
)

func marketplaceChannelStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case marketplaceChannelStatusEnabled, marketplaceChannelStatusHealthy, marketplaceChannelStatusError, marketplaceChannelStatusAuthFailed, marketplaceChannelStatusManualDisabled, marketplaceChannelStatusCircuitOpen, marketplaceChannelStatusDegraded:
		return status
	case "ok", "ready":
		return marketplaceChannelStatusHealthy
	case "disabled", "manual_disabled":
		return marketplaceChannelStatusManualDisabled
	case "auth_failed", "authentication_failed", "auto-disabled":
		return marketplaceChannelStatusAuthFailed
	case "warn", "warning":
		return marketplaceChannelStatusDegraded
	default:
		return marketplaceChannelStatusUnknown
	}
}

func marketplaceChannelIsManualDisabled(ch shared.MarketplaceChannel) bool {
	return marketplaceChannelStatus(ch.HealthStatus) == marketplaceChannelStatusManualDisabled
}

func marketplaceChannelFailureThreshold(settings shared.MarketplaceSystemSettings) int {
	settings = normalizeMarketplaceSystemSettings(settings)
	threshold := settings.GlobalRetryCount + 1
	if threshold < 1 {
		return 1
	}
	return threshold
}

func marketplaceChannelCooldown(settings shared.MarketplaceSystemSettings) time.Duration {
	settings = normalizeMarketplaceSystemSettings(settings)
	if settings.ChannelCooldownSecs <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(settings.ChannelCooldownSecs) * time.Second
}

func nextMarketplaceChannelManualState(ch shared.MarketplaceChannel, enabled bool, now time.Time) shared.MarketplaceChannel {
	ch.Enabled = enabled
	ch.ConsecutiveFailures = 0
	ch.CircuitOpenUntil = time.Time{}
	ch.LastError = ""
	if !now.IsZero() {
		ch.LastHealthCheck = now
	}
	if enabled {
		ch.HealthStatus = marketplaceChannelStatusUnknown
	} else {
		ch.HealthStatus = marketplaceChannelStatusManualDisabled
	}
	return ch
}

func normalizeStringList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func stringSliceContains(values []string, target string) bool {
	return stringSliceContainsFold(values, target)
}

func stringSliceContainsFold(values []string, target string) bool {
	target = strings.ToLower(strings.TrimSpace(target))
	for _, value := range values {
		if strings.ToLower(strings.TrimSpace(value)) == target {
			return true
		}
	}
	return false
}

func appendUniqueString(values []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" || stringSliceContains(values, value) {
		return values
	}
	return append(values, value)
}

func normalizeStringMap(values map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(value)
		if k == "" || v == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func normalizeStatusCodeMapping(values map[string]int) map[string]int {
	out := map[string]int{}
	for key, value := range values {
		k := strings.TrimSpace(key)
		if k == "" || value < 100 || value > 599 {
			continue
		}
		out[k] = value
	}
	return out
}

func normalizeParamOverride(values map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range values {
		k := strings.TrimSpace(key)
		if k == "" || strings.EqualFold(k, "stream") || isMarketplaceSensitiveField(k) || value == nil {
			continue
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			continue
		}
		out[k] = sanitizeMarketplaceAuditDetail(value)
	}
	return out
}

func normalizeHeaderOverride(values map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(value)
		if k == "" || v == "" || strings.EqualFold(k, "authorization") || strings.EqualFold(k, "x-api-key") {
			continue
		}
		out[k] = v
	}
	return out
}

func normalizeMarketplaceModelPayload(m shared.MarketplaceModel, create bool) (shared.MarketplaceModel, error) {
	m.Name = strings.TrimSpace(m.Name)
	m.DisplayName = strings.TrimSpace(m.DisplayName)
	m.ProviderID = strings.TrimSpace(m.ProviderID)
	m.RateGroupID = strings.TrimSpace(m.RateGroupID)
	m.UpstreamModelName = strings.TrimSpace(m.UpstreamModelName)
	m.Type = strings.TrimSpace(m.Type)
	m.CapabilityTags = normalizeStringList(m.CapabilityTags)
	inputModalities := normalizeMarketplaceModalities(strings.Join(m.InputModalities, ","))
	outputModalities := normalizeMarketplaceModalities(strings.Join(m.OutputModalities, ","))
	if len(m.InputModalities) == 0 && len(m.OutputModalities) == 0 {
		inputModalities, outputModalities = inferMarketplaceModelModalitiesFromName(firstNonEmpty(m.Name, m.DisplayName, m.UpstreamModelName))
	}
	m.InputModalities = inputModalities
	m.OutputModalities = outputModalities
	m.CapabilityTags = marketplaceCapabilityTagsWithModalities(m.CapabilityTags, m.InputModalities, m.OutputModalities)
	m.VisibilityScope = normalizeMarketplaceModelVisibility(m.VisibilityScope)
	m.DefaultParams = normalizeMarketplaceModelDefaultParams(m.DefaultParams)
	if m.Name == "" {
		return m, fmt.Errorf("name is required")
	}
	if m.DisplayName == "" {
		m.DisplayName = m.Name
	}
	if m.UpstreamModelName == "" {
		m.UpstreamModelName = m.Name
	}
	if m.Type == "" {
		m.Type = normalizeMarketplaceModalType("", m.InputModalities, m.OutputModalities)
	}
	m.BillingUnit = normalizeMarketplaceBillingUnit(m.Type, m.BillingUnit)
	m.Aliases = normalizeStringList(m.Aliases)
	if stringSliceContains(m.InputModalities, "image") {
		m.SupportsVision = true
	}
	if stringSliceContains(m.OutputModalities, "text") {
		m.SupportsStream = true
	}
	if m.DefaultParams == nil {
		m.DefaultParams = map[string]any{}
	}
	if create {
		if len(m.OutputModalities) == 0 || stringSliceContains(m.OutputModalities, "text") {
			m.SupportsStream = true
		}
		m.Enabled = true
	}
	return m, nil
}

func marketplacePerMillionToPer1K(value float64) float64 {
	return value / 1000.0
}

func marketplaceRawFloat(raw map[string]json.RawMessage, key string) (float64, bool, error) {
	value, ok := raw[key]
	if !ok {
		return 0, false, nil
	}
	var out float64
	if err := json.Unmarshal(value, &out); err != nil {
		return 0, true, fmt.Errorf("%s must be number", key)
	}
	return out, true, nil
}

func applyMarketplaceModelPerMillionRaw(m *shared.MarketplaceModel, raw map[string]json.RawMessage) error {
	if value, ok, err := marketplaceRawFloat(raw, "input_price_per_million"); err != nil {
		return err
	} else if ok {
		m.InputPricePer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "cache_write_price_per_million"); err != nil {
		return err
	} else if ok {
		m.CacheWritePricePer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "cache_read_price_per_million"); err != nil {
		return err
	} else if ok {
		m.CacheReadPricePer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "output_price_per_million"); err != nil {
		return err
	} else if ok {
		m.OutputPricePer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "input_cost_per_million"); err != nil {
		return err
	} else if ok {
		m.InputCostPer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "cache_write_cost_per_million"); err != nil {
		return err
	} else if ok {
		m.CacheWriteCostPer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "cache_read_cost_per_million"); err != nil {
		return err
	} else if ok {
		m.CacheReadCostPer1K = marketplacePerMillionToPer1K(value)
	}
	if value, ok, err := marketplaceRawFloat(raw, "output_cost_per_million"); err != nil {
		return err
	} else if ok {
		m.OutputCostPer1K = marketplacePerMillionToPer1K(value)
	}
	return nil
}

func normalizeMarketplaceModelVisibility(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "public", "all":
		return "public"
	case "private", "owner":
		return "private"
	case "group", "groups", "tenant", "workspace", "project":
		return "group"
	default:
		return "public"
	}
}

func normalizeMarketplaceModelDefaultParams(values map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range values {
		k := strings.TrimSpace(key)
		if k == "" || strings.EqualFold(k, "stream") || strings.EqualFold(k, "model") || strings.EqualFold(k, "messages") || strings.EqualFold(k, "input") {
			continue
		}
		out[k] = sanitizeMarketplaceAuditDetail(value)
	}
	return out
}

func validateMarketplaceModelIdentity(existing []shared.MarketplaceModel, candidate shared.MarketplaceModel) error {
	candidateID := strings.TrimSpace(candidate.ID)
	candidateNames := marketplaceModelIdentityNames(candidate)
	for _, item := range existing {
		if candidateID != "" && strings.EqualFold(strings.TrimSpace(item.ID), candidateID) {
			continue
		}
		for value, field := range candidateNames {
			if value == "" {
				continue
			}
			if conflictField := marketplaceModelIdentityConflictField(item, value); conflictField != "" {
				return fmt.Errorf("model %s %q conflicts with existing model %q %s", field, value, item.Name, conflictField)
			}
		}
	}
	return nil
}

func marketplaceModelIdentityNames(model shared.MarketplaceModel) map[string]string {
	out := map[string]string{}
	add := func(value, field string) {
		key := strings.ToLower(strings.TrimSpace(value))
		if key != "" {
			out[key] = field
		}
	}
	add(model.Name, "name")
	add(model.DisplayName, "display_name")
	for _, alias := range model.Aliases {
		add(alias, "alias")
	}
	return out
}

func marketplaceModelIdentityConflictField(model shared.MarketplaceModel, value string) string {
	key := strings.ToLower(strings.TrimSpace(value))
	if key == "" {
		return ""
	}
	if strings.ToLower(strings.TrimSpace(model.Name)) == key {
		return "name"
	}
	if strings.ToLower(strings.TrimSpace(model.DisplayName)) == key {
		return "display_name"
	}
	for _, alias := range model.Aliases {
		if strings.ToLower(strings.TrimSpace(alias)) == key {
			return "alias"
		}
	}
	return ""
}

func decodeMarketplaceModelCreateRequest(r *http.Request) (shared.MarketplaceModel, error) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return shared.MarketplaceModel{}, err
	}
	body, _ := json.Marshal(raw)
	var m shared.MarketplaceModel
	if err := json.Unmarshal(body, &m); err != nil {
		return shared.MarketplaceModel{}, err
	}
	if err := applyMarketplaceModelPerMillionRaw(&m, raw); err != nil {
		return m, err
	}
	m, err := normalizeMarketplaceModelPayload(m, true)
	if err != nil {
		return m, err
	}
	if rawEnabled, ok := raw["enabled"]; ok {
		var enabled bool
		if err := json.Unmarshal(rawEnabled, &enabled); err != nil {
			return m, fmt.Errorf("enabled must be boolean")
		}
		m.Enabled = enabled
	}
	if rawStream, ok := raw["supports_stream"]; ok {
		var stream bool
		if err := json.Unmarshal(rawStream, &stream); err != nil {
			return m, fmt.Errorf("supports_stream must be boolean")
		}
		m.SupportsStream = stream
	}
	return m, nil
}

func buildMarketplaceModelsForImport(req marketplaceModelImportRequest) []shared.MarketplaceModel {
	names := normalizeStringList(req.Models)
	for public, upstream := range req.ModelMappings {
		public = strings.TrimSpace(public)
		upstream = strings.TrimSpace(upstream)
		if public != "" && upstream != "" && !stringSliceContainsFold(names, public) {
			names = append(names, public)
		}
	}
	out := make([]shared.MarketplaceModel, 0, len(names))
	inputPrice := firstPositiveFloat(req.InputPricePer1K, marketplacePerMillionToPer1K(req.InputPricePerMillion))
	cacheWritePrice := firstPositiveFloat(req.CacheWritePricePer1K, marketplacePerMillionToPer1K(req.CacheWritePricePerMillion))
	cacheReadPrice := firstPositiveFloat(req.CacheReadPricePer1K, marketplacePerMillionToPer1K(req.CacheReadPricePerMillion))
	outputPrice := firstPositiveFloat(req.OutputPricePer1K, marketplacePerMillionToPer1K(req.OutputPricePerMillion))
	inputCost := firstPositiveFloat(req.InputCostPer1K, marketplacePerMillionToPer1K(req.InputCostPerMillion))
	cacheWriteCost := firstPositiveFloat(req.CacheWriteCostPer1K, marketplacePerMillionToPer1K(req.CacheWriteCostPerMillion))
	cacheReadCost := firstPositiveFloat(req.CacheReadCostPer1K, marketplacePerMillionToPer1K(req.CacheReadCostPerMillion))
	outputCost := firstPositiveFloat(req.OutputCostPer1K, marketplacePerMillionToPer1K(req.OutputCostPerMillion))
	for _, name := range names {
		option := req.ModelOptions[name]
		upstream := firstNonEmpty(option.UpstreamModel, req.ModelMappings[name], name)
		for public, mapped := range req.ModelMappings {
			if strings.EqualFold(strings.TrimSpace(public), name) && strings.TrimSpace(mapped) != "" {
				upstream = strings.TrimSpace(mapped)
				break
			}
		}
		inputModalities := normalizeMarketplaceModalities(firstNonEmpty(strings.Join(option.InputModalities, ","), strings.Join(req.InputModalities, ","), "text"))
		outputModalities := normalizeMarketplaceModalities(firstNonEmpty(strings.Join(option.OutputModalities, ","), strings.Join(req.OutputModalities, ","), "text"))
		modelType := normalizeMarketplaceModalType(firstNonEmpty(option.Type, req.Type), inputModalities, outputModalities)
		capabilityTags := marketplaceCapabilityTagsWithModalities(req.CapabilityTags, inputModalities, outputModalities)
		out = append(out, shared.MarketplaceModel{
			Name:                 name,
			DisplayName:          firstNonEmpty(option.DisplayName, name),
			ProviderID:           strings.TrimSpace(req.ProviderID),
			RateGroupID:          strings.TrimSpace(req.RateGroupID),
			UpstreamModelName:    upstream,
			CapabilityTags:       capabilityTags,
			InputModalities:      inputModalities,
			OutputModalities:     outputModalities,
			VisibilityScope:      normalizeMarketplaceModelVisibility(req.VisibilityScope),
			DefaultParams:        normalizeMarketplaceModelDefaultParams(req.DefaultParams),
			Type:                 modelType,
			ContextLength:        req.ContextLength,
			MaxOutputTokens:      req.MaxOutputTokens,
			SupportsVision:       stringSliceContains(inputModalities, "image"),
			SupportsStream:       stringSliceContains(outputModalities, "text"),
			InputPricePer1K:      inputPrice,
			CacheWritePricePer1K: cacheWritePrice,
			CacheReadPricePer1K:  cacheReadPrice,
			OutputPricePer1K:     outputPrice,
			InputCostPer1K:       inputCost,
			CacheWriteCostPer1K:  cacheWriteCost,
			CacheReadCostPer1K:   cacheReadCost,
			OutputCostPer1K:      outputCost,
			BillingUnit:          normalizeMarketplaceBillingUnit(modelType, req.BillingUnit),
			UnitPrice:            req.UnitPrice,
			UnitCost:             req.UnitCost,
			Enabled:              true,
		})
	}
	return out
}

func normalizeMarketplaceModalities(raw string) []string {
	allowed := map[string]bool{"text": true, "image": true, "audio": true, "video": true, "embedding": true, "rerank": true, "json": true}
	out := []string{}
	for _, item := range normalizeStringList(strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '|' || r == '/' || r == ' ' })) {
		item = strings.ToLower(strings.TrimSpace(item))
		switch item {
		case "txt", "chat", "llm":
			item = "text"
		case "vision":
			item = "image"
		}
		if allowed[item] && !stringSliceContains(out, item) {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		out = []string{"text"}
	}
	return out
}

func inferMarketplaceModelModalitiesFromName(name string) ([]string, []string) {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(n, "rerank") || strings.Contains(n, "reranker") || strings.Contains(n, "ranker"):
		return []string{"text"}, []string{"rerank"}
	case strings.Contains(n, "embed") || strings.Contains(n, "embedding") || strings.Contains(n, "bge") || strings.Contains(n, "gte"):
		return []string{"text"}, []string{"embedding"}
	case strings.Contains(n, "tts") || strings.Contains(n, "speech") || strings.Contains(n, "voice"):
		return []string{"text"}, []string{"audio"}
	case strings.Contains(n, "whisper") || strings.Contains(n, "asr") || strings.Contains(n, "transcribe"):
		return []string{"audio"}, []string{"text"}
	case strings.Contains(n, "audio") && (strings.Contains(n, "gpt-4o") || strings.Contains(n, "omni")):
		return []string{"text", "image", "audio"}, []string{"text", "audio"}
	case strings.Contains(n, "gemini"):
		return []string{"text", "image", "audio", "video"}, []string{"text"}
	case strings.Contains(n, "claude-3") || strings.Contains(n, "claude-4") || strings.Contains(n, "sonnet") || strings.Contains(n, "haiku") || strings.Contains(n, "opus"):
		return []string{"text", "image"}, []string{"text"}
	case strings.Contains(n, "gpt-image") || strings.Contains(n, "image-generation") || strings.Contains(n, "imagen"):
		return []string{"text", "image"}, []string{"image"}
	case strings.Contains(n, "vision") || strings.Contains(n, "vl") || strings.Contains(n, "glm-4v") || strings.Contains(n, "gpt-4o") || strings.Contains(n, "ocr") || strings.Contains(n, "image"):
		return []string{"text", "image"}, []string{"text"}
	default:
		return []string{"text"}, []string{"text"}
	}
}

func normalizeMarketplaceModalType(explicit string, inputModalities, outputModalities []string) string {
	if value := strings.TrimSpace(explicit); value != "" {
		return value
	}
	switch {
	case stringSliceContains(outputModalities, "embedding") || stringSliceContains(inputModalities, "embedding"):
		return "embedding"
	case stringSliceContains(outputModalities, "rerank") || stringSliceContains(inputModalities, "rerank"):
		return "rerank"
	case stringSliceContains(outputModalities, "image"):
		return "image"
	case stringSliceContains(inputModalities, "audio") || stringSliceContains(outputModalities, "audio"):
		return "audio"
	case stringSliceContains(inputModalities, "image") || stringSliceContains(inputModalities, "video"):
		return "vision"
	default:
		return "LLM"
	}
}

func marketplaceCapabilityTagsWithModalities(base []string, inputModalities, outputModalities []string) []string {
	out := normalizeStringList(base)
	for _, item := range inputModalities {
		out = appendUniqueString(out, "input:"+item)
	}
	for _, item := range outputModalities {
		out = appendUniqueString(out, "output:"+item)
	}
	return out
}

func firstPositiveFloat(values ...float64) float64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func marketplaceModelBatchPatch(req marketplaceModelBatchRequest) shared.MarketplaceModelBatchUpdate {
	patch := shared.MarketplaceModelBatchUpdate{
		Enabled:              req.Enabled,
		InputPricePer1K:      req.InputPricePer1K,
		CacheWritePricePer1K: req.CacheWritePricePer1K,
		CacheReadPricePer1K:  req.CacheReadPricePer1K,
		OutputPricePer1K:     req.OutputPricePer1K,
		InputCostPer1K:       req.InputCostPer1K,
		CacheWriteCostPer1K:  req.CacheWriteCostPer1K,
		CacheReadCostPer1K:   req.CacheReadCostPer1K,
		OutputCostPer1K:      req.OutputCostPer1K,
		UnitPrice:            req.UnitPrice,
		UnitCost:             req.UnitCost,
		RateGroupID:          strings.TrimSpace(req.RateGroupID),
	}
	if req.InputPricePerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.InputPricePerMillion)
		patch.InputPricePer1K = &value
	}
	if req.CacheWritePricePerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.CacheWritePricePerMillion)
		patch.CacheWritePricePer1K = &value
	}
	if req.CacheReadPricePerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.CacheReadPricePerMillion)
		patch.CacheReadPricePer1K = &value
	}
	if req.OutputPricePerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.OutputPricePerMillion)
		patch.OutputPricePer1K = &value
	}
	if req.InputCostPerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.InputCostPerMillion)
		patch.InputCostPer1K = &value
	}
	if req.CacheWriteCostPerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.CacheWriteCostPerMillion)
		patch.CacheWriteCostPer1K = &value
	}
	if req.CacheReadCostPerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.CacheReadCostPerMillion)
		patch.CacheReadCostPer1K = &value
	}
	if req.OutputCostPerMillion != nil {
		value := marketplacePerMillionToPer1K(*req.OutputCostPerMillion)
		patch.OutputCostPer1K = &value
	}
	if strings.TrimSpace(req.BillingUnit) != "" {
		patch.BillingUnit = normalizeMarketplaceBillingUnit("", req.BillingUnit)
	}
	if strings.TrimSpace(req.VisibilityScope) != "" {
		patch.VisibilityScope = normalizeMarketplaceModelVisibility(req.VisibilityScope)
	}
	return patch
}

func marketplaceModelExportPayload(items []shared.MarketplaceModel, ids []string) marketplaceModelExportResponse {
	want := normalizeMarketplaceIDSet(ids)
	out := make([]shared.MarketplaceModel, 0, len(items))
	for _, item := range items {
		if len(want) > 0 && !want[item.ID] && !want[item.Name] {
			continue
		}
		item.ID = ""
		item.ProviderID = ""
		item.RateGroupID = ""
		item.Provider = ""
		item.RateGroup = ""
		item.CreatedAt = ""
		item.UpdatedAt = ""
		item.AliasesJSON = ""
		item.CapabilityTagsJSON = ""
		item.DefaultParamsJSON = ""
		out = append(out, item)
	}
	return marketplaceModelExportResponse{Items: out, Total: len(out)}
}

func buildMarketplaceModelsFromChannelSync(ch shared.MarketplaceChannel, names []string) []shared.MarketplaceModel {
	names = normalizeStringList(names)
	providerType := strings.ToLower(strings.TrimSpace(ch.ProviderType))
	if providerType == "" {
		providerType = "openai"
	}
	baseTags := normalizeStringList([]string{"api", providerType})
	out := make([]shared.MarketplaceModel, 0, len(names))
	channelOptions := normalizeMarketplaceChannelModelOptions(names, ch.ModelOptions)
	for _, name := range names {
		option := channelOptions[name]
		inputModalities := normalizeMarketplaceModalities(strings.Join(option.InputModalities, ","))
		outputModalities := normalizeMarketplaceModalities(strings.Join(option.OutputModalities, ","))
		modelType := normalizeMarketplaceModalType(option.Type, inputModalities, outputModalities)
		tags := marketplaceCapabilityTagsWithModalities(baseTags, inputModalities, outputModalities)
		if stringSliceContains(outputModalities, "text") {
			tags = appendUniqueString(tags, "chat")
			tags = appendUniqueString(tags, "stream")
		}
		out = append(out, shared.MarketplaceModel{
			Name:              name,
			DisplayName:       name,
			UpstreamModelName: name,
			CapabilityTags:    tags,
			InputModalities:   inputModalities,
			OutputModalities:  outputModalities,
			VisibilityScope:   "public",
			Type:              modelType,
			SupportsVision:    stringSliceContains(inputModalities, "image"),
			SupportsStream:    stringSliceContains(outputModalities, "text"),
			BillingUnit:       normalizeMarketplaceBillingUnit(modelType, ""),
			Enabled:           true,
		})
	}
	return out
}

func normalizeMarketplaceIDSet(ids []string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			out[id] = true
		}
	}
	return out
}

func buildMarketplaceChannelsForImport(req marketplaceChannelImportRequest) ([]shared.MarketplaceChannel, error) {
	out := make([]shared.MarketplaceChannel, 0, len(req.Channels))
	for _, ch := range req.Channels {
		ch.ID = ""
		ch.HealthStatus = ""
		ch.ConsecutiveFailures = 0
		ch.CircuitOpenUntil = time.Time{}
		ch.LastError = ""
		ch.LastHealthCheck = time.Time{}
		ch.LastLatencyMs = 0
		ch.SuccessCount = 0
		ch.FailureCount = 0
		ch.SuccessRate = 0
		ch.FailureRate = 0
		ch.LastBalance = 0
		ch.LastBalanceCheckedAt = time.Time{}
		ch.CreatedAt = time.Time{}
		ch.UpdatedAt = time.Time{}
		normalized, err := normalizeMarketplaceChannelPayload(ch, true)
		if err != nil {
			return out, err
		}
		out = append(out, normalized)
	}
	return out, nil
}

func marketplaceChannelExportPayload(items []shared.MarketplaceChannel, ids []string) marketplaceChannelExportResponse {
	want := normalizeMarketplaceIDSet(ids)
	out := make([]shared.MarketplaceChannel, 0, len(items))
	for _, item := range items {
		if len(want) > 0 && !want[item.ID] && !want[item.Name] {
			continue
		}
		item.ID = ""
		item.APIKey = ""
		item.APIKeys = nil
		item.APIKeyStates = nil
		item.APIKeySet = marketplaceChannelHasConfiguredSecret(item)
		item.ModelsJSON = ""
		item.ModelMappingJSON = ""
		item.StatusCodeMappingJSON = ""
		item.ParamOverrideJSON = ""
		item.HeaderOverrideJSON = ""
		item.TagsJSON = ""
		item.ChannelInfo = shared.MarketplaceChannelInfo{}
		item.HealthStatus = ""
		item.ConsecutiveFailures = 0
		item.CircuitOpenUntil = time.Time{}
		item.LastError = ""
		item.LastHealthCheck = time.Time{}
		item.LastLatencyMs = 0
		item.SuccessCount = 0
		item.FailureCount = 0
		item.SuccessRate = 0
		item.FailureRate = 0
		item.LastBalance = 0
		item.LastBalanceCheckedAt = time.Time{}
		item.CreatedAt = time.Time{}
		item.UpdatedAt = time.Time{}
		out = append(out, item)
	}
	return marketplaceChannelExportResponse{Items: out, Total: len(out)}
}

func marketplaceChannelHasConfiguredSecret(ch shared.MarketplaceChannel) bool {
	return strings.TrimSpace(ch.APIKey) != "" || len(ch.APIKeys) > 0 || ch.APIKeySet
}

func buildMarketplaceModelsFetchRequest(providerType, baseURL, apiKey string) (*http.Request, error) {
	return marketplaceAdapterForProvider(providerType).BuildModelsFetchRequest(baseURL, apiKey)
}

func buildMarketplaceChannelCheckRequest(ch shared.MarketplaceChannel) (*http.Request, error) {
	return buildMarketplaceModelsFetchRequest(ch.ProviderType, ch.BaseURL, marketplaceChannelAPIKey(ch))
}

func marketplaceModelsEndpoint(baseURL string) string {
	return appendMarketplacePath(strings.TrimRight(strings.TrimSpace(baseURL), "/"), "/v1/models")
}

func appendMarketplacePath(base, suffix string) string {
	if strings.HasSuffix(base, suffix) {
		return base
	}
	parts := strings.Split(strings.Trim(suffix, "/"), "/")
	if len(parts) > 1 && strings.HasSuffix(base, "/"+parts[0]) {
		return base + "/" + strings.Join(parts[1:], "/")
	}
	return base + suffix
}

func parseMarketplaceFetchedModels(providerType string, body io.Reader) ([]string, error) {
	return marketplaceAdapterForProvider(providerType).ParseModelsResponse(body)
}

func defaultMarketplaceModelsForProvider(providerType string) []string {
	return marketplaceAdapterForProvider(providerType).DefaultModels()
}

type marketplaceModelMappingResolution struct {
	RequestedModel string `json:"requested_model"`
	InternalModel  string `json:"internal_model"`
	DisplayModel   string `json:"display_model"`
	UpstreamModel  string `json:"upstream_model"`
	ChannelID      string `json:"channel_id"`
	ChannelName    string `json:"channel_name"`
	ProviderType   string `json:"provider_type"`
	MatchSource    string `json:"match_source"`
	UpstreamSource string `json:"upstream_source"`
}

type marketplaceRelayCandidate struct {
	BaseURL        string
	APIKey         string
	APIKeyIndex    int
	StatusMap      map[string]int
	ParamOverride  map[string]any
	HeaderOverride map[string]string
	ChannelID      string
	ProviderID     string
	Mapping        map[string]string
	Channel        shared.MarketplaceChannel
	ProviderType   string
	RouteReason    string
}

func marketplaceRelayCandidates(resolved marketplaceModelMappingResolution, requestedModel string, channels []shared.MarketplaceChannel, model shared.MarketplaceModel, provider shared.MarketplaceProvider, providerOK bool, group shared.MarketplaceUserGroup) []marketplaceRelayCandidate {
	out := make([]marketplaceRelayCandidate, 0, len(channels)+1)
	for _, ch := range channels {
		if !marketplaceChannelServesModel(ch, resolved.InternalModel, requestedModel) {
			continue
		}
		if err := marketplaceUserGroupAllows(group, resolved, ch.ID); err != nil {
			continue
		}
		if ch.ModelMapping == nil {
			ch.ModelMapping = map[string]string{}
		}
		apiKey, apiKeyIndex := marketplaceChannelAPIKeySelection(ch)
		out = append(out, marketplaceRelayCandidate{
			BaseURL:        strings.TrimRight(ch.BaseURL, "/"),
			APIKey:         apiKey,
			APIKeyIndex:    apiKeyIndex,
			StatusMap:      ch.StatusCodeMapping,
			ParamOverride:  ch.ParamOverride,
			HeaderOverride: ch.HeaderOverride,
			ChannelID:      ch.ID,
			ProviderID:     strings.TrimSpace(model.ProviderID),
			Mapping:        ch.ModelMapping,
			Channel:        ch,
			ProviderType:   ch.ProviderType,
			RouteReason:    "channel",
		})
	}
	if providerOK && provider.Enabled && strings.TrimSpace(provider.BaseURL) != "" && marketplaceUserGroupAllowsProviderFallback(group) {
		out = append(out, marketplaceRelayCandidate{
			BaseURL:      strings.TrimRight(provider.BaseURL, "/"),
			APIKey:       provider.APIKey,
			APIKeyIndex:  -1,
			ProviderID:   provider.ID,
			ProviderType: provider.Type,
			RouteReason:  "provider_fallback",
		})
	}
	return out
}

func marketplaceCandidateUpstreamModel(candidate marketplaceRelayCandidate, resolved marketplaceModelMappingResolution, requestedModel string) string {
	upstream := resolved.UpstreamModel
	if mapped, ok := resolveMarketplaceModelMappingChain(resolved.InternalModel, candidate.Mapping); ok && !strings.EqualFold(mapped, resolved.InternalModel) {
		upstream = mapped
	}
	if mapped, ok := resolveMarketplaceModelMappingChain(requestedModel, candidate.Mapping); ok && !strings.EqualFold(mapped, requestedModel) {
		upstream = mapped
	}
	return upstream
}

func resolveMarketplaceModelMappingChain(model string, mapping map[string]string) (string, bool) {
	model = strings.TrimSpace(model)
	if model == "" || len(mapping) == 0 {
		return model, true
	}
	current := model
	visited := map[string]struct{}{strings.ToLower(current): {}}
	for {
		next := ""
		for key, value := range mapping {
			if strings.EqualFold(strings.TrimSpace(key), current) {
				next = strings.TrimSpace(value)
				break
			}
		}
		if next == "" {
			return current, true
		}
		nextKey := strings.ToLower(next)
		if _, ok := visited[nextKey]; ok {
			if strings.EqualFold(next, current) {
				return current, true
			}
			return model, false
		}
		visited[nextKey] = struct{}{}
		current = next
	}
}

func resolveMarketplaceModelMapping(requested string, models []shared.MarketplaceModel, channels []shared.MarketplaceChannel, preferredChannelID string) (marketplaceModelMappingResolution, bool) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return marketplaceModelMappingResolution{}, false
	}
	var matched shared.MarketplaceModel
	matchSource := ""
	for _, model := range models {
		if strings.EqualFold(requested, strings.TrimSpace(model.Name)) {
			matched = model
			matchSource = "internal_name"
			break
		}
	}
	if matchSource == "" {
		for _, model := range models {
			if strings.TrimSpace(model.DisplayName) != "" && strings.EqualFold(requested, strings.TrimSpace(model.DisplayName)) {
				matched = model
				matchSource = "display_name"
				break
			}
		}
	}
	if matchSource == "" {
		for _, model := range models {
			for _, alias := range model.Aliases {
				if strings.EqualFold(requested, strings.TrimSpace(alias)) {
					matched = model
					matchSource = "alias"
					break
				}
			}
			if matchSource != "" {
				break
			}
		}
	}
	if matchSource == "" {
		return marketplaceModelMappingResolution{}, false
	}
	internal := strings.TrimSpace(matched.Name)
	var selected shared.MarketplaceChannel
	for _, ch := range channels {
		if strings.TrimSpace(preferredChannelID) != "" && ch.ID != preferredChannelID {
			continue
		}
		if marketplaceChannelServesModel(ch, internal, requested) {
			selected = ch
			break
		}
	}
	if selected.ID == "" && strings.TrimSpace(preferredChannelID) != "" {
		for _, ch := range channels {
			if marketplaceChannelServesModel(ch, internal, requested) {
				selected = ch
				break
			}
		}
	}
	upstream := internal
	upstreamSource := "internal_name"
	if strings.TrimSpace(matched.UpstreamModelName) != "" {
		upstream = strings.TrimSpace(matched.UpstreamModelName)
		upstreamSource = "model_upstream"
	}
	if selected.ModelMapping != nil {
		if mapped, ok := resolveMarketplaceModelMappingChain(internal, selected.ModelMapping); ok && !strings.EqualFold(mapped, internal) {
			upstream = mapped
			upstreamSource = "channel_mapping"
		}
		if mapped, ok := resolveMarketplaceModelMappingChain(requested, selected.ModelMapping); ok && !strings.EqualFold(mapped, requested) {
			upstream = mapped
			upstreamSource = "channel_mapping"
		}
		if mapped, ok := resolveMarketplaceModelMappingChain(matched.DisplayName, selected.ModelMapping); ok && strings.TrimSpace(matched.DisplayName) != "" && !strings.EqualFold(mapped, matched.DisplayName) {
			upstream = mapped
			upstreamSource = "channel_mapping"
		}
	}
	return marketplaceModelMappingResolution{
		RequestedModel: requested,
		InternalModel:  internal,
		DisplayModel:   firstNonEmpty(matched.DisplayName, internal),
		UpstreamModel:  upstream,
		ChannelID:      selected.ID,
		ChannelName:    selected.Name,
		ProviderType:   selected.ProviderType,
		MatchSource:    matchSource,
		UpstreamSource: upstreamSource,
	}, true
}

func marketplaceChannelServesModel(ch shared.MarketplaceChannel, internalModel, requestedModel string) bool {
	if len(ch.Models) == 0 {
		return false
	}
	candidates := []string{internalModel, requestedModel}
	for _, model := range ch.Models {
		for _, candidate := range candidates {
			if strings.EqualFold(strings.TrimSpace(model), strings.TrimSpace(candidate)) {
				return true
			}
		}
	}
	return false
}

func marketplaceModelAllowedByKey(allowlist []string, resolved marketplaceModelMappingResolution) bool {
	if len(allowlist) == 0 {
		return true
	}
	candidates := []string{resolved.RequestedModel, resolved.InternalModel, resolved.DisplayModel, resolved.UpstreamModel}
	for _, allowed := range allowlist {
		for _, candidate := range candidates {
			if strings.TrimSpace(candidate) != "" && strings.EqualFold(strings.TrimSpace(allowed), strings.TrimSpace(candidate)) {
				return true
			}
		}
	}
	return false
}

func enabledMarketplaceChannels(channels []shared.MarketplaceChannel) []shared.MarketplaceChannel {
	out := make([]shared.MarketplaceChannel, 0, len(channels))
	for _, ch := range channels {
		if !ch.Enabled || marketplaceChannelIsManualDisabled(ch) || strings.TrimSpace(ch.BaseURL) == "" {
			continue
		}
		out = append(out, ch)
	}
	return out
}

func availableMarketplaceChannels(channels []shared.MarketplaceChannel, now time.Time) []shared.MarketplaceChannel {
	return availableMarketplaceChannelsWithCooldown(channels, now, 5*time.Minute)
}

func availableMarketplaceChannelsWithCooldown(channels []shared.MarketplaceChannel, now time.Time, cooldown time.Duration) []shared.MarketplaceChannel {
	channels = enabledMarketplaceChannels(channels)
	out := make([]shared.MarketplaceChannel, 0, len(channels))
	for _, ch := range channels {
		ch = marketplaceChannelWithRecoveredAPIKeys(ch, now, cooldown)
		if !ch.CircuitOpenUntil.IsZero() && ch.CircuitOpenUntil.After(now) {
			continue
		}
		if marketplaceChannelStatus(ch.HealthStatus) == marketplaceChannelStatusAuthFailed {
			continue
		}
		out = append(out, ch)
	}
	sortMarketplaceChannels(out)
	return out
}

func sortMarketplaceChannels(channels []shared.MarketplaceChannel) {
	ordered := orderMarketplaceChannelsByStrategy(channels, marketplaceChannelSelectionPriorityWeighted, "")
	copy(channels, ordered)
}

func normalizeMarketplaceChannelSelectionStrategy(strategy string) string {
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case marketplaceChannelSelectionPriorityOnly:
		return marketplaceChannelSelectionPriorityOnly
	case marketplaceChannelSelectionWeighted:
		return marketplaceChannelSelectionWeighted
	case marketplaceChannelSelectionRoundRobin:
		return marketplaceChannelSelectionRoundRobin
	default:
		return marketplaceChannelSelectionPriorityWeighted
	}
}

func orderMarketplaceChannelsByStrategy(channels []shared.MarketplaceChannel, strategy, routeKey string) []shared.MarketplaceChannel {
	out := append([]shared.MarketplaceChannel(nil), channels...)
	strategy = normalizeMarketplaceChannelSelectionStrategy(strategy)
	switch strategy {
	case marketplaceChannelSelectionWeighted:
		sort.SliceStable(out, func(i, j int) bool {
			ai := marketplaceChannelHealthRank(out[i])
			aj := marketplaceChannelHealthRank(out[j])
			if ai != aj {
				return ai > aj
			}
			if out[i].Weight != out[j].Weight {
				return out[i].Weight > out[j].Weight
			}
			return out[i].Priority > out[j].Priority
		})
	case marketplaceChannelSelectionPriorityOnly, marketplaceChannelSelectionRoundRobin:
		sortMarketplaceChannelsByPriority(out)
		if strategy == marketplaceChannelSelectionRoundRobin && len(out) > 1 {
			out = rotateMarketplaceChannels(out, routeKey)
		}
	default:
		sortMarketplaceChannelsByPriority(out)
		randomizeMarketplaceChannelTiers(out)
	}
	return out
}

func sortMarketplaceChannelsByPriority(channels []shared.MarketplaceChannel) {
	sort.SliceStable(channels, func(i, j int) bool {
		ai := marketplaceChannelHealthRank(channels[i])
		aj := marketplaceChannelHealthRank(channels[j])
		if ai != aj {
			return ai > aj
		}
		if channels[i].Priority != channels[j].Priority {
			return channels[i].Priority > channels[j].Priority
		}
		if channels[i].Weight != channels[j].Weight {
			return channels[i].Weight > channels[j].Weight
		}
		return false
	})
}

func rotateMarketplaceChannels(channels []shared.MarketplaceChannel, routeKey string) []shared.MarketplaceChannel {
	if len(channels) <= 1 {
		return channels
	}
	key := strings.TrimSpace(routeKey)
	if key == "" {
		key = "default"
	}
	marketplaceRoundRobinRoutes.Lock()
	idx := marketplaceRoundRobinRoutes.next[key] % len(channels)
	marketplaceRoundRobinRoutes.next[key] = idx + 1
	marketplaceRoundRobinRoutes.Unlock()
	if idx == 0 {
		return channels
	}
	out := append([]shared.MarketplaceChannel(nil), channels[idx:]...)
	out = append(out, channels[:idx]...)
	return out
}

func randomizeMarketplaceChannelTiers(channels []shared.MarketplaceChannel) {
	for start := 0; start < len(channels); {
		end := start + 1
		for end < len(channels) &&
			marketplaceChannelHealthRank(channels[end]) == marketplaceChannelHealthRank(channels[start]) &&
			channels[end].Priority == channels[start].Priority {
			end++
		}
		randomizeMarketplaceChannelTier(channels[start:end])
		start = end
	}
}

func randomizeMarketplaceChannelTier(channels []shared.MarketplaceChannel) {
	if len(channels) <= 1 {
		return
	}
	remaining := append([]shared.MarketplaceChannel(nil), channels...)
	for i := range channels {
		idx := weightedMarketplaceChannelIndex(remaining)
		channels[i] = remaining[idx]
		remaining = append(remaining[:idx], remaining[idx+1:]...)
	}
}

func marketplaceSecureRandInt(max int) int {
	if max <= 1 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func weightedMarketplaceChannelIndex(channels []shared.MarketplaceChannel) int {
	if len(channels) <= 1 {
		return 0
	}
	total := 0
	for _, ch := range channels {
		weight := ch.Weight
		if weight <= 0 {
			weight = 1
		}
		total += weight + 10
	}
	if total <= 0 {
		return 0
	}
	pick := marketplaceSecureRandInt(total)
	for idx, ch := range channels {
		weight := ch.Weight
		if weight <= 0 {
			weight = 1
		}
		pick -= weight + 10
		if pick < 0 {
			return idx
		}
	}
	return len(channels) - 1
}

func marketplaceChannelHealthRank(ch shared.MarketplaceChannel) int {
	switch marketplaceChannelStatus(ch.HealthStatus) {
	case marketplaceChannelStatusHealthy:
		return 3
	case marketplaceChannelStatusEnabled, marketplaceChannelStatusUnknown:
		return 2
	case marketplaceChannelStatusDegraded:
		return 1
	default:
		return 0
	}
}

func marketplaceIsUpstreamSuccess(status int) bool {
	return status >= 200 && status < 300
}

func marketplaceShouldTryNextChannelStatus(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func nextMarketplaceChannelFailureState(ch shared.MarketplaceChannel, errMessage string, now time.Time, threshold int, cooldown time.Duration) shared.MarketplaceChannel {
	if threshold <= 0 {
		threshold = 3
	}
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	ch.ConsecutiveFailures++
	ch.LastError = strings.TrimSpace(errMessage)
	ch.LastHealthCheck = now
	ch.HealthStatus = marketplaceChannelStatusError
	if marketplaceChannelFailureIsAuthentication(ch.LastError) {
		if len(ch.APIKeys) > 0 && marketplaceChannelHasAvailableAPIKey(ch) {
			ch.Enabled = true
			ch.HealthStatus = marketplaceChannelStatusDegraded
			ch.CircuitOpenUntil = time.Time{}
			return ch
		}
		ch.Enabled = false
		ch.HealthStatus = marketplaceChannelStatusAuthFailed
		ch.CircuitOpenUntil = time.Time{}
		return ch
	}
	if marketplaceChannelFailureIsRateLimited(ch.LastError) {
		ch.HealthStatus = marketplaceChannelStatusDegraded
	}
	if ch.ConsecutiveFailures >= threshold {
		ch.HealthStatus = marketplaceChannelStatusCircuitOpen
		ch.CircuitOpenUntil = now.Add(cooldown)
	}
	return ch
}

func nextMarketplaceChannelSuccessState(ch shared.MarketplaceChannel, now time.Time) shared.MarketplaceChannel {
	if marketplaceChannelIsManualDisabled(ch) {
		return ch
	}
	ch.ConsecutiveFailures = 0
	ch.LastError = ""
	ch.CircuitOpenUntil = time.Time{}
	ch.LastHealthCheck = now
	ch.HealthStatus = marketplaceChannelStatusHealthy
	return ch
}

func marketplaceChannelFailureIsAuthentication(errMessage string) bool {
	low := strings.ToLower(strings.TrimSpace(errMessage))
	return strings.Contains(low, " 401") || strings.Contains(low, "401 ") || strings.Contains(low, "unauthorized") || strings.Contains(low, "invalid api key") || strings.Contains(low, "invalid_api_key") || strings.Contains(low, "invalid token") || strings.Contains(low, "incorrect api key") || strings.Contains(low, "permission denied") || strings.Contains(low, " 403") || strings.Contains(low, "403 ") || strings.Contains(low, "forbidden")
}

func marketplaceChannelFailureIsRateLimited(errMessage string) bool {
	low := strings.ToLower(strings.TrimSpace(errMessage))
	return strings.Contains(low, " 429") || strings.Contains(low, "429 ") || strings.Contains(low, "rate limit") || strings.Contains(low, "too many requests")
}

type marketplaceChannelMetrics struct {
	TotalCalls  int64   `json:"total_calls"`
	SuccessRate float64 `json:"success_rate"`
	FailureRate float64 `json:"failure_rate"`
}

func marketplaceChannelRuntimeMetrics(ch shared.MarketplaceChannel) marketplaceChannelMetrics {
	total := ch.SuccessCount + ch.FailureCount
	if total <= 0 {
		return marketplaceChannelMetrics{}
	}
	return marketplaceChannelMetrics{
		TotalCalls:  total,
		SuccessRate: float64(ch.SuccessCount) / float64(total),
		FailureRate: float64(ch.FailureCount) / float64(total),
	}
}

func applyMarketplaceChannelRuntimeMetrics(ch shared.MarketplaceChannel) shared.MarketplaceChannel {
	metrics := marketplaceChannelRuntimeMetrics(ch)
	ch.SuccessRate = metrics.SuccessRate
	ch.FailureRate = metrics.FailureRate
	return ch
}

func cloneMarketplaceChannelPayload(source shared.MarketplaceChannel) shared.MarketplaceChannel {
	cloned := source
	cloned.ID = ""
	cloned.Name = strings.TrimSpace(source.Name)
	if cloned.Name == "" {
		cloned.Name = "渠道副本"
	} else {
		cloned.Name += " 副本"
	}
	cloned.APIKey = ""
	cloned.APIKeys = nil
	cloned.APIKeySet = false
	cloned.ChannelInfo = shared.MarketplaceChannelInfo{}
	cloned.Enabled = false
	cloned.HealthStatus = "unknown"
	cloned.ConsecutiveFailures = 0
	cloned.CircuitOpenUntil = time.Time{}
	cloned.LastError = ""
	cloned.LastHealthCheck = time.Time{}
	cloned.LastLatencyMs = 0
	cloned.SuccessCount = 0
	cloned.FailureCount = 0
	cloned.SuccessRate = 0
	cloned.FailureRate = 0
	cloned.LastBalance = 0
	cloned.LastBalanceCheckedAt = time.Time{}
	cloned.CreatedAt = time.Time{}
	cloned.UpdatedAt = time.Time{}
	return cloned
}

type marketplaceRetryPolicy struct {
	ConnectTimeout    time.Duration
	RequestTimeout    time.Duration
	StreamIdleTimeout time.Duration
	MaxRetries        int
}

func normalizeMarketplacePriceTemplates(items []shared.MarketplacePriceTemplate) []shared.MarketplacePriceTemplate {
	out := make([]shared.MarketplacePriceTemplate, 0, len(items))
	seen := map[string]bool{}
	slugRe := regexp.MustCompile(`[^a-zA-Z0-9]+`)
	for _, item := range items {
		item.ID = strings.TrimSpace(item.ID)
		item.Vendor = strings.TrimSpace(item.Vendor)
		item.Name = strings.TrimSpace(item.Name)
		item.Display = strings.TrimSpace(item.Display)
		item.Source = strings.TrimSpace(item.Source)
		if item.Vendor == "" || item.Name == "" {
			continue
		}
		if item.Display == "" {
			item.Display = item.Name
		}
		if item.ID == "" {
			item.ID = "tmpl-" + strings.Trim(strings.ToLower(slugRe.ReplaceAllString(item.Vendor+"-"+item.Name, "-")), "-")
		}
		if item.ID == "tmpl-" {
			item.ID = "tmpl-template"
		}
		baseID := item.ID
		for n := 2; seen[item.ID]; n++ {
			item.ID = fmt.Sprintf("%s-%d", baseID, n)
		}
		seen[item.ID] = true
		if item.Context < 0 {
			item.Context = 0
		}
		if item.Tags == nil {
			item.Tags = []string{}
		}
		out = append(out, item)
	}
	return out
}

func normalizeMarketplaceContentItems(items []shared.MarketplaceContentItem, prefix string) []shared.MarketplaceContentItem {
	out := make([]shared.MarketplaceContentItem, 0, len(items))
	seen := map[string]bool{}
	for idx, item := range items {
		item.ID = strings.TrimSpace(item.ID)
		item.Title = strings.TrimSpace(item.Title)
		item.Content = strings.TrimSpace(item.Content)
		item.URL = strings.TrimSpace(item.URL)
		if item.Title == "" && item.Content == "" && item.URL == "" {
			continue
		}
		if item.ID == "" {
			base := strings.ToLower(strings.TrimSpace(item.Title))
			base = strings.Map(func(r rune) rune {
				if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
					return r
				}
				if r >= 'A' && r <= 'Z' {
					return r + 32
				}
				return '-'
			}, base)
			base = strings.Trim(base, "-")
			if base == "" {
				base = fmt.Sprintf("item-%d", idx+1)
			}
			item.ID = strings.Trim(strings.TrimSpace(prefix), "-") + "-" + base
		}
		baseID := item.ID
		for n := 2; seen[strings.ToLower(item.ID)]; n++ {
			item.ID = fmt.Sprintf("%s-%d", baseID, n)
		}
		seen[strings.ToLower(item.ID)] = true
		if item.Sort == 0 {
			item.Sort = idx + 1
		}
		item.Enabled = true
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Sort < out[j].Sort
	})
	return out
}

type marketplaceSystemOptionDefinition struct {
	Key        string
	RuntimeKey string
	Default    string
	Sensitive  bool
}

func marketplaceSystemOptionDefinitions() []marketplaceSystemOptionDefinition {
	return []marketplaceSystemOptionDefinition{
		{Key: "SystemName", RuntimeKey: "marketplace_platform_name", Default: "模型市场"},
		{Key: "Logo", RuntimeKey: "marketplace_logo_url"},
		{Key: "Footer", RuntimeKey: "marketplace_footer_text"},
		{Key: "About", RuntimeKey: "marketplace_about"},
		{Key: "HomePageContent", RuntimeKey: "marketplace_home_subtitle", Default: "统一管理模型调用、密钥、用量和账单。"},
		{Key: "ServerAddress", RuntimeKey: "marketplace_support_url"},
		{Key: "Notice", RuntimeKey: "marketplace_announcement"},
		{Key: "legal.user_agreement", RuntimeKey: "marketplace_legal_user_agreement"},
		{Key: "legal.privacy_policy", RuntimeKey: "marketplace_legal_privacy_policy"},
		{Key: "HeaderNavModules", RuntimeKey: "marketplace_header_nav_modules"},
		{Key: "SidebarModulesAdmin", RuntimeKey: "marketplace_sidebar_modules_admin"},
		{Key: "PasswordLoginEnabled", RuntimeKey: "marketplace_password_login_enabled", Default: "true"},
		{Key: "PasswordRegisterEnabled", RuntimeKey: "marketplace_register_enabled", Default: "true"},
		{Key: "EmailVerificationEnabled", RuntimeKey: "marketplace_email_verification_enabled"},
		{Key: "RegisterEnabled", RuntimeKey: "marketplace_register_enabled", Default: "true"},
		{Key: "EmailDomainRestrictionEnabled", RuntimeKey: "marketplace_email_domain_restriction_enabled"},
		{Key: "EmailAliasRestrictionEnabled", RuntimeKey: "marketplace_email_alias_restriction_enabled"},
		{Key: "EmailDomainWhitelist", RuntimeKey: "marketplace_email_domain_whitelist"},
		{Key: "GitHubOAuthEnabled", RuntimeKey: "marketplace_github_oauth_enabled"},
		{Key: "GitHubClientId", RuntimeKey: "marketplace_github_client_id"},
		{Key: "GitHubClientSecret", RuntimeKey: "marketplace_github_client_secret", Sensitive: true},
		{Key: "discord.enabled", RuntimeKey: "marketplace_discord_enabled"},
		{Key: "discord.client_id", RuntimeKey: "marketplace_discord_client_id"},
		{Key: "discord.client_secret", RuntimeKey: "marketplace_discord_client_secret", Sensitive: true},
		{Key: "oidc.enabled", RuntimeKey: "marketplace_oidc_enabled"},
		{Key: "oidc.client_id", RuntimeKey: "marketplace_oidc_client_id"},
		{Key: "oidc.client_secret", RuntimeKey: "marketplace_oidc_client_secret", Sensitive: true},
		{Key: "oidc.well_known", RuntimeKey: "marketplace_oidc_well_known"},
		{Key: "TurnstileCheckEnabled", RuntimeKey: "marketplace_turnstile_check_enabled"},
		{Key: "TurnstileSiteKey", RuntimeKey: "marketplace_turnstile_site_key"},
		{Key: "TurnstileSecretKey", RuntimeKey: "marketplace_turnstile_secret_key", Sensitive: true},
		{Key: "passkey.enabled", RuntimeKey: "marketplace_passkey_enabled"},
		{Key: "passkey.rp_display_name", RuntimeKey: "marketplace_passkey_rp_display_name"},
		{Key: "passkey.rp_id", RuntimeKey: "marketplace_passkey_rp_id"},
		{Key: "passkey.origins", RuntimeKey: "marketplace_passkey_origins"},
		{Key: "passkey.allow_insecure_origin", RuntimeKey: "marketplace_passkey_allow_insecure_origin"},
		{Key: "passkey.user_verification", RuntimeKey: "marketplace_passkey_user_verification", Default: "preferred"},
		{Key: "passkey.attachment_preference", RuntimeKey: "marketplace_passkey_attachment_preference"},
		{Key: "console_setting.api_info", RuntimeKey: "marketplace_api_info"},
		{Key: "console_setting.api_info_enabled", RuntimeKey: "marketplace_api_info_enabled", Default: "true"},
		{Key: "console_setting.announcements", RuntimeKey: "marketplace_announcements"},
		{Key: "console_setting.announcements_enabled", RuntimeKey: "marketplace_announcements_enabled", Default: "true"},
		{Key: "console_setting.faq", RuntimeKey: "marketplace_faq"},
		{Key: "console_setting.faq_enabled", RuntimeKey: "marketplace_faq_enabled", Default: "true"},
		{Key: "console_setting.uptime_kuma_groups", RuntimeKey: "marketplace_uptime_kuma_groups"},
		{Key: "console_setting.uptime_kuma_enabled", RuntimeKey: "marketplace_uptime_kuma_enabled", Default: "true"},
		{Key: "DataExportEnabled", RuntimeKey: "marketplace_data_export_enabled"},
		{Key: "DataExportDefaultTime", RuntimeKey: "marketplace_data_export_default_time", Default: "hour"},
		{Key: "DataExportInterval", RuntimeKey: "marketplace_data_export_interval", Default: "60"},
		{Key: "global.pass_through_request_enabled", RuntimeKey: "marketplace_global_pass_through_request_enabled"},
		{Key: "global.thinking_model_blacklist", RuntimeKey: "marketplace_global_thinking_model_blacklist", Default: `["moonshotai/kimi-k2-thinking","kimi-k2-thinking"]`},
		{Key: "global.chat_completions_to_responses_policy", RuntimeKey: "marketplace_global_chat_completions_to_responses_policy", Default: `{"enabled":false,"all_channels":true}`},
		{Key: "general_setting.ping_interval_enabled", RuntimeKey: "marketplace_ping_interval_enabled"},
		{Key: "general_setting.ping_interval_seconds", RuntimeKey: "marketplace_ping_interval_seconds", Default: "60"},
		{Key: "QuotaForNewUser", RuntimeKey: "marketplace_default_balance", Default: "0"},
		{Key: "general_setting.docs_link", RuntimeKey: "marketplace_console_docs_url"},
		{Key: "general_setting.quota_display_type", RuntimeKey: "marketplace_quota_display_type", Default: "USD"},
		{Key: "general_setting.custom_currency_symbol", RuntimeKey: "marketplace_custom_currency_symbol", Default: "¤"},
		{Key: "general_setting.custom_currency_exchange_rate", RuntimeKey: "marketplace_custom_currency_exchange_rate", Default: "1"},
		{Key: "DisplayInCurrencyEnabled", RuntimeKey: "marketplace_display_in_currency_enabled", Default: "true"},
		{Key: "LogRetentionDays", RuntimeKey: "marketplace_log_retention_days", Default: "30"},
		{Key: "GlobalTimeoutSeconds", RuntimeKey: "marketplace_global_timeout_seconds", Default: "120"},
		{Key: "GlobalRetryCount", RuntimeKey: "marketplace_global_retry_count", Default: "2"},
		{Key: "ChannelCooldownSeconds", RuntimeKey: "marketplace_channel_cooldown_seconds", Default: "300"},
		{Key: "routing.session_sticky_enabled", RuntimeKey: "marketplace_routing_session_sticky_enabled", Default: "false"},
		{Key: "routing.session_sticky_ttl_seconds", RuntimeKey: "marketplace_routing_session_sticky_ttl_seconds", Default: "600"},
		{Key: "routing.channel_selection_strategy", RuntimeKey: "marketplace_routing_channel_selection_strategy", Default: marketplaceChannelSelectionPriorityWeighted},
		{Key: "routing.response_header_passthrough_enabled", RuntimeKey: "marketplace_routing_response_header_passthrough_enabled", Default: "false"},
		{Key: "routing.response_header_passthrough_allowlist", RuntimeKey: "marketplace_routing_response_header_passthrough_allowlist", Default: `["x-request-id","x-ratelimit-limit-requests","x-ratelimit-remaining-requests","x-ratelimit-reset-requests"]`},
		{Key: "websocket.auth_enabled", RuntimeKey: "marketplace_websocket_auth_enabled", Default: "true"},
		{Key: "performance_setting.disk_cache_enabled", RuntimeKey: "marketplace_performance_disk_cache_enabled", Default: "false"},
		{Key: "performance_setting.disk_cache_threshold_mb", RuntimeKey: "marketplace_performance_disk_cache_threshold_mb", Default: "10"},
		{Key: "performance_setting.disk_cache_max_size_mb", RuntimeKey: "marketplace_performance_disk_cache_max_size_mb", Default: "1024"},
		{Key: "performance_setting.disk_cache_path", RuntimeKey: "marketplace_performance_disk_cache_path"},
		{Key: "performance_setting.monitor_enabled", RuntimeKey: "marketplace_performance_monitor_enabled", Default: "false"},
		{Key: "performance_setting.monitor_cpu_threshold", RuntimeKey: "marketplace_performance_monitor_cpu_threshold", Default: "90"},
		{Key: "performance_setting.monitor_memory_threshold", RuntimeKey: "marketplace_performance_monitor_memory_threshold", Default: "90"},
		{Key: "performance_setting.monitor_disk_threshold", RuntimeKey: "marketplace_performance_monitor_disk_threshold", Default: "95"},
		{Key: "perf_metrics_setting.enabled", RuntimeKey: "marketplace_perf_metrics_enabled", Default: "true"},
		{Key: "perf_metrics_setting.flush_interval", RuntimeKey: "marketplace_perf_metrics_flush_interval", Default: "5"},
		{Key: "perf_metrics_setting.bucket_time", RuntimeKey: "marketplace_perf_metrics_bucket_time", Default: "hour"},
		{Key: "perf_metrics_setting.retention_days", RuntimeKey: "marketplace_perf_metrics_retention_days", Default: "0"},
		{Key: "general_setting.max_request_body_mb", RuntimeKey: "marketplace_max_request_body_mb", Default: "128"},
		{Key: "general_setting.request_body_storage_strategy", RuntimeKey: "marketplace_request_body_storage_strategy", Default: "auto"},
		{Key: "SSRFProtectionEnabled", RuntimeKey: "marketplace_ssrf_protection_enabled", Default: "true"},
		{Key: "RateLimitEnabled", RuntimeKey: "marketplace_risk_enabled"},
		{Key: "IPBlacklist", RuntimeKey: "marketplace_risk_ip_blacklist"},
		{Key: "SensitiveWords", RuntimeKey: "marketplace_risk_sensitive_words"},
	}
}

func marketplaceSystemOptionDefinitionByKey(key string) (marketplaceSystemOptionDefinition, bool) {
	key = strings.TrimSpace(key)
	for _, def := range marketplaceSystemOptionDefinitions() {
		if def.Key == key {
			return def, true
		}
	}
	return marketplaceSystemOptionDefinition{}, false
}

func marketplaceSystemOptionValueFromSettings(settings shared.MarketplaceSystemSettings, def marketplaceSystemOptionDefinition) (string, bool) {
	switch def.Key {
	case "SystemName":
		return settings.PlatformName, true
	case "Logo":
		return settings.LogoURL, true
	case "Footer":
		return settings.FooterText, true
	case "HomePageContent":
		return settings.HomeSubtitle, true
	case "ServerAddress":
		return settings.SupportURL, true
	case "Notice":
		return settings.Announcement, true
	case "console_setting.announcements":
		raw, _ := json.Marshal(settings.Announcements)
		return string(raw), true
	case "console_setting.announcements_enabled":
		return strconv.FormatBool(settings.AnnouncementsEnabled), true
	case "console_setting.api_info":
		raw, _ := json.Marshal(settings.APIInfo)
		return string(raw), true
	case "console_setting.api_info_enabled":
		return strconv.FormatBool(settings.APIInfoEnabled), true
	case "console_setting.faq":
		raw, _ := json.Marshal(settings.FAQ)
		return string(raw), true
	case "console_setting.faq_enabled":
		return strconv.FormatBool(settings.FAQEnabled), true
	case "RegisterEnabled", "PasswordRegisterEnabled":
		return strconv.FormatBool(settings.RegisterEnabled), true
	case "oidc.enabled":
		return strconv.FormatBool(settings.OIDCEnabled), true
	case "QuotaForNewUser":
		return strconv.FormatFloat(settings.DefaultBalance, 'f', -1, 64), true
	case "general_setting.docs_link":
		return settings.ConsoleDocsURL, true
	case "LogRetentionDays":
		return strconv.Itoa(settings.LogRetentionDays), true
	case "GlobalTimeoutSeconds":
		return strconv.Itoa(settings.GlobalTimeoutSecs), true
	case "GlobalRetryCount":
		return strconv.Itoa(settings.GlobalRetryCount), true
	case "ChannelCooldownSeconds":
		return strconv.Itoa(settings.ChannelCooldownSecs), true
	default:
		return "", false
	}
}

func marketplaceSystemSettingsToOptions(settings shared.MarketplaceSystemSettings, runtime map[string]string) []shared.MarketplaceSystemOption {
	settings = normalizeMarketplaceSystemSettings(settings)
	out := make([]shared.MarketplaceSystemOption, 0, len(marketplaceSystemOptionDefinitions()))
	for _, def := range marketplaceSystemOptionDefinitions() {
		value, ok := marketplaceSystemOptionValueFromSettings(settings, def)
		if !ok {
			value = runtime[def.RuntimeKey]
		}
		if value == "" {
			value = def.Default
		}
		if def.Sensitive && value != "" {
			value = "********"
		}
		out = append(out, shared.MarketplaceSystemOption{Key: def.Key, Value: value})
	}
	return out
}

func normalizeMarketplaceSystemOptionUpdate(key string, value any) (marketplaceSystemOptionDefinition, string, error) {
	def, ok := marketplaceSystemOptionDefinitionByKey(key)
	if !ok {
		return marketplaceSystemOptionDefinition{}, "", fmt.Errorf("unknown system option key")
	}
	var out string
	switch v := value.(type) {
	case bool:
		out = strconv.FormatBool(v)
	case float64:
		out = strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		out = strconv.Itoa(v)
	case int64:
		out = strconv.FormatInt(v, 10)
	case json.Number:
		out = v.String()
	case string:
		out = strings.TrimSpace(v)
	case nil:
		out = ""
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return marketplaceSystemOptionDefinition{}, "", err
		}
		out = string(raw)
	}
	if def.Sensitive && out == "********" {
		out = ""
	}
	var validateErr error
	switch def.Key {
	case "performance_setting.disk_cache_threshold_mb":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 1, 0)
	case "performance_setting.disk_cache_max_size_mb":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 100, 0)
	case "performance_setting.monitor_cpu_threshold", "performance_setting.monitor_memory_threshold", "performance_setting.monitor_disk_threshold":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 0, 100)
	case "perf_metrics_setting.flush_interval":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 1, 0)
	case "perf_metrics_setting.retention_days":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 0, 0)
	case "general_setting.max_request_body_mb":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 1, 2048)
	case "perf_metrics_setting.bucket_time":
		out, validateErr = normalizeMarketplaceEnumSystemOption(def.Key, out, []string{"minute", "5min", "hour"})
	case "general_setting.request_body_storage_strategy":
		out, validateErr = normalizeMarketplaceEnumSystemOption(def.Key, out, []string{"auto", "memory", "disk"})
	case "routing.channel_selection_strategy":
		out, validateErr = normalizeMarketplaceEnumSystemOption(def.Key, out, []string{marketplaceChannelSelectionPriorityWeighted, marketplaceChannelSelectionPriorityOnly, marketplaceChannelSelectionWeighted, marketplaceChannelSelectionRoundRobin})
	case "routing.session_sticky_ttl_seconds":
		out, validateErr = normalizeMarketplaceIntegerSystemOption(def.Key, out, 30, 86400)
	case "routing.response_header_passthrough_allowlist":
		out, validateErr = normalizeMarketplaceHeaderAllowlistOption(out)
	}
	if validateErr != nil {
		return marketplaceSystemOptionDefinition{}, "", validateErr
	}
	return def, out, nil
}

func normalizeMarketplaceIntegerSystemOption(key, value string, min, max int) (string, error) {
	value = strings.TrimSpace(value)
	n, err := strconv.Atoi(value)
	if err != nil {
		return "", fmt.Errorf("%s must be an integer", key)
	}
	if n < min {
		return "", fmt.Errorf("%s must be >= %d", key, min)
	}
	if max > 0 && n > max {
		return "", fmt.Errorf("%s must be <= %d", key, max)
	}
	return strconv.Itoa(n), nil
}

func normalizeMarketplaceEnumSystemOption(key, value string, allowed []string) (string, error) {
	value = strings.TrimSpace(value)
	for _, item := range allowed {
		if value == item {
			return value, nil
		}
	}
	return "", fmt.Errorf("%s must be one of %s", key, strings.Join(allowed, ", "))
}

func normalizeMarketplaceHeaderAllowlistOption(value string) (string, error) {
	items := []string{}
	value = strings.TrimSpace(value)
	if value == "" {
		return "[]", nil
	}
	if strings.HasPrefix(value, "[") {
		if err := json.Unmarshal([]byte(value), &items); err != nil {
			return "", fmt.Errorf("routing.response_header_passthrough_allowlist must be a JSON array or comma list")
		}
	} else {
		items = strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == '\t' })
	}
	normalized := normalizeMarketplaceResponseHeaderAllowlist(items)
	raw, _ := json.Marshal(normalized)
	return string(raw), nil
}

func normalizeMarketplaceResponseHeaderAllowlist(values []string) []string {
	out := []string{}
	for _, value := range values {
		key := strings.ToLower(strings.TrimSpace(value))
		if key == "" || !marketplaceResponseHeaderMayPass(key) || stringSliceContains(out, key) {
			continue
		}
		out = append(out, key)
	}
	return out
}

func marketplaceResponseHeaderMayPass(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "authorization", "proxy-authorization", "set-cookie", "cookie", "connection", "keep-alive", "proxy-authenticate", "te", "trailer", "transfer-encoding", "upgrade", "host", "content-length":
		return false
	default:
		return true
	}
}

func normalizeMarketplaceSystemSettings(settings shared.MarketplaceSystemSettings) shared.MarketplaceSystemSettings {
	settings.PlatformName = strings.TrimSpace(settings.PlatformName)
	if settings.PlatformName == "" {
		settings.PlatformName = "模型市场"
	}
	settings.LogoURL = strings.TrimSpace(settings.LogoURL)
	settings.Announcement = strings.TrimSpace(settings.Announcement)
	settings.FooterText = strings.TrimSpace(settings.FooterText)
	settings.SupportURL = strings.TrimSpace(settings.SupportURL)
	settings.HomeTitle = strings.TrimSpace(settings.HomeTitle)
	settings.HomeSubtitle = strings.TrimSpace(settings.HomeSubtitle)
	if settings.HomeTitle == "" {
		settings.HomeTitle = settings.PlatformName
	}
	if settings.HomeSubtitle == "" {
		settings.HomeSubtitle = "统一管理模型调用、密钥、用量和账单。"
	}
	settings.Announcements = normalizeMarketplaceContentItems(settings.Announcements, "announcement")
	settings.APIInfo = normalizeMarketplaceContentItems(settings.APIInfo, "api")
	settings.FAQ = normalizeMarketplaceContentItems(settings.FAQ, "faq")
	settings.DefaultGroupID = strings.TrimSpace(settings.DefaultGroupID)
	settings.PaymentProvider = strings.ToLower(strings.TrimSpace(settings.PaymentProvider))
	if settings.PaymentProvider == "" {
		settings.PaymentProvider = "manual"
	}
	settings.PaymentNotifyURL = strings.TrimSpace(settings.PaymentNotifyURL)
	settings.DefaultModelScope = strings.ToLower(strings.TrimSpace(settings.DefaultModelScope))
	switch settings.DefaultModelScope {
	case "private", "group", "public":
	default:
		settings.DefaultModelScope = "public"
	}
	settings.ConsoleDocsURL = strings.TrimSpace(settings.ConsoleDocsURL)
	settings.ChangelogURL = strings.TrimSpace(settings.ChangelogURL)
	if settings.DefaultRPM < 0 {
		settings.DefaultRPM = 0
	}
	if settings.DefaultTPM < 0 {
		settings.DefaultTPM = 0
	}
	if settings.GlobalTimeoutSecs <= 0 {
		settings.GlobalTimeoutSecs = 120
	}
	if settings.GlobalTimeoutSecs < 5 {
		settings.GlobalTimeoutSecs = 5
	}
	if settings.GlobalRetryCount <= 0 {
		settings.GlobalRetryCount = 2
	}
	if settings.GlobalRetryCount > 10 {
		settings.GlobalRetryCount = 10
	}
	if settings.ChannelCooldownSecs <= 0 {
		settings.ChannelCooldownSecs = 300
	}
	if settings.ChannelCooldownSecs < 30 {
		settings.ChannelCooldownSecs = 30
	}
	if settings.ChannelCooldownSecs > 86400 {
		settings.ChannelCooldownSecs = 86400
	}
	if settings.LogRetentionDays <= 0 {
		settings.LogRetentionDays = 30
	}
	settings.PriceTemplates = normalizeMarketplacePriceTemplates(settings.PriceTemplates)
	return settings
}

func marketplaceRetryPolicyFromSystemSettings(settings shared.MarketplaceSystemSettings) marketplaceRetryPolicy {
	settings = normalizeMarketplaceSystemSettings(settings)
	return normalizeMarketplaceRetryPolicy(marketplaceRetryPolicy{
		RequestTimeout: time.Duration(settings.GlobalTimeoutSecs) * time.Second,
		MaxRetries:     settings.GlobalRetryCount,
	})
}

func normalizeMarketplaceRetryPolicy(policy marketplaceRetryPolicy) marketplaceRetryPolicy {
	if policy.ConnectTimeout <= 0 {
		policy.ConnectTimeout = 10 * time.Second
	}
	if policy.RequestTimeout <= 0 {
		policy.RequestTimeout = 120 * time.Second
	}
	if policy.StreamIdleTimeout <= 0 {
		policy.StreamIdleTimeout = 60 * time.Second
	}
	if policy.MaxRetries < 0 {
		policy.MaxRetries = 0
	}
	if policy.MaxRetries == 0 {
		policy.MaxRetries = 2
	}
	return policy
}

func marketplaceShouldRetryStatus(status int, policy marketplaceRetryPolicy) bool {
	if policy.MaxRetries <= 0 {
		return false
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

type marketplaceProviderAdapter interface {
	Name() string
	Supports(capability string) bool
	BuildModelsFetchRequest(baseURL, apiKey string) (*http.Request, error)
	ParseModelsResponse(body io.Reader) ([]string, error)
	DefaultModels() []string
	ConvertRequest(targetPath string, body []byte, upstreamModel string) (string, []byte, error)
	ApplyAuth(header http.Header, apiKey string)
	RequestURL(baseURL, targetPath, apiKey string) string
	ConvertResponseBody(targetPath string, body []byte, publicModel string) ([]byte, bool, error)
}

type marketplaceAdapter struct {
	name         string
	provider     string
	capabilities map[string]struct{}
}

func (a marketplaceAdapter) Name() string { return a.name }

func (a marketplaceAdapter) Supports(capability string) bool {
	_, ok := a.capabilities[strings.ToLower(strings.TrimSpace(capability))]
	return ok
}

func (a marketplaceAdapter) BuildModelsFetchRequest(baseURL, apiKey string) (*http.Request, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("base_url required")
	}
	if err := validateMarketplaceUpstreamBaseURL(base); err != nil {
		return nil, err
	}
	provider := strings.ToLower(strings.TrimSpace(a.provider))
	var endpoint string
	switch provider {
	case "ollama":
		endpoint = appendMarketplacePath(base, "/api/tags")
	case "google", "gemini":
		endpoint = appendMarketplacePath(base, "/v1beta/models")
		if strings.TrimSpace(apiKey) != "" {
			u, err := url.Parse(endpoint)
			if err != nil {
				return nil, err
			}
			q := u.Query()
			q.Set("key", strings.TrimSpace(apiKey))
			u.RawQuery = q.Encode()
			endpoint = u.String()
		}
	default:
		endpoint = marketplaceModelsEndpoint(base)
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	switch provider {
	case "anthropic", "claude":
		if strings.TrimSpace(apiKey) != "" {
			req.Header.Set("x-api-key", strings.TrimSpace(apiKey))
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	case "google", "gemini":
	case "ollama":
		if strings.TrimSpace(apiKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
		}
	default:
		if strings.TrimSpace(apiKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
		}
	}
	return req, nil
}

func (a marketplaceAdapter) ParseModelsResponse(body io.Reader) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(a.provider)) {
	case "ollama":
		var result struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(body).Decode(&result); err != nil {
			return nil, err
		}
		values := make([]string, 0, len(result.Models))
		for _, model := range result.Models {
			values = append(values, model.Name)
		}
		return normalizeStringList(values), nil
	case "google", "gemini":
		var result struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(body).Decode(&result); err != nil {
			return nil, err
		}
		values := make([]string, 0, len(result.Models))
		for _, model := range result.Models {
			values = append(values, strings.TrimPrefix(model.Name, "models/"))
		}
		return normalizeStringList(values), nil
	default:
		var result struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.NewDecoder(body).Decode(&result); err != nil {
			return nil, err
		}
		values := make([]string, 0, len(result.Data))
		for _, model := range result.Data {
			values = append(values, model.ID)
		}
		return normalizeStringList(values), nil
	}
}

func (a marketplaceAdapter) DefaultModels() []string {
	switch strings.ToLower(strings.TrimSpace(a.provider)) {
	case "anthropic", "claude":
		return []string{"claude-3-5-sonnet-20241022", "claude-3-5-haiku-20241022", "claude-3-opus-20240229"}
	case "google", "gemini":
		return []string{"gemini-1.5-pro", "gemini-1.5-flash", "text-embedding-004"}
	default:
		return nil
	}
}

func (a marketplaceAdapter) ConvertRequest(targetPath string, body []byte, upstreamModel string) (string, []byte, error) {
	targetPath = strings.TrimSpace(targetPath)
	if strings.EqualFold(strings.TrimSpace(a.provider), "ollama") {
		if targetPath != "/v1/chat/completions" {
			return targetPath, body, nil
		}
		converted, err := openAIChatRequestToOllamaChat(body, upstreamModel)
		if err != nil {
			return targetPath, body, err
		}
		return "/api/chat", converted, nil
	}
	switch a.Name() {
	case "claude":
		if targetPath != "/v1/chat/completions" {
			return targetPath, body, nil
		}
		converted, err := openAIChatRequestToClaudeMessages(body, upstreamModel)
		if err != nil {
			return targetPath, body, err
		}
		return "/v1/messages", converted, nil
	case "gemini":
		if targetPath != "/v1/chat/completions" {
			return targetPath, body, nil
		}
		converted, err := openAIChatRequestToGeminiGenerateContent(body)
		if err != nil {
			return targetPath, body, err
		}
		endpoint := "/v1beta/models/" + url.PathEscape(strings.TrimSpace(upstreamModel)) + ":generateContent"
		if openAIRequestWantsStream(body) {
			endpoint = "/v1beta/models/" + url.PathEscape(strings.TrimSpace(upstreamModel)) + ":streamGenerateContent?alt=sse"
		}
		return endpoint, converted, nil
	default:
		return targetPath, body, nil
	}
}

func (a marketplaceAdapter) ApplyAuth(header http.Header, apiKey string) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return
	}
	switch a.Name() {
	case "claude":
		header.Set("x-api-key", apiKey)
		header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		return
	default:
		header.Set("Authorization", "Bearer "+apiKey)
	}
}

func (a marketplaceAdapter) RequestURL(baseURL, targetPath, apiKey string) string {
	if err := validateMarketplaceUpstreamBaseURL(baseURL); err != nil {
		return ""
	}
	requestURL := marketplaceProxyRequestURL(baseURL, targetPath)
	if a.Name() != "gemini" || strings.TrimSpace(apiKey) == "" {
		return requestURL
	}
	sep := "?"
	if strings.Contains(requestURL, "?") {
		sep = "&"
	}
	return requestURL + sep + "key=" + url.QueryEscape(strings.TrimSpace(apiKey))
}

func (a marketplaceAdapter) ConvertResponseBody(targetPath string, body []byte, publicModel string) ([]byte, bool, error) {
	if strings.EqualFold(strings.TrimSpace(a.provider), "ollama") {
		if targetPath != "/api/chat" {
			return body, false, nil
		}
		converted, err := ollamaChatResponseToOpenAIChat(body, publicModel)
		if err != nil {
			return body, false, err
		}
		return converted, true, nil
	}
	switch a.Name() {
	case "claude":
		if targetPath != "/v1/messages" {
			return body, false, nil
		}
		converted, err := claudeMessagesResponseToOpenAIChat(body, publicModel)
		if err != nil {
			return body, false, err
		}
		return converted, true, nil
	case "gemini":
		if !strings.Contains(targetPath, ":generateContent") {
			return body, false, nil
		}
		converted, err := geminiResponseToOpenAIChat(body, publicModel)
		if err != nil {
			return body, false, err
		}
		return converted, true, nil
	default:
		return body, false, nil
	}
}

func newMarketplaceAdapter(provider, name string, capabilities ...string) marketplaceAdapter {
	out := marketplaceAdapter{provider: strings.ToLower(strings.TrimSpace(provider)), name: name, capabilities: map[string]struct{}{}}
	for _, capability := range capabilities {
		capability = strings.ToLower(strings.TrimSpace(capability))
		if capability != "" {
			out.capabilities[capability] = struct{}{}
		}
	}
	return out
}

func marketplaceAdapterForProvider(providerType string) marketplaceProviderAdapter {
	provider := strings.ToLower(strings.TrimSpace(providerType))
	switch provider {
	case "anthropic", "claude":
		return newMarketplaceAdapter(provider, "claude", "chat")
	case "google", "gemini":
		return newMarketplaceAdapter(provider, "gemini", "chat", "embedding")
	case "cohere", "voyage":
		return newMarketplaceAdapter(provider, "openai", "chat", "completion", "embedding", "rerank")
	case "openrouter", "deepseek", "moonshot", "kimi", "tongyi", "qwen", "dashscope", "zhipu", "glm", "volc", "volcengine", "doubao":
		return newMarketplaceAdapter(provider, "openai", "chat", "completion", "embedding", "image", "audio", "rerank", "responses")
	case "ollama":
		return newMarketplaceAdapter(provider, "openai", "chat", "completion", "embedding")
	default:
		if provider == "" {
			provider = "openai"
		}
		return newMarketplaceAdapter(provider, "openai", "chat", "completion", "embedding", "image", "audio", "rerank", "responses")
	}
}

func marketplaceUserCanStartPaidRequest(user shared.MarketplaceUser) error {
	if user.ID == "" {
		return fmt.Errorf("marketplace user not found")
	}
	if user.Disabled {
		return fmt.Errorf("marketplace user disabled")
	}
	if user.Balance <= 0 {
		return fmt.Errorf("insufficient balance")
	}
	return nil
}

func marketplaceUserCanStartRequest(user shared.MarketplaceUser) error {
	if user.ID == "" {
		return fmt.Errorf("marketplace user not found")
	}
	if user.Disabled {
		return fmt.Errorf("marketplace user disabled")
	}
	return nil
}

func marketplaceModelRequiresPositiveBalance(model shared.MarketplaceModel) bool {
	return model.PricePer1K > 0 || model.InputPricePer1K > 0 || model.OutputPricePer1K > 0 || model.UnitPrice > 0
}

func marketplacePrechargeSettlement(precharged, actual float64) (float64, float64) {
	if precharged < 0 {
		precharged = 0
	}
	if actual < 0 {
		actual = 0
	}
	return precharged, precharged - actual
}

func estimateMarketplacePrecharge(model shared.MarketplaceModel, requestBody []byte) float64 {
	unit := normalizeMarketplaceBillingUnit(model.Type, model.BillingUnit)
	switch unit {
	case "image":
		return model.UnitPrice * marketplaceImageBillableUnits(requestBody, nil)
	case "second", "seconds":
		return model.UnitPrice * marketplaceNumericField(requestBody, "duration", "duration_seconds", "seconds")
	case "character", "characters", "char", "chars":
		return model.UnitPrice * float64(marketplaceRequestTextLength(requestBody))
	case "request", "requests":
		return model.UnitPrice
	default:
		var payload struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.Unmarshal(requestBody, &payload)
		inputTokens := int64(marketplaceRequestTextLength(requestBody) / 4)
		if inputTokens < 1 && len(requestBody) > 0 {
			inputTokens = 1
		}
		outputTokens := int64(payload.MaxTokens)
		inputPrice := model.PricePer1K
		if model.InputPricePer1K > 0 {
			inputPrice = model.InputPricePer1K
		}
		outputPrice := model.PricePer1K
		if model.OutputPricePer1K > 0 {
			outputPrice = model.OutputPricePer1K
		}
		return float64(inputTokens)/1000.0*inputPrice + float64(outputTokens)/1000.0*outputPrice
	}
}

type marketplaceUsageCharge struct {
	BillingUnit      string
	BillableUnits    float64
	UnitCost         float64
	UnitRevenue      float64
	CachedTokens     int
	CacheWriteTokens int
	IsCached         bool
	InputCost        float64
	OutputCost       float64
	TotalCost        float64
	InputRevenue     float64
	OutputRevenue    float64
	TotalRevenue     float64
	Profit           float64
}

func normalizeMarketplaceBillingUnit(modelType, unit string) string {
	unit = strings.ToLower(strings.TrimSpace(unit))
	if unit != "" {
		return unit
	}
	switch strings.ToLower(strings.TrimSpace(modelType)) {
	case "image", "images":
		return "image"
	case "audio", "tts", "speech":
		return "second"
	case "rerank":
		return "request"
	default:
		return "token"
	}
}

func calculateMarketplaceUsageCharge(model shared.MarketplaceModel, promptTk, compTk int, requestBody, responseBody []byte) marketplaceUsageCharge {
	unit := normalizeMarketplaceBillingUnit(model.Type, model.BillingUnit)
	charge := marketplaceUsageCharge{BillingUnit: unit, UnitCost: model.UnitCost, UnitRevenue: model.UnitPrice}
	switch unit {
	case "image":
		charge.BillableUnits = marketplaceImageBillableUnits(requestBody, responseBody)
		charge.TotalCost = charge.BillableUnits * model.UnitCost
		charge.TotalRevenue = charge.BillableUnits * model.UnitPrice
	case "second", "seconds":
		charge.BillingUnit = "second"
		charge.BillableUnits = marketplaceNumericField(responseBody, "duration", "duration_seconds", "seconds")
		if charge.BillableUnits == 0 {
			charge.BillableUnits = marketplaceNumericField(requestBody, "duration", "duration_seconds", "seconds")
		}
		charge.TotalCost = charge.BillableUnits * model.UnitCost
		charge.TotalRevenue = charge.BillableUnits * model.UnitPrice
	case "character", "characters", "char", "chars":
		charge.BillingUnit = "character"
		charge.BillableUnits = float64(marketplaceRequestTextLength(requestBody))
		charge.TotalCost = charge.BillableUnits * model.UnitCost
		charge.TotalRevenue = charge.BillableUnits * model.UnitPrice
	case "request", "requests":
		charge.BillingUnit = "request"
		charge.BillableUnits = 1
		charge.TotalCost = model.UnitCost
		charge.TotalRevenue = model.UnitPrice
	default:
		charge.BillingUnit = "token"
		charge.BillableUnits = float64(promptTk + compTk)
		usage := openAIUsageFromResponse(responseBody)
		charge.CachedTokens = int(usage.CachedTokens)
		if charge.CachedTokens > promptTk {
			charge.CachedTokens = promptTk
		}
		charge.CacheWriteTokens = int(usage.CacheWriteTokens)
		if charge.CacheWriteTokens > promptTk-charge.CachedTokens {
			charge.CacheWriteTokens = promptTk - charge.CachedTokens
		}
		if charge.CacheWriteTokens < 0 {
			charge.CacheWriteTokens = 0
		}
		charge.IsCached = charge.CachedTokens > 0 || charge.CacheWriteTokens > 0
		inputPrice := model.PricePer1K
		if model.InputPricePer1K > 0 {
			inputPrice = model.InputPricePer1K
		}
		cacheWritePrice := model.CacheWritePricePer1K
		if cacheWritePrice <= 0 {
			cacheWritePrice = inputPrice
		}
		cacheReadPrice := model.CacheReadPricePer1K
		cacheRatio := model.CacheRatio
		if cacheRatio <= 0 {
			cacheRatio = 1
		}
		if cacheReadPrice <= 0 {
			cacheReadPrice = inputPrice * cacheRatio
		}
		normalPromptTokens := promptTk - charge.CachedTokens - charge.CacheWriteTokens
		if normalPromptTokens < 0 {
			normalPromptTokens = 0
		}
		charge.InputRevenue = float64(normalPromptTokens)/1000.0*inputPrice + float64(charge.CacheWriteTokens)/1000.0*cacheWritePrice + float64(charge.CachedTokens)/1000.0*cacheReadPrice
		charge.OutputRevenue = float64(compTk) / 1000.0 * model.PricePer1K
		if model.OutputPricePer1K > 0 {
			charge.OutputRevenue = float64(compTk) / 1000.0 * model.OutputPricePer1K
		}
		if model.InputRatio > 0 {
			charge.InputRevenue *= model.InputRatio
		}
		if model.OutputRatio > 0 {
			charge.OutputRevenue *= model.OutputRatio
		}
		cacheWriteCost := model.CacheWriteCostPer1K
		if cacheWriteCost <= 0 {
			cacheWriteCost = model.InputCostPer1K
		}
		cacheReadCost := model.CacheReadCostPer1K
		if cacheReadCost <= 0 {
			cacheReadCost = model.InputCostPer1K * cacheRatio
		}
		charge.InputCost = float64(normalPromptTokens)/1000.0*model.InputCostPer1K + float64(charge.CacheWriteTokens)/1000.0*cacheWriteCost + float64(charge.CachedTokens)/1000.0*cacheReadCost
		charge.OutputCost = float64(compTk) / 1000.0 * model.OutputCostPer1K
		charge.TotalCost = charge.InputCost + charge.OutputCost
		charge.TotalRevenue = charge.InputRevenue + charge.OutputRevenue
	}
	charge.Profit = charge.TotalRevenue - charge.TotalCost
	return charge
}

func marketplaceImageBillableUnits(requestBody, responseBody []byte) float64 {
	var payload struct {
		Data []any `json:"data"`
		N    int   `json:"n"`
	}
	if len(responseBody) > 0 && json.Unmarshal(responseBody, &payload) == nil && len(payload.Data) > 0 {
		return float64(len(payload.Data))
	}
	payload = struct {
		Data []any `json:"data"`
		N    int   `json:"n"`
	}{}
	if len(requestBody) > 0 && json.Unmarshal(requestBody, &payload) == nil && payload.N > 0 {
		return float64(payload.N)
	}
	return 1
}

func marketplaceNumericField(data []byte, keys ...string) float64 {
	var payload map[string]any
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil {
		return 0
	}
	for _, key := range keys {
		if v, ok := payload[key]; ok {
			switch n := v.(type) {
			case float64:
				return n
			case int:
				return float64(n)
			}
		}
	}
	return 0
}

func marketplaceRequestTextLength(data []byte) int {
	var payload map[string]any
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil {
		return 0
	}
	for _, key := range []string{"input", "text", "prompt"} {
		if v, ok := payload[key]; ok {
			return len([]rune(openAIContentText(v)))
		}
	}
	return 0
}

func marketplaceBillDetailsCSV(items []shared.MarketplaceBillDetail) (string, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"date", "user_id", "username", "key_id", "model", "channel_id", "requests", "total_tokens", "total_cost", "total_revenue", "profit"}); err != nil {
		return "", err
	}
	for _, item := range items {
		if err := w.Write([]string{
			item.Date,
			sanitizeMarketplaceCSVIdentifier(item.UserID),
			redactMarketplaceSecretPatterns(item.Username),
			sanitizeMarketplaceCSVIdentifier(item.KeyID),
			redactMarketplaceSecretPatterns(item.Model),
			sanitizeMarketplaceCSVIdentifier(item.ChannelID),
			fmt.Sprintf("%d", item.Requests),
			fmt.Sprintf("%d", item.TotalTokens),
			fmt.Sprintf("%.6f", item.TotalCost),
			fmt.Sprintf("%.6f", item.TotalRevenue),
			fmt.Sprintf("%.6f", item.Profit),
		}); err != nil {
			return "", err
		}
	}
	w.Flush()
	return buf.String(), w.Error()
}

func classifyMarketplaceRequestError(statusCode int, message string) string {
	text := strings.ToLower(strings.TrimSpace(message))
	switch {
	case strings.Contains(text, "missing bearer") || strings.Contains(text, "invalid key") || strings.Contains(text, "key expired") || strings.Contains(text, "ip not allowed"):
		return "platform_auth"
	case strings.Contains(text, "model not found") || strings.Contains(text, "model mapping") || strings.Contains(text, "model not allowed"):
		return "model_mapping"
	case strings.Contains(text, "insufficient balance") || strings.Contains(text, "quota"):
		return "billing"
	case strings.Contains(text, "upstream returned 401") || strings.Contains(text, "upstream returned 403") || strings.Contains(text, "unauthorized"):
		return "upstream_auth"
	case strings.Contains(text, "upstream") || statusCode >= 500:
		return "upstream_error"
	case statusCode >= 400:
		return "client_request"
	default:
		return ""
	}
}

func normalizeMarketplaceRechargePlan(plan shared.MarketplaceRechargePlan) shared.MarketplaceRechargePlan {
	plan.Name = strings.TrimSpace(plan.Name)
	plan.Description = strings.TrimSpace(plan.Description)
	plan.Currency = strings.ToUpper(strings.TrimSpace(plan.Currency))
	if plan.Currency == "" {
		plan.Currency = "CNY"
	}
	if plan.CreditAmount <= 0 {
		plan.CreditAmount = plan.Amount + plan.BonusAmount
	}
	plan.Status = strings.ToLower(strings.TrimSpace(plan.Status))
	if plan.Status == "" {
		if plan.Enabled {
			plan.Status = "enabled"
		} else {
			plan.Status = "disabled"
		}
	}
	plan.Enabled = plan.Status != "disabled"
	return plan
}

func newMarketplaceRechargeOrder(userID string, plan shared.MarketplaceRechargePlan) shared.MarketplaceRechargeOrder {
	plan = normalizeMarketplaceRechargePlan(plan)
	if strings.TrimSpace(plan.ID) == "" {
		plan.ID = fmt.Sprintf("mktrp-%d", time.Now().UTC().UnixNano())
	}
	return shared.MarketplaceRechargeOrder{
		ID:            fmt.Sprintf("mktro-%d", time.Now().UTC().UnixNano()),
		UserID:        strings.TrimSpace(userID),
		PlanID:        plan.ID,
		PlanName:      plan.Name,
		Amount:        plan.Amount,
		BonusAmount:   plan.BonusAmount,
		CreditAmount:  plan.CreditAmount,
		PayableAmount: plan.Price,
		Currency:      plan.Currency,
		Status:        "pending",
		CreatedAt:     time.Now().UTC(),
	}
}

func normalizeMarketplaceRedeemCode(code shared.MarketplaceRedeemCode) shared.MarketplaceRedeemCode {
	code.Code = strings.ToUpper(strings.TrimSpace(code.Code))
	code.Status = strings.ToLower(strings.TrimSpace(code.Status))
	if code.MaxUses <= 0 {
		code.MaxUses = 1
	}
	if code.Status == "" {
		if code.Enabled {
			code.Status = "enabled"
		} else {
			code.Status = "disabled"
		}
	}
	code.Enabled = code.Status != "disabled"
	return code
}

func marketplaceRiskAllowsIP(settings shared.MarketplaceRiskSettings, clientIP string) error {
	if !settings.Enabled {
		return nil
	}
	clientIP = strings.TrimSpace(clientIP)
	for _, item := range settings.IPBlacklist {
		if strings.TrimSpace(item) == clientIP && clientIP != "" {
			return fmt.Errorf("ip blocked by risk control")
		}
	}
	return nil
}

func marketplaceRiskAllowsRequestBody(settings shared.MarketplaceRiskSettings, body []byte) error {
	if !settings.Enabled || len(settings.SensitiveWords) == 0 || len(body) == 0 {
		return nil
	}
	text := strings.ToLower(string(body))
	for _, word := range settings.SensitiveWords {
		word = strings.ToLower(strings.TrimSpace(word))
		if word != "" && strings.Contains(text, word) {
			return fmt.Errorf("request blocked by sensitive word")
		}
	}
	return nil
}

func marketplaceRiskAllowsCounters(settings shared.MarketplaceRiskSettings, recentFailures int, recentUserRequests int) error {
	if !settings.Enabled {
		return nil
	}
	if settings.MaxFailuresPerWindow > 0 && recentFailures >= settings.MaxFailuresPerWindow {
		return fmt.Errorf("too many recent failures")
	}
	if settings.MaxUserRequestsPerWindow > 0 && recentUserRequests >= settings.MaxUserRequestsPerWindow {
		return fmt.Errorf("abnormal user request volume")
	}
	return nil
}

func marketplaceKeyCanStartRequest(key shared.MarketplaceKey, clientIP string, recentTokens int64, requestTokens int64, now time.Time) error {
	if key.ID == "" || !key.Enabled {
		return fmt.Errorf("invalid key")
	}
	if !key.ExpiresAt.IsZero() && !now.Before(key.ExpiresAt) {
		return fmt.Errorf("key expired")
	}
	clientIP = strings.TrimSpace(clientIP)
	if len(key.IPAllowlist) > 0 {
		if !marketplaceIPAllowed(key.IPAllowlist, clientIP) {
			return fmt.Errorf("ip not allowed")
		}
	}
	if key.TokenQuota > 0 && key.TokenUsed+requestTokens > key.TokenQuota {
		return fmt.Errorf("quota exceeded")
	}
	if key.TPM > 0 && recentTokens+requestTokens > key.TPM {
		return fmt.Errorf("token rate limit exceeded")
	}
	return nil
}

func marketplaceKeyCanSpendMoney(key shared.MarketplaceKey, amount float64) error {
	if amount <= 0 || key.MoneyQuota <= 0 {
		return nil
	}
	if key.MoneyUsed+amount > key.MoneyQuota+0.0000001 {
		return fmt.Errorf("money quota exceeded")
	}
	return nil
}

func marketplaceIPAllowed(allowlist []string, clientIP string) bool {
	clientIP = strings.TrimSpace(clientIP)
	if len(allowlist) == 0 {
		return true
	}
	addr, addrErr := netip.ParseAddr(clientIP)
	for _, item := range allowlist {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == "*" {
			return true
		}
		if strings.EqualFold(item, clientIP) {
			return true
		}
		if prefix, err := netip.ParsePrefix(item); err == nil && addrErr == nil && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func marketplaceModelVisibleToAllowlist(resolved marketplaceModelMappingResolution, aliases []string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return true
	}
	if marketplaceModelAllowedByKey(allowlist, resolved) {
		return true
	}
	for _, alias := range aliases {
		aliasResolved := resolved
		aliasResolved.RequestedModel = alias
		if marketplaceModelAllowedByKey(allowlist, aliasResolved) {
			return true
		}
	}
	return false
}

func marketplaceModelVisibleByScope(model shared.MarketplaceModel, resolved marketplaceModelMappingResolution, group shared.MarketplaceUserGroup) bool {
	switch normalizeMarketplaceModelVisibility(model.VisibilityScope) {
	case "public":
		return true
	case "group":
		return group.ID != "" && group.Enabled && marketplaceModelVisibleToAllowlist(resolved, model.Aliases, group.ModelAllowlist)
	case "private":
		return false
	default:
		return true
	}
}

func marketplaceModelsVisibleToKey(models []shared.MarketplaceModel, key shared.MarketplaceKey, group shared.MarketplaceUserGroup) []shared.MarketplaceModel {
	out := make([]shared.MarketplaceModel, 0, len(models))
	for _, model := range models {
		if !model.Enabled {
			continue
		}
		resolved := marketplaceModelMappingResolution{RequestedModel: model.Name, InternalModel: model.Name, DisplayModel: model.DisplayName, UpstreamModel: firstNonEmpty(model.UpstreamModelName, model.Name)}
		if !marketplaceModelVisibleByScope(model, resolved, group) {
			continue
		}
		if !marketplaceModelVisibleToAllowlist(resolved, model.Aliases, key.ModelAllowlist) {
			continue
		}
		if group.ID != "" && group.Enabled && !marketplaceModelVisibleToAllowlist(resolved, model.Aliases, group.ModelAllowlist) {
			continue
		}
		out = append(out, model)
	}
	return out
}

func marketplaceModelsRoutableToKey(models []shared.MarketplaceModel, channels []shared.MarketplaceChannel, providers []shared.MarketplaceProvider, group shared.MarketplaceUserGroup) []shared.MarketplaceModel {
	availableChannels := availableMarketplaceChannels(channels, time.Now().UTC())
	providerByID := map[string]shared.MarketplaceProvider{}
	for _, provider := range providers {
		providerByID[provider.ID] = provider
	}
	out := make([]shared.MarketplaceModel, 0, len(models))
	for _, model := range models {
		resolved := marketplaceModelMappingResolution{
			RequestedModel: model.Name,
			InternalModel:  model.Name,
			DisplayModel:   model.DisplayName,
			UpstreamModel:  firstNonEmpty(model.UpstreamModelName, model.Name),
		}
		for _, ch := range availableChannels {
			if !marketplaceChannelServesModel(ch, model.Name, model.Name) {
				continue
			}
			if err := marketplaceUserGroupAllows(group, resolved, ch.ID); err != nil {
				continue
			}
			out = append(out, model)
			goto nextModel
		}
		if provider, ok := providerByID[model.ProviderID]; ok && provider.Enabled && strings.TrimSpace(provider.BaseURL) != "" && marketplaceUserGroupAllowsProviderFallback(group) {
			out = append(out, model)
		}
	nextModel:
	}
	return out
}

func marketplaceUserCatalogModels(models []shared.MarketplaceModel, key shared.MarketplaceKey, group shared.MarketplaceUserGroup, channels []shared.MarketplaceChannel, providers []shared.MarketplaceProvider) []shared.MarketplaceModel {
	return marketplaceModelsRoutableToKey(marketplaceModelsVisibleToKey(models, key, group), channels, providers, group)
}

func mergeMarketplaceUserGroups(base shared.MarketplaceUserGroup, groups []shared.MarketplaceUserGroup) shared.MarketplaceUserGroup {
	merged := base
	if merged.ID == "" && len(groups) > 0 {
		merged.ID = groups[0].ID
		merged.Name = groups[0].Name
		merged.Enabled = groups[0].Enabled
	}
	if merged.PriceRatio <= 0 {
		merged.PriceRatio = 1
	}
	for _, group := range groups {
		if group.ID == "" || !group.Enabled {
			continue
		}
		if merged.ID == "" {
			merged.ID = group.ID
		}
		if strings.TrimSpace(merged.Name) == "" {
			merged.Name = group.Name
		} else if strings.TrimSpace(group.Name) != "" && !strings.Contains(merged.Name, group.Name) {
			merged.Name += ", " + group.Name
		}
		merged.Enabled = true
		merged.ModelAllowlist = normalizeStringList(append(merged.ModelAllowlist, group.ModelAllowlist...))
		merged.ChannelAllowlist = normalizeStringList(append(merged.ChannelAllowlist, group.ChannelAllowlist...))
		if group.RateLimitPerMin > 0 && (merged.RateLimitPerMin == 0 || group.RateLimitPerMin < merged.RateLimitPerMin) {
			merged.RateLimitPerMin = group.RateLimitPerMin
		}
		if group.TPM > 0 && (merged.TPM == 0 || group.TPM < merged.TPM) {
			merged.TPM = group.TPM
		}
	}
	return merged
}

func marketplaceVisibleUserGroupsForUser(groups []shared.MarketplaceUserGroup, user shared.MarketplaceUser) []shared.MarketplaceUserGroup {
	byID := make(map[string]shared.MarketplaceUserGroup, len(groups))
	for _, group := range groups {
		if strings.TrimSpace(group.ID) == "" || !group.Enabled {
			continue
		}
		byID[group.ID] = group
	}
	ids := normalizeStringList(user.ModelGroupIDs)
	if len(ids) == 0 {
		groupID := strings.TrimSpace(user.GroupID)
		if groupID == "" {
			groupID = "default"
		}
		ids = []string{groupID}
	}
	out := make([]shared.MarketplaceUserGroup, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if group, ok := byID[id]; ok {
			out = append(out, group)
			seen[id] = true
		}
	}
	if len(out) == 0 {
		if group, ok := byID["default"]; ok {
			out = append(out, group)
		}
	}
	return out
}

func marketplaceVisibleRateGroupsForUser(groups []shared.MarketplaceRateGroup, user shared.MarketplaceUser) []shared.MarketplaceRateGroup {
	byID := make(map[string]shared.MarketplaceRateGroup, len(groups))
	for _, group := range groups {
		if strings.TrimSpace(group.ID) == "" || !group.Enabled {
			continue
		}
		byID[group.ID] = group
	}
	id := strings.TrimSpace(user.RateGroupID)
	if id == "" {
		id = "default"
	}
	if group, ok := byID[id]; ok {
		return []shared.MarketplaceRateGroup{group}
	}
	if group, ok := byID["default"]; ok {
		return []shared.MarketplaceRateGroup{group}
	}
	return []shared.MarketplaceRateGroup{}
}

func applyMarketplaceRateGroupToCharge(charge marketplaceUsageCharge, rateGroup shared.MarketplaceRateGroup) marketplaceUsageCharge {
	if rateGroup.ID == "" || !rateGroup.Enabled {
		return charge
	}
	inputRatio := rateGroup.InputRatio
	if inputRatio <= 0 {
		inputRatio = 1
	}
	outputRatio := rateGroup.OutputRatio
	if outputRatio <= 0 {
		outputRatio = 1
	}
	charge.InputRevenue *= inputRatio
	charge.OutputRevenue *= outputRatio
	if charge.BillingUnit != "token" {
		charge.UnitRevenue *= outputRatio
		charge.TotalRevenue *= outputRatio
	} else {
		charge.TotalRevenue = charge.InputRevenue + charge.OutputRevenue
	}
	charge.Profit = charge.TotalRevenue - charge.TotalCost
	return charge
}

func applyMarketplaceRateGroupToPrecharge(amount float64, rateGroup shared.MarketplaceRateGroup) float64 {
	if amount <= 0 || rateGroup.ID == "" || !rateGroup.Enabled {
		return amount
	}
	ratio := rateGroup.OutputRatio
	if ratio <= 0 {
		ratio = 1
	}
	return amount * ratio
}

func marketplaceUserGroupAllows(group shared.MarketplaceUserGroup, resolved marketplaceModelMappingResolution, channelID string) error {
	if group.ID == "" || !group.Enabled {
		return nil
	}
	if len(group.ModelAllowlist) > 0 && !marketplaceModelAllowedByKey(group.ModelAllowlist, resolved) {
		return fmt.Errorf("model not allowed by user group")
	}
	if len(group.ChannelAllowlist) > 0 {
		allowed := false
		for _, id := range group.ChannelAllowlist {
			if strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(channelID)) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("channel not allowed by user group")
		}
	}
	return nil
}

func marketplaceUserGroupAllowsProviderFallback(group shared.MarketplaceUserGroup) bool {
	return group.ID == "" || !group.Enabled || len(group.ChannelAllowlist) == 0
}

func applyMarketplaceUserGroupPriceRatio(charge marketplaceUsageCharge, group shared.MarketplaceUserGroup) marketplaceUsageCharge {
	ratio := group.PriceRatio
	if ratio <= 0 {
		return charge
	}
	charge.InputRevenue *= ratio
	charge.OutputRevenue *= ratio
	charge.TotalRevenue *= ratio
	charge.UnitRevenue *= ratio
	charge.Profit = charge.TotalRevenue - charge.TotalCost
	return charge
}

func marketplaceRegistrationAllowed(settings shared.MarketplaceRegistrationSettings, inviteCode string) error {
	if !settings.RegisterEnabled {
		return fmt.Errorf("registration disabled")
	}
	if settings.InviteRequired && strings.TrimSpace(inviteCode) == "" {
		return fmt.Errorf("invite code required")
	}
	return nil
}
