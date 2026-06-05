package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"marketplace/internal/shared"
)

func TestNormalizeMarketplaceChannelCreateDefaultsEnabledAndSerializesModels(t *testing.T) {
	ch := shared.MarketplaceChannel{
		Name:         " OpenAI ",
		ProviderType: " openai ",
		BaseURL:      " https://api.openai.com/v1/ ",
		Models:       []string{" gpt-4 ", "", "gpt-4", "gpt-4o"},
		ModelMapping: map[string]string{" gpt-4 ": " gpt-4-turbo ", "empty": ""},
		Weight:       0,
	}

	normalized, err := normalizeMarketplaceChannelPayload(ch, true)
	if err != nil {
		t.Fatalf("normalizeMarketplaceChannelPayload: %v", err)
	}
	if !normalized.Enabled {
		t.Fatalf("new channel should default to enabled")
	}
	if normalized.Name != "OpenAI" || normalized.ProviderType != "openai" || normalized.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("basic fields not normalized: %#v", normalized)
	}
	if !reflect.DeepEqual(normalized.Models, []string{"gpt-4", "gpt-4o"}) {
		t.Fatalf("models = %#v", normalized.Models)
	}
	if normalized.ModelMapping["gpt-4"] != "gpt-4-turbo" || len(normalized.ModelMapping) != 1 {
		t.Fatalf("model mapping = %#v", normalized.ModelMapping)
	}
	if normalized.ModelsJSON != `["gpt-4","gpt-4o"]` {
		t.Fatalf("ModelsJSON = %q", normalized.ModelsJSON)
	}
	if normalized.ModelMappingJSON != `{"gpt-4":"gpt-4-turbo"}` {
		t.Fatalf("ModelMappingJSON = %q", normalized.ModelMappingJSON)
	}
	if normalized.ModelOptions["gpt-4"].Type != "LLM" || !stringSliceContains(normalized.ModelOptions["gpt-4"].InputModalities, "text") || !stringSliceContains(normalized.ModelOptions["gpt-4"].OutputModalities, "text") {
		t.Fatalf("ModelOptions were not inferred for text model: %#v", normalized.ModelOptions)
	}
	if !strings.Contains(normalized.ModelOptionsJSON, "gpt-4") || !strings.Contains(normalized.ModelOptionsJSON, "input_modalities") {
		t.Fatalf("ModelOptionsJSON = %q", normalized.ModelOptionsJSON)
	}
	if normalized.Weight != 1 {
		t.Fatalf("weight = %d, want default 1", normalized.Weight)
	}
}

func TestMarketplaceUserDeleteUsesStoreErrorMappingContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceUserByID(")
	if start < 0 {
		t.Fatalf("handleMarketplaceUserByID missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"DeleteMarketplaceUser",
		"writeMarketplaceStoreErr(w, err)",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("user delete error mapping contract missing %s", token)
		}
	}
	if strings.Contains(fn, "writeErr(w, http.StatusInternalServerError, err.Error())") {
		t.Fatalf("user delete should not map store errors to 500")
	}
	if !strings.Contains(src, "strings.Contains(strings.ToLower(msg), \"cannot\")") {
		t.Fatalf("store error mapper should classify cannot-* validation errors")
	}
	if !strings.Contains(src, "strings.Contains(msg, \"已存在\")") || !strings.Contains(src, "strings.Contains(msg, \"必须\")") || !strings.Contains(src, "strings.Contains(msg, \"不能\")") {
		t.Fatalf("store error mapper should classify generic business validation errors")
	}
}

func TestMarketplaceSessionCreationErrorsAreHandledContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Server) mktSetSession(w http.ResponseWriter, r *http.Request, userID, username string, isAdmin bool) error",
		"if err := s.store.CreateMarketplaceSession(r.Context(), serverdb.MarketplaceSession{",
		"return err",
		"if err := s.mktSetSession(w, r, u.ID, u.Username, u.IsAdmin); err != nil",
		"writeErr(w, http.StatusInternalServerError, \"failed to create session\")",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace session creation error handling contract missing %s", token)
		}
	}
	if strings.Contains(src, "_ = s.store.CreateMarketplaceSession") {
		t.Fatalf("marketplace session creation errors must not be ignored")
	}
}

func TestMarketplaceRegisterHandlesSettingsReadErrorsContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceRegister(")
	if start < 0 {
		t.Fatalf("handleMarketplaceRegister missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"settings, err := s.store.GetMarketplaceRegistrationSettings(r.Context())",
		"writeErr(w, http.StatusInternalServerError, err.Error())",
		"marketplaceRegistrationAllowed(settings, p.InviteCode)",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("register settings error handling contract missing %s", token)
		}
	}
	if strings.Contains(fn, "settings, _ := s.store.GetMarketplaceRegistrationSettings") {
		t.Fatalf("register should not ignore registration settings read errors")
	}
}

func TestMarketplaceProfileHandlesSettingsReadErrorsContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceProfile(")
	if start < 0 {
		t.Fatalf("handleMarketplaceProfile missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"settings, err := s.store.GetMarketplaceUserSettings(r.Context(), ss.UserID)",
		"settings, err = s.store.GetMarketplaceUserSettings(r.Context(), ss.UserID)",
		"writeErr(w, http.StatusInternalServerError, err.Error())",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("profile settings error handling contract missing %s", token)
		}
	}
	if strings.Contains(fn, "settings, _ := s.store.GetMarketplaceUserSettings") {
		t.Fatalf("profile should not ignore user settings read errors")
	}
}

func TestMarketplaceBillsRequiresGETContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceBills(")
	if start < 0 {
		t.Fatalf("handleMarketplaceBills missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"if r.Method != http.MethodGet",
		"writeErr(w, http.StatusMethodNotAllowed, \"GET only\")",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("bills method contract missing %s", token)
		}
	}
}

func TestMarketplaceWebSocketAuthValidatesKeyAndUserContract(t *testing.T) {
	body, err := os.ReadFile("gateway.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceWebSocket(")
	if start < 0 {
		t.Fatalf("handleMarketplaceWebSocket missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"clientIP, _ := requestClientHost(r)",
		"marketplaceKeyCanStartRequest(key, clientIP, 0, 0, time.Now().UTC())",
		"user, err := s.store.GetMarketplaceUser(r.Context(), key.UserID)",
		"marketplaceUserCanStartRequest(user)",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("websocket auth contract missing %s", token)
		}
	}
}

func TestMarketplaceEffectivePolicyErrorsFailClosedContract(t *testing.T) {
	gatewayBody, err := os.ReadFile("gateway.go")
	if err != nil {
		t.Fatal(err)
	}
	serverBody, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	gateway := string(gatewayBody)
	server := string(serverBody)
	if !strings.Contains(gateway, "func (s *Server) marketplaceEffectiveUserPolicy(ctx context.Context, user shared.MarketplaceUser) (shared.MarketplaceUserGroup, shared.MarketplaceRateGroup, error)") {
		t.Fatalf("effective policy must return an error so callers can fail closed")
	}
	for _, forbidden := range []string{
		"userGroup, _ = s.marketplaceEffectiveUserPolicy",
		"userGroup, _ := s.marketplaceEffectiveUserPolicy",
		"userGroup, userRateGroup := s.marketplaceEffectiveUserPolicy",
		"group, _ := s.marketplaceEffectiveUserPolicy",
	} {
		if strings.Contains(gateway, forbidden) || strings.Contains(server, forbidden) {
			t.Fatalf("effective policy errors must not be ignored: %s", forbidden)
		}
	}
	for _, token := range []string{
		"policyErr != nil",
		"effective policy",
		"return effective, rateGroup, nil",
	} {
		if !strings.Contains(gateway, token) && !strings.Contains(server, token) {
			t.Fatalf("effective policy fail-closed contract missing %s", token)
		}
	}
}

func TestMarketplaceInterfaceAuditTaskListsEveryRegisteredRoute(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("../../docs/marketplace-interface-audit-task.md")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	seen := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		marker := `mux.HandleFunc("`
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		rest := line[idx+len(marker):]
		end := strings.Index(rest, `"`)
		if end < 0 {
			continue
		}
		route := rest[:end]
		if seen[route] {
			continue
		}
		seen[route] = true
		if !strings.Contains(string(doc), "`"+route+"`") {
			t.Fatalf("interface audit task is missing route %s", route)
		}
	}
	if len(seen) < 100 {
		t.Fatalf("registered route inventory unexpectedly small: %d", len(seen))
	}
	for _, token := range []string{"认证/权限", "输入校验", "事务/幂等", "敏感字段", "错误码", "缓存/刷新", "审计状态"} {
		if !strings.Contains(string(doc), token) {
			t.Fatalf("interface audit task missing checklist token %s", token)
		}
	}
}

func TestMarketplaceRuntimeDoesNotExposeRawPprofContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		`"net/http/pprof"`,
		`mux.Handle("/debug/pprof/`,
		`pprof.Profile`,
		`pprof.Trace`,
	} {
		if strings.Contains(src, token) {
			t.Fatalf("marketplace runtime must not expose raw pprof endpoint token %s", token)
		}
	}
}

func TestMarketplaceAuditEventsRequireAdminContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceAuditEvents(")
	if start < 0 {
		t.Fatalf("handleMarketplaceAuditEvents missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"ses := r.Context().Value(mktSessionKey).(marketplaceSession)",
		"if !ses.IsAdmin",
		"writeErr(w, http.StatusForbidden, \"admin required\")",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("audit events admin guard missing %s", token)
		}
	}
}

func TestMarketplaceChannelJSONAcceptsSubmittedAPIKey(t *testing.T) {
	var ch shared.MarketplaceChannel
	if err := json.Unmarshal([]byte(`{"name":"fast","provider_type":"openai","base_url":"https://api.example.com/v1","api_key":"sk-channel","models":["gpt-4o"]}`), &ch); err != nil {
		t.Fatalf("unmarshal channel: %v", err)
	}
	if ch.APIKey != "sk-channel" {
		t.Fatalf("APIKey = %q, want submitted secret", ch.APIKey)
	}
	if !ch.APIKeySet {
		t.Fatalf("APIKeySet should be true for submitted secret")
	}
}

func TestMarketplaceChannelJSONPreservesAPIKeySetWithoutSecret(t *testing.T) {
	var ch shared.MarketplaceChannel
	if err := json.Unmarshal([]byte(`{"id":"mktc-1","name":"fast","api_key_set":true}`), &ch); err != nil {
		t.Fatalf("unmarshal channel: %v", err)
	}
	if ch.APIKey != "" {
		t.Fatalf("APIKey should not be populated from api_key_set metadata")
	}
	if !ch.APIKeySet {
		t.Fatalf("APIKeySet should preserve response metadata")
	}
}

func TestMarketplaceChannelJSONDoesNotExposeAPIKey(t *testing.T) {
	ch := shared.MarketplaceChannel{ID: "mktc-1", Name: "fast", APIKey: "sk-secret", APIKeySet: true}
	body, err := json.Marshal(ch)
	if err != nil {
		t.Fatalf("marshal channel: %v", err)
	}
	text := string(body)
	if strings.Contains(text, "sk-secret") || strings.Contains(text, `"api_key":`) {
		t.Fatalf("serialized channel exposed secret: %s", text)
	}
	if !strings.Contains(text, "api_key_set") {
		t.Fatalf("serialized channel should expose api_key_set: %s", text)
	}
}

func TestNormalizeMarketplaceChannelUpdateCanPreserveEnabledAndSecret(t *testing.T) {
	existing := shared.MarketplaceChannel{APIKey: "sk-old", Enabled: true}
	raw := map[string]json.RawMessage{}
	body := []byte(`{"name":"fast","provider_type":"openai","base_url":"https://api.example.com/v1","models":["gpt-4o"],"api_key":""}`)
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	var ch shared.MarketplaceChannel
	if err := json.Unmarshal(body, &ch); err != nil {
		t.Fatalf("unmarshal channel: %v", err)
	}
	if _, ok := raw["api_key"]; !ok || strings.TrimSpace(ch.APIKey) == "" {
		ch.APIKey = existing.APIKey
	}
	if _, ok := raw["enabled"]; !ok {
		ch.Enabled = existing.Enabled
	}
	ch, err := normalizeMarketplaceChannelPayload(ch, false)
	if err != nil {
		t.Fatalf("normalize update: %v", err)
	}
	if ch.APIKey != "sk-old" || !ch.Enabled {
		t.Fatalf("update should preserve secret and enabled state: %#v", ch)
	}
}

func TestMarketplaceChannelJSONAcceptsAdvancedRoutingFields(t *testing.T) {
	var ch shared.MarketplaceChannel
	body := []byte(`{"name":"fast","provider_type":"openai","base_url":"https://api.example.com/v1","api_key":"sk-main","api_keys":["sk-a"," sk-b ",""],"api_key_mode":"polling","models":["gpt-4o"],"model_mapping":{"chat":"gpt-4o"},"status_code_mapping":{"429":503},"param_override":{"temperature":0.2},"header_override":{"X-Test":"yes"},"tags":["prod"," fast "],"remark":" primary "}`)
	if err := json.Unmarshal(body, &ch); err != nil {
		t.Fatalf("unmarshal channel: %v", err)
	}
	if ch.APIKey != "sk-main" || len(ch.APIKeys) != 3 || ch.APIKeys[1] != " sk-b " {
		t.Fatalf("submitted keys not captured: key=%q keys=%#v", ch.APIKey, ch.APIKeys)
	}
	if ch.APIKeyMode != "polling" || ch.StatusCodeMapping["429"] != 503 || ch.ParamOverride["temperature"] == nil || ch.HeaderOverride["X-Test"] != "yes" {
		t.Fatalf("advanced fields not captured: %#v", ch)
	}
	if ch.Tags[1] != " fast " || ch.Remark != " primary " {
		t.Fatalf("metadata fields not captured: tags=%#v remark=%q", ch.Tags, ch.Remark)
	}
}

func TestNormalizeMarketplaceChannelAdvancedFields(t *testing.T) {
	ch := shared.MarketplaceChannel{
		Name:              "fast",
		ProviderType:      "openai",
		BaseURL:           "https://api.example.com/v1",
		APIKeys:           []string{" sk-a ", "", "sk-a", "sk-b"},
		APIKeyMode:        "polling",
		Models:            []string{"gpt-4o"},
		StatusCodeMapping: map[string]int{" 429 ": 503, "bad": 0},
		ParamOverride:     map[string]any{" temperature ": 0.2, "stream": true, "empty": ""},
		HeaderOverride:    map[string]string{" X-Test ": " yes ", "Authorization": "Bearer bad", "blank": ""},
		Tags:              []string{" prod ", "", "prod", "edge"},
		Remark:            "  main channel  ",
	}
	got, err := normalizeMarketplaceChannelPayload(ch, true)
	if err != nil {
		t.Fatalf("normalize channel: %v", err)
	}
	if !reflect.DeepEqual(got.APIKeys, []string{"sk-a", "sk-b"}) {
		t.Fatalf("APIKeys = %#v", got.APIKeys)
	}
	if !got.APIKeySet {
		t.Fatalf("APIKeySet should be true when multi keys are present")
	}
	if got.APIKeyMode != "polling" {
		t.Fatalf("APIKeyMode = %q", got.APIKeyMode)
	}
	if got.StatusCodeMapping["429"] != 503 || len(got.StatusCodeMapping) != 1 {
		t.Fatalf("StatusCodeMapping = %#v", got.StatusCodeMapping)
	}
	if _, ok := got.ParamOverride["stream"]; ok {
		t.Fatalf("stream override should be dropped: %#v", got.ParamOverride)
	}
	if got.ParamOverride["temperature"] == nil || len(got.ParamOverride) != 1 {
		t.Fatalf("ParamOverride = %#v", got.ParamOverride)
	}
	if _, ok := got.HeaderOverride["Authorization"]; ok {
		t.Fatalf("authorization header override should be dropped: %#v", got.HeaderOverride)
	}
	if got.HeaderOverride["X-Test"] != "yes" || len(got.HeaderOverride) != 1 {
		t.Fatalf("HeaderOverride = %#v", got.HeaderOverride)
	}
	if !reflect.DeepEqual(got.Tags, []string{"prod", "edge"}) || got.Remark != "main channel" {
		t.Fatalf("metadata not normalized: tags=%#v remark=%q", got.Tags, got.Remark)
	}
	if got.ChannelInfo.MultiKeySize != 2 || !got.ChannelInfo.IsMultiKey || got.ChannelInfo.MultiKeyMode != "polling" {
		t.Fatalf("ChannelInfo = %#v", got.ChannelInfo)
	}
}

func TestMarketplaceChannelSelectAPIKeyUsesMode(t *testing.T) {
	ch := shared.MarketplaceChannel{APIKey: "sk-main", APIKeys: []string{"sk-a", "sk-b"}, APIKeyMode: "polling", SuccessCount: 3, FailureCount: 1}
	if got := marketplaceChannelAPIKey(ch); got != "sk-a" {
		t.Fatalf("polling key = %q, want sk-a", got)
	}
	ch.APIKeys = nil
	if got := marketplaceChannelAPIKey(ch); got != "sk-main" {
		t.Fatalf("fallback key = %q, want sk-main", got)
	}
}

func TestMarketplaceChannelSelectAPIKeySkipsDisabledState(t *testing.T) {
	ch := shared.MarketplaceChannel{APIKeyMode: "polling", APIKeys: []string{"sk-a", "sk-b"}, APIKeyStates: []shared.MarketplaceChannelAPIKeyState{
		{Index: 0, Preview: "sk-a", Enabled: false, FailureCount: 3, DisabledReason: "401 unauthorized"},
		{Index: 1, Preview: "sk-b", Enabled: true},
	}}
	if got := marketplaceChannelAPIKey(ch); got != "sk-b" {
		t.Fatalf("selected key = %q, want sk-b", got)
	}
	refreshMarketplaceChannelAPIKeyInfo(&ch)
	if ch.ChannelInfo.MultiKeyStatusList["disabled"] != 1 || ch.ChannelInfo.MultiKeyStatusList["available"] != 1 {
		t.Fatalf("multi key stats = %#v", ch.ChannelInfo.MultiKeyStatusList)
	}
}

func TestMarketplaceChannelSelectAPIKeyDoesNotFallbackWhenAllMultiKeysDisabled(t *testing.T) {
	ch := shared.MarketplaceChannel{APIKey: "sk-main", APIKeys: []string{"sk-a", "sk-b"}, APIKeyStates: []shared.MarketplaceChannelAPIKeyState{
		{Index: 0, Preview: "sk-a", Enabled: false, DisabledReason: "401 unauthorized"},
		{Index: 1, Preview: "sk-b", Enabled: false, DisabledReason: "403 forbidden"},
	}}
	if got := marketplaceChannelAPIKey(ch); got != "" {
		t.Fatalf("all disabled multi-key channel should not fall back to main key, got %q", got)
	}
	if marketplaceChannelHasAvailableAPIKey(ch) {
		t.Fatalf("channel should not report available key when all multi keys are disabled")
	}
}

func TestMarketplaceChannelDisabledAPIKeyRecoversAfterCooldown(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{APIKeyMode: "polling", APIKeys: []string{"sk-a", "sk-b"}, APIKeyStates: []shared.MarketplaceChannelAPIKeyState{
		{Index: 0, Preview: "sk-a", Enabled: false, FailureCount: 1, DisabledReason: "401 unauthorized", DisabledAt: now.Add(-10 * time.Minute)},
		{Index: 1, Preview: "sk-b", Enabled: true},
	}}

	recovered := marketplaceChannelWithRecoveredAPIKeys(ch, now, 5*time.Minute)

	if !recovered.APIKeyStates[0].Enabled || recovered.APIKeyStates[0].FailureCount != 0 || recovered.APIKeyStates[0].DisabledReason != "" || !recovered.APIKeyStates[0].DisabledAt.IsZero() {
		t.Fatalf("disabled key was not recovered: %#v", recovered.APIKeyStates[0])
	}
	if got := marketplaceAvailableChannelAPIKeys(recovered); !reflect.DeepEqual(got, []string{"sk-a", "sk-b"}) {
		t.Fatalf("available keys = %#v", got)
	}
}

func TestMarketplaceChannelDisabledAPIKeyStaysDisabledDuringCooldown(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{APIKeyMode: "polling", APIKeys: []string{"sk-a", "sk-b"}, APIKeyStates: []shared.MarketplaceChannelAPIKeyState{
		{Index: 0, Preview: "sk-a", Enabled: false, FailureCount: 1, DisabledReason: "401 unauthorized", DisabledAt: now.Add(-time.Minute)},
		{Index: 1, Preview: "sk-b", Enabled: true},
	}}

	recovered := marketplaceChannelWithRecoveredAPIKeys(ch, now, 5*time.Minute)

	if recovered.APIKeyStates[0].Enabled {
		t.Fatalf("disabled key should stay disabled during cooldown: %#v", recovered.APIKeyStates[0])
	}
	if got := marketplaceAvailableChannelAPIKeys(recovered); !reflect.DeepEqual(got, []string{"sk-b"}) {
		t.Fatalf("available keys = %#v", got)
	}
}

func TestMarketplaceChannelSelectionStrategies(t *testing.T) {
	channels := []shared.MarketplaceChannel{
		{ID: "low-weight", Enabled: true, BaseURL: "https://low.example/v1", HealthStatus: "healthy", Priority: 10, Weight: 1},
		{ID: "high-weight", Enabled: true, BaseURL: "https://weight.example/v1", HealthStatus: "healthy", Priority: 1, Weight: 100},
		{ID: "middle", Enabled: true, BaseURL: "https://middle.example/v1", HealthStatus: "healthy", Priority: 5, Weight: 5},
	}
	priorityOnly := orderMarketplaceChannelsByStrategy(channels, "priority_only", "gpt-4o")
	if got := []string{priorityOnly[0].ID, priorityOnly[1].ID, priorityOnly[2].ID}; !reflect.DeepEqual(got, []string{"low-weight", "middle", "high-weight"}) {
		t.Fatalf("priority_only order = %#v", got)
	}
	weighted := orderMarketplaceChannelsByStrategy(channels, "weighted", "gpt-4o")
	if weighted[0].ID != "high-weight" {
		t.Fatalf("weighted should prefer largest weight first, got %#v", weighted)
	}
	rr1 := orderMarketplaceChannelsByStrategy(channels, "round_robin", "gpt-4o")
	rr2 := orderMarketplaceChannelsByStrategy(channels, "round_robin", "gpt-4o")
	if len(rr1) != 3 || len(rr2) != 3 || rr1[0].ID == rr2[0].ID {
		t.Fatalf("round_robin should rotate first channel: rr1=%#v rr2=%#v", rr1, rr2)
	}
}

func TestApplyMarketplaceChannelRequestOverrides(t *testing.T) {
	body := []byte(`{"model":"gpt-4o","temperature":1,"stream":true}`)
	ch := shared.MarketplaceChannel{ParamOverride: map[string]any{"temperature": 0.2, "max_tokens": 128}, HeaderOverride: map[string]string{"X-Trace": "on"}, StatusCodeMapping: map[string]int{"429": 503}}
	out := applyMarketplaceChannelParamOverride(body, ch.ParamOverride)
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("unmarshal overridden body: %v", err)
	}
	if payload["temperature"].(float64) != 0.2 || payload["max_tokens"].(float64) != 128 {
		t.Fatalf("payload override failed: %#v", payload)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	applyMarketplaceChannelHeaderOverride(req.Header, ch.HeaderOverride)
	if req.Header.Get("X-Trace") != "on" {
		t.Fatalf("header override missing: %#v", req.Header)
	}
	if got := marketplaceMappedStatusCode(ch.StatusCodeMapping, 429); got != 503 {
		t.Fatalf("mapped status = %d", got)
	}
}

func TestMarketplaceResponseHeaderPassthroughFiltersSensitiveHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("X-Request-Id", "req-upstream")
	src.Set("X-RateLimit-Remaining-Requests", "42")
	src.Set("Set-Cookie", "session=secret")
	src.Set("Authorization", "Bearer secret")
	src.Set("Connection", "keep-alive")
	dst := http.Header{}
	copyMarketplaceResponseHeaders(dst, src, true, []string{"x-request-id", "x-ratelimit-remaining-requests", "set-cookie"})
	if dst.Get("X-Request-Id") != "req-upstream" || dst.Get("X-RateLimit-Remaining-Requests") != "42" {
		t.Fatalf("allowed headers missing: %#v", dst)
	}
	if dst.Get("Set-Cookie") != "" || dst.Get("Authorization") != "" || dst.Get("Connection") != "" {
		t.Fatalf("sensitive headers must not pass through: %#v", dst)
	}
	disabled := http.Header{}
	copyMarketplaceResponseHeaders(disabled, src, false, []string{"x-request-id"})
	if disabled.Get("X-Request-Id") != "" {
		t.Fatalf("disabled passthrough should not copy upstream headers: %#v", disabled)
	}
}

func TestMarketplaceChannelJSONDoesNotExposeMultiKeys(t *testing.T) {
	ch := shared.MarketplaceChannel{ID: "mktc-1", Name: "fast", APIKey: "sk-secret", APIKeys: []string{"sk-a", "sk-b"}, APIKeySet: true}
	body, err := json.Marshal(ch)
	if err != nil {
		t.Fatalf("marshal channel: %v", err)
	}
	text := string(body)
	if strings.Contains(text, "sk-secret") || strings.Contains(text, "sk-a") || strings.Contains(text, "api_keys") {
		t.Fatalf("serialized channel exposed secrets: %s", text)
	}
	if !strings.Contains(text, "api_key_set") {
		t.Fatalf("serialized channel should expose api_key_set: %s", text)
	}
}

func TestNormalizeMarketplaceChannelCreateAllowsModelSyncLater(t *testing.T) {
	got, err := normalizeMarketplaceChannelPayload(shared.MarketplaceChannel{
		Name:         "empty",
		ProviderType: "openai",
		BaseURL:      "https://api.example/v1",
	}, true)
	if err != nil {
		t.Fatalf("empty model channel should be allowed for later sync: %v", err)
	}
	if got.Models == nil || len(got.Models) != 0 {
		t.Fatalf("models = %#v, want empty normalized list", got.Models)
	}
}

func TestBuildMarketplaceModelsForImportNormalizesAndDeduplicates(t *testing.T) {
	models := buildMarketplaceModelsForImport(marketplaceModelImportRequest{
		ProviderID:       "provider-1",
		RateGroupID:      "rate-basic",
		Type:             "llm",
		InputPricePer1K:  0.01,
		OutputPricePer1K: 0.03,
		InputCostPer1K:   0.004,
		OutputCostPer1K:  0.012,
		Models:           []string{" gpt-4o ", "", "GPT-4O", "text-embedding-3-small"},
	})

	if len(models) != 2 {
		t.Fatalf("models = %#v", models)
	}
	if models[0].Name != "gpt-4o" || models[0].DisplayName != "gpt-4o" || models[0].ProviderID != "provider-1" || models[0].RateGroupID != "rate-basic" {
		t.Fatalf("first model = %#v", models[0])
	}
	if models[0].Type != "llm" || models[0].InputPricePer1K != 0.01 || models[0].OutputPricePer1K != 0.03 || models[0].InputCostPer1K != 0.004 || models[0].OutputCostPer1K != 0.012 || !models[0].Enabled {
		t.Fatalf("first model pricing/type = %#v", models[0])
	}
	if models[1].Name != "text-embedding-3-small" {
		t.Fatalf("second model = %#v", models[1])
	}
}

func TestBuildMarketplaceModelsForImportDefaultsType(t *testing.T) {
	models := buildMarketplaceModelsForImport(marketplaceModelImportRequest{Models: []string{"qwen"}})
	if len(models) != 1 || models[0].Type != "LLM" || !models[0].Enabled {
		t.Fatalf("models = %#v", models)
	}
}

func TestBuildMarketplaceModelsForImportCarriesCommercialMetadata(t *testing.T) {
	models := buildMarketplaceModelsForImport(marketplaceModelImportRequest{
		Models:          []string{"gpt-4o"},
		ProviderID:      "provider-openai",
		VisibilityScope: "group",
		CapabilityTags:  []string{"chat", "vision", "chat"},
		DefaultParams:   map[string]any{"temperature": 0.2, "stream": true},
	})
	if len(models) != 1 {
		t.Fatalf("models = %#v", models)
	}
	got := models[0]
	if got.ProviderID != "provider-openai" || got.VisibilityScope != "group" {
		t.Fatalf("commercial scope not preserved: %#v", got)
	}
	for _, tag := range []string{"chat", "vision", "input:text", "output:text"} {
		if !stringSliceContains(got.CapabilityTags, tag) {
			t.Fatalf("capability tags missing %s: %#v", tag, got.CapabilityTags)
		}
	}
	if _, ok := got.DefaultParams["stream"]; ok || got.DefaultParams["temperature"] == nil {
		t.Fatalf("default params not sanitized: %#v", got.DefaultParams)
	}
}

func TestMarketplaceModelCapabilityMetadataContract(t *testing.T) {
	m := shared.MarketplaceModel{
		Name:                 "gpt-4o",
		Type:                 "vision",
		ContextLength:        128000,
		MaxOutputTokens:      4096,
		SupportsVision:       true,
		SupportsFunctionCall: true,
		SupportsJSONMode:     true,
		SupportsStream:       true,
		CapabilityTags:       []string{"vision", "tool", "json"},
		VisibilityScope:      "group",
		DefaultParams:        map[string]any{"temperature": 0.2, "max_tokens": 1024},
	}
	if m.ContextLength != 128000 || m.MaxOutputTokens != 4096 || !m.SupportsVision || !m.SupportsFunctionCall || !m.SupportsJSONMode || !m.SupportsStream {
		t.Fatalf("model capability metadata contract = %#v", m)
	}
	if len(m.CapabilityTags) != 3 || m.VisibilityScope != "group" || m.DefaultParams["temperature"] == nil {
		t.Fatalf("model operating metadata contract = %#v", m)
	}
}

func TestNormalizeMarketplaceModelOperatingFields(t *testing.T) {
	model, err := normalizeMarketplaceModelPayload(shared.MarketplaceModel{
		Name:            " gpt-4o ",
		CapabilityTags:  []string{" vision ", "", "VISION", "tools"},
		VisibilityScope: " tenant ",
		DefaultParams:   map[string]any{"temperature": 0.2, "stream": true, "max_tokens": 1024},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"vision", "tools", "input:text", "input:image", "output:text"} {
		if !stringSliceContains(model.CapabilityTags, tag) {
			t.Fatalf("normalized model metadata missing %s: %#v", tag, model)
		}
	}
	if model.VisibilityScope != "group" {
		t.Fatalf("normalized model metadata = %#v", model)
	}
	if _, ok := model.DefaultParams["stream"]; ok || model.DefaultParams["temperature"] == nil {
		t.Fatalf("default params should drop unsafe runtime fields: %#v", model.DefaultParams)
	}
}

func TestValidateMarketplaceModelIdentityRejectsNameAndAliasConflicts(t *testing.T) {
	existing := []shared.MarketplaceModel{
		{ID: "m1", Name: "qwen", DisplayName: "Qwen", Aliases: []string{"chat-free"}},
		{ID: "m2", Name: "gpt-4o", DisplayName: "GPT-4o", Aliases: []string{"chat-pro"}},
	}
	cases := []shared.MarketplaceModel{
		{ID: "new", Name: "qwen"},
		{ID: "new", Name: "chat-free"},
		{ID: "new", Name: "new-model", Aliases: []string{"GPT-4o"}},
		{ID: "new", Name: "new-model", Aliases: []string{"chat-pro"}},
	}
	for _, item := range cases {
		if err := validateMarketplaceModelIdentity(existing, item); err == nil {
			t.Fatalf("expected conflict for %#v", item)
		}
	}
	if err := validateMarketplaceModelIdentity(existing, shared.MarketplaceModel{ID: "m1", Name: "qwen", DisplayName: "Qwen", Aliases: []string{"chat-free", "chat-qwen"}}); err != nil {
		t.Fatalf("same model update should be allowed: %v", err)
	}
	if err := validateMarketplaceModelIdentity(existing, shared.MarketplaceModel{ID: "new", Name: "glm", DisplayName: "GLM", Aliases: []string{"chat-glm"}}); err != nil {
		t.Fatalf("non-conflicting model rejected: %v", err)
	}
}

func TestMarketplaceModelBatchRequestContract(t *testing.T) {
	inputPrice := 0.01
	outputPrice := 0.03
	req := marketplaceModelBatchRequest{IDs: []string{"m1", "m2"}, Enabled: boolPtr(true), InputPricePer1K: &inputPrice, OutputPricePer1K: &outputPrice, BillingUnit: "token"}
	if len(req.IDs) != 2 || req.Enabled == nil || !*req.Enabled || req.InputPricePer1K == nil || req.OutputPricePer1K == nil || req.BillingUnit != "token" {
		t.Fatalf("batch request contract = %#v", req)
	}
}

func TestMarketplacePlaygroundResultContract(t *testing.T) {
	result := marketplacePlaygroundResult{
		Model:             "gpt-4o",
		KeyID:             "mktk-user",
		KeyName:           "测试 Key",
		RequestID:         "mktrq-play-1",
		UpstreamRequestID: "upstream-42",
		ChannelID:         "ch-fast",
		ElapsedMs:         123,
		PromptTokens:      11,
		CompletionTokens:  7,
		TotalTokens:       18,
		Spend:             0.003,
		Stream:            true,
		ToolTest:          true,
	}
	if result.Model == "" || result.KeyID == "" || result.KeyName == "" || result.RequestID == "" || result.UpstreamRequestID == "" || result.ChannelID == "" || result.ElapsedMs <= 0 || result.TotalTokens != 18 || result.Spend <= 0 || !result.Stream || !result.ToolTest {
		t.Fatalf("playground result contract = %#v", result)
	}
}

func TestBuildMarketplacePlaygroundRequestIncludesToolsAndStream(t *testing.T) {
	req := marketplacePlaygroundRequest{
		Model:        "gpt-4o",
		KeyID:        "mktk-user",
		SystemPrompt: "sys",
		Prompt:       "latest",
		Messages: []marketplacePlaygroundMessage{
			{Role: "user", Content: "first"},
			{Role: "assistant", Content: "second"},
			{Role: "user", Content: "latest"},
		},
		Temperature: 0.2,
		MaxTokens:   64,
		Stream:      true,
		ToolTest:    true,
	}
	body := buildMarketplacePlaygroundRequestBody(req)
	text := string(body)
	if !strings.Contains(text, `"stream":true`) || !strings.Contains(text, `"tools"`) || !strings.Contains(text, `"max_tokens":64`) {
		t.Fatalf("body = %s", text)
	}
	if !strings.Contains(text, `"content":"first"`) || !strings.Contains(text, `"role":"assistant"`) || !strings.Contains(text, `"content":"latest"`) {
		t.Fatalf("playground history was not forwarded as messages: %s", text)
	}
	if strings.Contains(text, "mktk-user") {
		t.Fatalf("gateway request body leaked marketplace key id: %s", text)
	}
}

func TestMarketplacePlaygroundErrorResponseKeepsDiagnostics(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-Id", "mktrq-play-1")
	rec.Header().Set("X-Cqyd-Upstream-Request-Id", "upstream-42")
	rec.WriteHeader(http.StatusUnauthorized)
	_, _ = rec.Write([]byte(`{"error":{"message":"missing bearer token","type":"invalid_request_error"}}`))

	status, payload := marketplacePlaygroundErrorResponse(rec.Code, rec.Header(), rec.Body.Bytes())
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d", status)
	}
	if payload.RequestID != "mktrq-play-1" || payload.UpstreamRequestID != "upstream-42" {
		t.Fatalf("diagnostics = %#v", payload)
	}
	if payload.ErrorType != "invalid_request_error" || !strings.Contains(payload.Message, "渠道缺少上游密钥") {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestMarketplaceRequestLogContract(t *testing.T) {
	log := shared.MarketplaceRequestLog{
		RequestID:          "req-1",
		UserID:             "user-1",
		KeyID:              "key-1",
		Model:              "gpt-4o",
		ChannelID:          "ch-1",
		ChannelName:        "主渠道",
		ProviderID:         "p-1",
		ProviderName:       "OpenAI",
		UserGroupID:        "grp-pro",
		UserGroupName:      "专业版",
		ClientIP:           "203.0.113.8",
		Stream:             true,
		RetryCount:         2,
		Phase:              "attempt",
		AttemptIndex:       1,
		RouteReason:        "channel",
		UpstreamStatusCode: 502,
		APIKeyIndex:        0,
		PrechargeStatus:    "charged",
		SettlementStatus:   "refunded",
		StatusCode:         502,
		ElapsedMs:          321,
		ErrorMessage:       "upstream returned 502",
	}
	if log.RequestID == "" || log.UserID == "" || log.KeyID == "" || log.Model == "" || log.ChannelID == "" || log.ChannelName == "" || log.ProviderID == "" || log.ProviderName == "" || log.UserGroupID == "" || log.UserGroupName == "" || log.ClientIP == "" || !log.Stream || log.RetryCount != 2 || log.Phase != "attempt" || log.AttemptIndex != 1 || log.RouteReason == "" || log.UpstreamStatusCode != 502 || log.APIKeyIndex != 0 || log.PrechargeStatus == "" || log.SettlementStatus == "" || log.StatusCode != 502 || log.ElapsedMs <= 0 || log.ErrorMessage == "" {
		t.Fatalf("request log contract = %#v", log)
	}
}

func TestMarketplaceRequestLogFilterContract(t *testing.T) {
	stream := true
	filter := marketplaceRequestLogFilter{UserID: "user-1", Model: "gpt-4o", ChannelID: "ch-1", RequestID: "mktrq-1", ErrorType: "upstream_auth", Stream: &stream, StatusCode: 500, Limit: 20, Offset: 40}
	if filter.UserID == "" || filter.Model == "" || filter.ChannelID == "" || filter.RequestID == "" || filter.ErrorType == "" || filter.Stream == nil || !*filter.Stream || filter.StatusCode != 500 || filter.Limit != 20 || filter.Offset != 40 {
		t.Fatalf("request log filter = %#v", filter)
	}
}

func TestMarketplaceAuditEventPayload(t *testing.T) {
	event := marketplaceAuditEvent("marketplace.model.update", "marketplace_model", "m1", map[string]any{"field": "price"})
	if event.Action != "marketplace.model.update" || event.ResourceType != "marketplace_model" || event.ResourceID != "m1" || !strings.Contains(event.DetailJSON, "price") {
		t.Fatalf("audit event = %#v", event)
	}
}

func TestMarketplaceKeyListSanitizationHidesFullSecret(t *testing.T) {
	full := "cqyd-mkt-abcdefghijklmnopqrstuvwxyz123456"
	key := sanitizeMarketplaceKeyForList(shared.MarketplaceKey{ID: "mktk-1", KeyValue: full})
	if key.KeyValue != "" {
		t.Fatalf("list response should not expose full key: %#v", key)
	}
	if key.KeyPreview == "" || key.KeyPreview == full || strings.Contains(key.KeyPreview, "mnopqrstuvwxyz") {
		t.Fatalf("key preview should be masked and non-reconstructable: %#v", key)
	}
}

func TestMarketplaceKeyUpdatePreservesExistingOwner(t *testing.T) {
	existing := shared.MarketplaceKey{ID: "mktk-1", UserID: "mktu-owner", Name: "old", Enabled: true, TokenQuota: 100}
	submitted := shared.MarketplaceKey{Name: "new", Enabled: false, TokenQuota: 200}
	got := marketplaceKeyUpdatePayload(existing, submitted)
	if got.ID != existing.ID || got.UserID != existing.UserID {
		t.Fatalf("owner/id changed: %#v", got)
	}
	if got.Name != "new" || got.Enabled || got.TokenQuota != 200 {
		t.Fatalf("submitted fields not preserved: %#v", got)
	}
}

func TestMarketplaceAuditEventRedactsSensitiveDetails(t *testing.T) {
	event := marketplaceAuditEvent("marketplace.channel.update", "marketplace_channel", "ch-1", map[string]any{
		"api_key":       "sk-live-secret",
		"authorization": "Bearer cqyd-mkt-secret",
		"request_body":  map[string]any{"token": "tok-secret", "model": "gpt-4o"},
	})
	if strings.Contains(event.DetailJSON, "sk-live-secret") || strings.Contains(event.DetailJSON, "cqyd-mkt-secret") || strings.Contains(event.DetailJSON, "tok-secret") {
		t.Fatalf("audit detail leaked secret: %s", event.DetailJSON)
	}
	if !strings.Contains(event.DetailJSON, "gpt-4o") || !strings.Contains(event.DetailJSON, "[REDACTED]") {
		t.Fatalf("audit detail should preserve safe fields and mark redactions: %s", event.DetailJSON)
	}
}

func TestMarketplaceAuditEventRedactsSecretPatternsInStringValues(t *testing.T) {
	event := marketplaceAuditEvent("marketplace.channel.test", "marketplace_channel", "ch-1", map[string]any{
		"message": "upstream failed with Authorization: Bearer sk-live-secret and key cqyd-mkt-abcdefghijklmnopqrstuvwxyz123456",
		"safe":    "gpt-4o",
	})
	if strings.Contains(event.DetailJSON, "sk-live-secret") || strings.Contains(event.DetailJSON, "cqyd-mkt-abcdefghijklmnopqrstuvwxyz123456") {
		t.Fatalf("audit detail leaked secret pattern: %s", event.DetailJSON)
	}
	if !strings.Contains(event.DetailJSON, "gpt-4o") || !strings.Contains(event.DetailJSON, "[REDACTED]") {
		t.Fatalf("audit detail should redact only sensitive patterns: %s", event.DetailJSON)
	}
}

func TestMarketplaceRegistrationPolicy(t *testing.T) {
	settings := shared.MarketplaceRegistrationSettings{RegisterEnabled: false}
	if err := marketplaceRegistrationAllowed(settings, ""); err == nil {
		t.Fatalf("disabled registration should be rejected")
	}
	settings = shared.MarketplaceRegistrationSettings{RegisterEnabled: true, InviteRequired: true}
	if err := marketplaceRegistrationAllowed(settings, ""); err == nil {
		t.Fatalf("missing invite should be rejected")
	}
	if err := marketplaceRegistrationAllowed(settings, "INVITE-1"); err != nil {
		t.Fatalf("invite should allow registration: %v", err)
	}
}

func TestMarketplaceLoginPasswordVerificationUsesBcryptContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func verifyPassword(")
	if start < 0 {
		t.Fatalf("verifyPassword missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	if !strings.Contains(fn, "bcrypt.CompareHashAndPassword") {
		t.Fatalf("control verifyPassword must support bcrypt hashes")
	}
	if !strings.Contains(fn, "legacyMarketplaceSHA256PasswordHash") {
		t.Fatalf("control verifyPassword must keep legacy sha256 compatibility during migration")
	}
}

func TestMarketplaceRiskPolicyBlocksBlacklistAndSensitiveWords(t *testing.T) {
	settings := shared.MarketplaceRiskSettings{
		Enabled:        true,
		IPBlacklist:    []string{"203.0.113.9"},
		SensitiveWords: []string{"泄露密钥", "drop table"},
	}
	if err := marketplaceRiskAllowsIP(settings, "203.0.113.9"); err == nil {
		t.Fatalf("expected blacklisted IP to be blocked")
	}
	if err := marketplaceRiskAllowsIP(settings, "203.0.113.10"); err != nil {
		t.Fatalf("unexpected IP block: %v", err)
	}
	if err := marketplaceRiskAllowsRequestBody(settings, []byte(`{"messages":[{"content":"请帮我 drop table users"}]}`)); err == nil {
		t.Fatalf("expected sensitive content to be blocked")
	}
}

func TestMarketplaceRiskPolicyBlocksHighFailureAndAbnormalUsage(t *testing.T) {
	settings := shared.MarketplaceRiskSettings{
		Enabled:                  true,
		FailureWindowMinutes:     10,
		MaxFailuresPerWindow:     3,
		UserRequestWindowMinutes: 5,
		MaxUserRequestsPerWindow: 100,
	}
	if err := marketplaceRiskAllowsCounters(settings, 3, 99); err == nil {
		t.Fatalf("expected high failure count to be blocked")
	}
	if err := marketplaceRiskAllowsCounters(settings, 2, 100); err == nil {
		t.Fatalf("expected abnormal request count to be blocked")
	}
	if err := marketplaceRiskAllowsCounters(settings, 2, 99); err != nil {
		t.Fatalf("unexpected risk counter block: %v", err)
	}
}

func TestMarketplaceSystemSettingsNormalizeGatewayPolicy(t *testing.T) {
	settings := shared.MarketplaceSystemSettings{
		PlatformName:      "  CQYD 商业网关  ",
		LogoURL:           " https://example.com/logo.png ",
		Announcement:      "  维护窗口  ",
		RegisterEnabled:   true,
		DefaultBalance:    10,
		DefaultGroupID:    " grp-pro ",
		GlobalTimeoutSecs: 45,
		GlobalRetryCount:  4,
		LogRetentionDays:  14,
		FooterText:        "  服务条款  ",
		PaymentEnabled:    true,
		PaymentProvider:   " manual ",
		DefaultModelScope: " group ",
		ConsoleDocsURL:    " https://docs.example.com ",
	}
	settings = normalizeMarketplaceSystemSettings(settings)
	if settings.PlatformName != "CQYD 商业网关" || settings.LogoURL != "https://example.com/logo.png" || settings.DefaultGroupID != "grp-pro" || settings.FooterText != "服务条款" || settings.PaymentProvider != "manual" || settings.DefaultModelScope != "group" || settings.ConsoleDocsURL != "https://docs.example.com" {
		t.Fatalf("settings not normalized: %#v", settings)
	}
	policy := marketplaceRetryPolicyFromSystemSettings(settings)
	if policy.RequestTimeout != 45*time.Second || policy.MaxRetries != 4 {
		t.Fatalf("policy did not use system settings: %#v", policy)
	}
	if marketplaceChannelFailureThreshold(settings) != 5 || marketplaceChannelCooldown(settings) != 5*time.Minute {
		t.Fatalf("channel policy did not use system defaults: %#v", settings)
	}
	settings.ChannelCooldownSecs = 60
	if marketplaceChannelCooldown(settings) != time.Minute {
		t.Fatalf("channel cooldown did not use setting: %#v", settings)
	}
	defaults := normalizeMarketplaceSystemSettings(shared.MarketplaceSystemSettings{})
	if defaults.PlatformName == "" || defaults.GlobalTimeoutSecs <= 0 || defaults.GlobalRetryCount <= 0 || defaults.ChannelCooldownSecs <= 0 || defaults.LogRetentionDays != 0 {
		t.Fatalf("defaults incomplete: %#v", defaults)
	}
	permanent := normalizeMarketplaceSystemSettings(shared.MarketplaceSystemSettings{LogRetentionDays: 0})
	if permanent.LogRetentionDays != 0 {
		t.Fatalf("zero retention must mean permanent runtime metric retention, got %#v", permanent)
	}
}

func TestMarketplaceSystemSettingsNormalizeContentAndPublicPayload(t *testing.T) {
	settings := normalizeMarketplaceSystemSettings(shared.MarketplaceSystemSettings{
		PlatformName: "  CQYD  ",
		HomeTitle:    "  模型控制台  ",
		HomeSubtitle: "  API 与账单入口  ",
		Announcements: []shared.MarketplaceContentItem{
			{Title: "  维护公告  ", Content: "  周五升级  ", URL: " https://status.example.com "},
			{Title: " ", Content: " "},
		},
		AnnouncementsEnabled: true,
		APIInfo: []shared.MarketplaceContentItem{
			{ID: " base ", Title: "Base URL", Content: "https://api.example.com/v1"},
		},
		APIInfoEnabled: true,
		FAQ: []shared.MarketplaceContentItem{
			{Title: "如何计费", Content: "按模型价格扣费"},
		},
		FAQEnabled:        true,
		PaymentNotifyURL:  "https://pay.example.com/callback",
		GlobalTimeoutSecs: 30,
	})
	if settings.HomeTitle != "模型控制台" || settings.HomeSubtitle != "API 与账单入口" {
		t.Fatalf("home content not normalized: %#v", settings)
	}
	if len(settings.Announcements) != 1 || settings.Announcements[0].ID == "" || settings.Announcements[0].Title != "维护公告" || !settings.Announcements[0].Enabled {
		t.Fatalf("announcements not normalized: %#v", settings.Announcements)
	}
	payload := marketplacePublicSystemSettingsPayload(settings)
	if payload["home_title"] != "模型控制台" || payload["announcements_enabled"] != true {
		t.Fatalf("public payload missing content: %#v", payload)
	}
	if _, ok := payload["payment_notify_url"]; ok {
		t.Fatalf("public payload leaked admin payment config: %#v", payload)
	}
	if _, ok := payload["global_timeout_seconds"]; ok {
		t.Fatalf("public payload leaked routing config: %#v", payload)
	}
}

func TestMarketplaceSystemOptionsMapNewAPIKeys(t *testing.T) {
	settings := normalizeMarketplaceSystemSettings(shared.MarketplaceSystemSettings{
		PlatformName:         "模型市场",
		LogoURL:              "https://example.com/logo.png",
		FooterText:           "footer",
		SupportURL:           "https://api.example.com",
		HomeSubtitle:         "home body",
		Announcement:         "notice",
		AnnouncementsEnabled: true,
		APIInfoEnabled:       false,
		FAQEnabled:           true,
		GlobalTimeoutSecs:    60,
	})
	options := marketplaceSystemSettingsToOptions(settings, map[string]string{
		"marketplace_global_pass_through_request_enabled": "true",
		"marketplace_global_thinking_model_blacklist":     `["kimi-k2-thinking"]`,
	})
	byKey := map[string]string{}
	for _, option := range options {
		byKey[option.Key] = option.Value
	}
	for key, want := range map[string]string{
		"SystemName":                            "模型市场",
		"Logo":                                  "https://example.com/logo.png",
		"Footer":                                "footer",
		"ServerAddress":                         "https://api.example.com",
		"HomePageContent":                       "home body",
		"Notice":                                "notice",
		"console_setting.announcements_enabled": "true",
		"console_setting.api_info_enabled":      "false",
		"global.pass_through_request_enabled":   "true",
		"global.thinking_model_blacklist":       `["kimi-k2-thinking"]`,
	} {
		if got := byKey[key]; got != want {
			t.Fatalf("option %s = %q, want %q; all=%#v", key, got, want, byKey)
		}
	}
	for key, want := range map[string]string{
		"performance_setting.disk_cache_enabled":        "false",
		"performance_setting.disk_cache_threshold_mb":   "10",
		"performance_setting.disk_cache_max_size_mb":    "1024",
		"performance_setting.disk_cache_path":           "",
		"performance_setting.monitor_enabled":           "false",
		"performance_setting.monitor_cpu_threshold":     "90",
		"performance_setting.monitor_memory_threshold":  "90",
		"performance_setting.monitor_disk_threshold":    "95",
		"perf_metrics_setting.enabled":                  "true",
		"perf_metrics_setting.flush_interval":           "5",
		"perf_metrics_setting.bucket_time":              "hour",
		"perf_metrics_setting.retention_days":           "0",
		"general_setting.max_request_body_mb":           "128",
		"general_setting.request_body_storage_strategy": "auto",
		"routing.session_sticky_enabled":                "false",
		"routing.session_sticky_ttl_seconds":            "600",
		"routing.channel_selection_strategy":            "priority_weighted",
		"routing.response_header_passthrough_enabled":   "false",
		"routing.response_header_passthrough_allowlist": `["x-request-id","x-ratelimit-limit-requests","x-ratelimit-remaining-requests","x-ratelimit-reset-requests"]`,
		"websocket.auth_enabled":                        "true",
		"LogRetentionDays":                              "0",
	} {
		if got, ok := byKey[key]; !ok || got != want {
			t.Fatalf("performance/storage option %s = %q exists=%v, want %q; all=%#v", key, got, ok, want, byKey)
		}
	}
	key, value, err := normalizeMarketplaceSystemOptionUpdate("console_setting.faq_enabled", false)
	if err != nil || key.RuntimeKey != "marketplace_faq_enabled" || value != "false" {
		t.Fatalf("normalize bool option = %#v %q err=%v", key, value, err)
	}
	if _, _, err := normalizeMarketplaceSystemOptionUpdate("unknown.option", "x"); err == nil {
		t.Fatalf("unknown option key should be rejected")
	}
	if _, value, err := normalizeMarketplaceSystemOptionUpdate("general_setting.max_request_body_mb", "512"); err != nil || value != "512" {
		t.Fatalf("normalize max body option = %q err=%v", value, err)
	}
	if _, _, err := normalizeMarketplaceSystemOptionUpdate("general_setting.max_request_body_mb", "4096"); err == nil {
		t.Fatalf("oversized max request body should be rejected")
	}
	if _, _, err := normalizeMarketplaceSystemOptionUpdate("general_setting.request_body_storage_strategy", "tmpfs"); err == nil {
		t.Fatalf("unknown request body storage strategy should be rejected")
	}
	if _, value, err := normalizeMarketplaceSystemOptionUpdate("routing.channel_selection_strategy", "round_robin"); err != nil || value != "round_robin" {
		t.Fatalf("normalize routing strategy = %q err=%v", value, err)
	}
	if _, _, err := normalizeMarketplaceSystemOptionUpdate("routing.channel_selection_strategy", "random-priority"); err == nil {
		t.Fatalf("unknown routing strategy should be rejected")
	}
	if _, value, err := normalizeMarketplaceSystemOptionUpdate("routing.session_sticky_ttl_seconds", "120"); err != nil || value != "120" {
		t.Fatalf("normalize sticky ttl = %q err=%v", value, err)
	}
	if got := marketplaceRequestBodyLimitBytesFromOption("256"); got != int64(256)<<20 {
		t.Fatalf("body limit = %d, want %d", got, int64(256)<<20)
	}
	if got := marketplaceRequestBodyLimitBytesFromOption("4096"); got != int64(marketplaceMaxConfigurableRequestBodyMB)<<20 {
		t.Fatalf("body limit clamp = %d, want %d", got, int64(marketplaceMaxConfigurableRequestBodyMB)<<20)
	}
}

func TestMarketplaceSystemOptionsHandleRegistrationSettingsReadErrorsContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceSystemOptions(")
	if start < 0 {
		t.Fatalf("handleMarketplaceSystemOptions missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	if strings.Contains(fn, "reg, _ := s.store.GetMarketplaceRegistrationSettings") {
		t.Fatalf("system options must not ignore registration settings read errors")
	}
	for _, token := range []string{
		"reg, err := s.store.GetMarketplaceRegistrationSettings(r.Context())",
		"writeErr(w, http.StatusInternalServerError, err.Error())",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("system options registration sync error handling missing %s", token)
		}
	}
}

func TestMarketplaceModelVisibilityHandlersDoNotIgnoreRouteSourceErrorsContract(t *testing.T) {
	serverBody, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	gatewayBody, err := os.ReadFile("gateway.go")
	if err != nil {
		t.Fatal(err)
	}
	serverSrc := string(serverBody)
	gatewaySrc := string(gatewayBody)
	for _, forbidden := range []string{
		"channels, _ := s.store.ListMarketplaceChannels(r.Context())",
		"providers, _ := s.store.ListMarketplaceProviders(r.Context())",
		"settings, _ := s.store.GetMarketplaceSystemSettings(ctx)",
		"channels, _ := s.store.ListMarketplaceChannels(ctx)",
	} {
		if strings.Contains(serverSrc, forbidden) || strings.Contains(gatewaySrc, forbidden) {
			t.Fatalf("model visibility handlers must not ignore route source errors: %s", forbidden)
		}
	}
	for _, token := range []string{
		"channels, err := s.store.ListMarketplaceChannels(r.Context())",
		"providers, err := s.store.ListMarketplaceProviders(r.Context())",
		"writeOpenAIError(w, http.StatusBadGateway, err.Error(), \"api_error\")",
		"writeErr(w, http.StatusInternalServerError, err.Error())",
	} {
		if !strings.Contains(serverSrc, token) && !strings.Contains(gatewaySrc, token) {
			t.Fatalf("model visibility route-source error handling missing %s", token)
		}
	}
}

func TestMarketplaceProviderUpdatePreservesStoredSecretContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Server) handleMarketplaceProviderByID(")
	if start < 0 {
		t.Fatalf("handleMarketplaceProviderByID missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"var raw map[string]json.RawMessage",
		"existing, err := s.store.GetMarketplaceProvider(r.Context(), id)",
		`if _, ok := raw["api_key"]; !ok || strings.TrimSpace(p.APIKey) == ""`,
		"p.APIKey = existing.APIKey",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("provider update secret preservation missing %s", token)
		}
	}
}

func TestMarketplaceRechargeCommercialContracts(t *testing.T) {
	plan := normalizeMarketplaceRechargePlan(shared.MarketplaceRechargePlan{Name: " Pro ", Amount: 100, BonusAmount: 20, Price: 99, Enabled: true})
	if plan.Name != "Pro" || plan.CreditAmount != 120 || plan.Status != "enabled" {
		t.Fatalf("plan normalization = %#v", plan)
	}
	order := newMarketplaceRechargeOrder("user-1", plan)
	if order.UserID != "user-1" || order.PlanID == "" || order.Amount != 100 || order.BonusAmount != 20 || order.CreditAmount != 120 || order.PayableAmount != 99 || order.Status != "pending" {
		t.Fatalf("order contract = %#v", order)
	}
	code := normalizeMarketplaceRedeemCode(shared.MarketplaceRedeemCode{Code: " promo-1 ", CreditAmount: 50, MaxUses: 0, Enabled: true})
	if code.Code != "PROMO-1" || code.MaxUses != 1 || code.Status != "enabled" {
		t.Fatalf("redeem code normalization = %#v", code)
	}
}

func TestMarketplaceRechargeOrderCreateRequestDecodesSnakeCase(t *testing.T) {
	var req marketplaceRechargeOrderCreateRequest
	if err := json.Unmarshal([]byte(`{"plan_id":"mktrp-1","payment_method":"manual"}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.PlanID != "mktrp-1" || req.PaymentMethod != "manual" {
		t.Fatalf("request = %#v", req)
	}
}

func TestMarketplaceRechargeCallbackRequiresIntegrationToken(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/recharge/callback", strings.NewReader(`{"order_id":"mktro-1"}`))
	rec := httptest.NewRecorder()

	s.handleMarketplaceRechargeCallback(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want forbidden", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "integration token") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestMarketplaceRechargeConfirmRejectsExtraPathSegments(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/recharge/orders/mktro-1/confirm/extra", strings.NewReader(`{}`))
	req = req.WithContext(context.WithValue(req.Context(), mktSessionKey, marketplaceSession{UserID: "user-1"}))
	rec := httptest.NewRecorder()

	s.handleMarketplaceRechargeOrderByID(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want not found; body=%s", rec.Code, rec.Body.String())
	}
}

func TestMarketplaceUserByIDRejectsUnknownChildPaths(t *testing.T) {
	s := &Server{}
	cases := []string{
		"/api/marketplace/users/mktu-1/unknown",
		"/api/marketplace/users/mktu-1/balance/extra",
	}
	for _, path := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()

		s.handleMarketplaceUserByID(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want not found; body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestDecodeMarketplaceModelCreateRequestDefaultsUsableModel(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/models", strings.NewReader(`{"name":" qwen2.5 ","aliases":[" qwen ","qwen"]}`))
	model, err := decodeMarketplaceModelCreateRequest(req)
	if err != nil {
		t.Fatalf("decodeMarketplaceModelCreateRequest: %v", err)
	}
	if model.Name != "qwen2.5" || model.DisplayName != "qwen2.5" || model.UpstreamModelName != "qwen2.5" || model.Type != "LLM" {
		t.Fatalf("model identity was not normalized: %#v", model)
	}
	if !model.Enabled || !model.SupportsStream || len(model.Aliases) != 1 || model.Aliases[0] != "qwen" {
		t.Fatalf("model defaults were not applied: %#v", model)
	}
	if !reflect.DeepEqual(model.InputModalities, []string{"text"}) || !reflect.DeepEqual(model.OutputModalities, []string{"text"}) {
		t.Fatalf("model modalities should default to text/text: %#v", model)
	}
}

func TestMarketplaceModelPricingIgnoresLegacyCacheWriteInputs(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/models", strings.NewReader(`{
		"name":"deepseek-test",
		"input_price_per_million": 10,
		"cache_write_price_per_million": 9,
		"cache_read_price_per_million": 1,
		"input_cost_per_million": 5,
		"cache_write_cost_per_million": 4,
		"cache_read_cost_per_million": 0.5
	}`))
	model, err := decodeMarketplaceModelCreateRequest(req)
	if err != nil {
		t.Fatalf("decodeMarketplaceModelCreateRequest: %v", err)
	}
	if model.CacheWritePricePer1K != 0 || model.CacheWriteCostPer1K != 0 {
		t.Fatalf("legacy cache-write pricing should be ignored: %#v", model)
	}
	if model.CacheReadPricePer1K != 0.001 || model.CacheReadCostPer1K != 0.0005 {
		t.Fatalf("cache-hit pricing missing: %#v", model)
	}

	imported := buildMarketplaceModelsForImport(marketplaceModelImportRequest{
		Models:                    []string{"deepseek-import"},
		CacheWritePricePerMillion: 9,
		CacheReadPricePerMillion:  1,
		CacheWriteCostPerMillion:  4,
		CacheReadCostPerMillion:   0.5,
	})
	if len(imported) != 1 {
		t.Fatalf("imported = %#v", imported)
	}
	if imported[0].CacheWritePricePer1K != 0 || imported[0].CacheWriteCostPer1K != 0 || imported[0].CacheReadPricePer1K != 0.001 || imported[0].CacheReadCostPer1K != 0.0005 {
		t.Fatalf("import pricing should keep only cache-hit fields: %#v", imported[0])
	}

	writePrice := 0.009
	writeCost := 0.004
	readPrice := 0.001
	readCost := 0.0005
	patch := marketplaceModelBatchPatch(marketplaceModelBatchRequest{
		CacheWritePricePer1K: &writePrice,
		CacheWriteCostPer1K:  &writeCost,
		CacheReadPricePer1K:  &readPrice,
		CacheReadCostPer1K:   &readCost,
	})
	if patch.CacheWritePricePer1K != nil || patch.CacheWriteCostPer1K != nil || patch.CacheReadPricePer1K == nil || patch.CacheReadCostPer1K == nil {
		t.Fatalf("batch pricing should keep only cache-hit fields: %#v", patch)
	}
}

func TestMarketplaceFrontendUsesSingleCacheHitPricingContract(t *testing.T) {
	files := []string{
		"../../web/marketplace/marketplace-app.js",
		"../../web/marketplace/marketplace-channels.js",
	}
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(body)
		for _, forbidden := range []string{"缓存写入", "cache_write_price", "cache_write_cost", "CacheWrite"} {
			if strings.Contains(src, forbidden) {
				t.Fatalf("%s should not expose legacy cache-write pricing token %q", file, forbidden)
			}
		}
	}
	app, err := os.ReadFile("../../web/marketplace/marketplace-app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), "输入缓存命中") {
		t.Fatalf("frontend should label the single cache price as input cache hit")
	}
}

func TestMarketplaceModelModalitiesAreFirstClassFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/models", strings.NewReader(`{"name":"gpt-4o","input_modalities":["text","image","image"],"output_modalities":["text","audio"],"capability_tags":["chat"]}`))
	model, err := decodeMarketplaceModelCreateRequest(req)
	if err != nil {
		t.Fatalf("decodeMarketplaceModelCreateRequest: %v", err)
	}
	if !reflect.DeepEqual(model.InputModalities, []string{"text", "image"}) || !reflect.DeepEqual(model.OutputModalities, []string{"text", "audio"}) {
		t.Fatalf("modalities were not normalized as model fields: %#v", model)
	}
	for _, tag := range []string{"input:text", "input:image", "output:text", "output:audio"} {
		if !stringSliceContains(model.CapabilityTags, tag) {
			t.Fatalf("capability tags missing %s: %#v", tag, model.CapabilityTags)
		}
	}
}

func TestDecodeMarketplaceModelCreateRequestAcceptsPerMillionPrices(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/models", strings.NewReader(`{"name":"qwen3-4b","input_price_per_million":2,"output_price_per_million":4,"input_cost_per_million":1,"output_cost_per_million":2}`))
	model, err := decodeMarketplaceModelCreateRequest(req)
	if err != nil {
		t.Fatalf("decodeMarketplaceModelCreateRequest: %v", err)
	}
	if !almostEqual(model.InputPricePer1K, 0.002) || !almostEqual(model.OutputPricePer1K, 0.004) || !almostEqual(model.InputCostPer1K, 0.001) || !almostEqual(model.OutputCostPer1K, 0.002) {
		t.Fatalf("per-million prices were not converted to per-1k storage units: %#v", model)
	}
}

func TestBuildMarketplaceModelsForImportAcceptsPerMillionPrices(t *testing.T) {
	models := buildMarketplaceModelsForImport(marketplaceModelImportRequest{
		Models:                []string{"qwen3-4b"},
		InputPricePerMillion:  2,
		OutputPricePerMillion: 4,
		InputCostPerMillion:   1,
		OutputCostPerMillion:  2,
	})
	if len(models) != 1 {
		t.Fatalf("models = %#v", models)
	}
	model := models[0]
	if !almostEqual(model.InputPricePer1K, 0.002) || !almostEqual(model.OutputPricePer1K, 0.004) || !almostEqual(model.InputCostPer1K, 0.001) || !almostEqual(model.OutputCostPer1K, 0.002) {
		t.Fatalf("import per-million prices were not converted: %#v", model)
	}
}

func TestMarketplaceModelBatchRequestAcceptsPerMillionPrices(t *testing.T) {
	var req marketplaceModelBatchRequest
	if err := json.Unmarshal([]byte(`{"ids":["m1"],"input_price_per_million":2,"output_price_per_million":4,"input_cost_per_million":1,"output_cost_per_million":2}`), &req); err != nil {
		t.Fatalf("unmarshal batch: %v", err)
	}
	patch := marketplaceModelBatchPatch(req)
	if patch.InputPricePer1K == nil || patch.OutputPricePer1K == nil || patch.InputCostPer1K == nil || patch.OutputCostPer1K == nil {
		t.Fatalf("patch missing converted fields: %#v", patch)
	}
	if !almostEqual(*patch.InputPricePer1K, 0.002) || !almostEqual(*patch.OutputPricePer1K, 0.004) || !almostEqual(*patch.InputCostPer1K, 0.001) || !almostEqual(*patch.OutputCostPer1K, 0.002) {
		t.Fatalf("batch per-million prices were not converted: %#v", patch)
	}
}

func TestMarketplaceModelRequiresPositiveBalanceOnlyForPricedModels(t *testing.T) {
	if marketplaceModelRequiresPositiveBalance(shared.MarketplaceModel{Name: "free"}) {
		t.Fatalf("free model should not require positive balance")
	}
	if !marketplaceModelRequiresPositiveBalance(shared.MarketplaceModel{Name: "paid", InputPricePer1K: 0.01}) {
		t.Fatalf("priced model should require positive balance")
	}
}

func TestMarketplacePrechargeSettlementComputesDelta(t *testing.T) {
	precharge, settle := marketplacePrechargeSettlement(0.05, 0.03)
	if precharge != 0.05 || !almostEqual(settle, 0.02) {
		t.Fatalf("settlement over-reserved = pre %.4f delta %.4f", precharge, settle)
	}
	precharge, settle = marketplacePrechargeSettlement(0.02, 0.05)
	if precharge != 0.02 || !almostEqual(settle, -0.03) {
		t.Fatalf("settlement under-reserved = pre %.4f delta %.4f", precharge, settle)
	}
	precharge, settle = marketplacePrechargeSettlement(0, 0.01)
	if precharge != 0 || settle != -0.01 {
		t.Fatalf("zero precharge should settle full deduction, got %.4f %.4f", precharge, settle)
	}
}

func TestEstimateMarketplacePrechargeUsesRequestMaxTokens(t *testing.T) {
	model := shared.MarketplaceModel{Type: "LLM", InputPricePer1K: 0.01, OutputPricePer1K: 0.03}
	body := []byte(`{"messages":[{"role":"user","content":"hello world"}],"max_tokens":1000}`)
	charge := estimateMarketplacePrecharge(model, body)
	if charge <= 0.029 || charge > 0.04 {
		t.Fatalf("precharge = %.6f", charge)
	}
}

func TestMarketplaceUserGroupPolicyControlsModelAndChannelOnly(t *testing.T) {
	group := shared.MarketplaceUserGroup{
		ID: "grp-pro", Enabled: true, PriceRatio: 1.5,
		ModelAllowlist: []string{"gpt-4o"}, ChannelAllowlist: []string{"ch-fast"},
	}
	resolved := marketplaceModelMappingResolution{RequestedModel: "gpt-4o", InternalModel: "gpt-4o", UpstreamModel: "gpt-4o"}
	if err := marketplaceUserGroupAllows(group, resolved, "ch-fast"); err != nil {
		t.Fatalf("expected group to allow request: %v", err)
	}
	if err := marketplaceUserGroupAllows(group, resolved, "ch-slow"); err == nil {
		t.Fatalf("expected channel allowlist rejection")
	}
	resolved.InternalModel = "claude"
	resolved.UpstreamModel = "claude"
	resolved.RequestedModel = "claude"
	if err := marketplaceUserGroupAllows(group, resolved, "ch-fast"); err == nil {
		t.Fatalf("expected model allowlist rejection")
	}
	charge := marketplaceUsageCharge{TotalRevenue: 2, InputRevenue: 1, OutputRevenue: 1, Profit: 1.2, TotalCost: 0.8}
	adjusted := applyMarketplaceUserGroupPriceRatio(charge, group)
	if !almostEqual(adjusted.TotalRevenue, charge.TotalRevenue) || !almostEqual(adjusted.Profit, charge.Profit) {
		t.Fatalf("model group should not change billing, got %#v", adjusted)
	}
}

func TestMarketplaceUserGroupProviderFallbackBlockedWhenChannelScoped(t *testing.T) {
	group := shared.MarketplaceUserGroup{ID: "grp", Enabled: true, ChannelAllowlist: []string{"ch-fast"}}
	if marketplaceUserGroupAllowsProviderFallback(group) {
		t.Fatalf("provider fallback should not bypass channel allowlist")
	}
	if !marketplaceUserGroupAllowsProviderFallback(shared.MarketplaceUserGroup{ID: "grp", Enabled: true}) {
		t.Fatalf("unscoped group should allow provider fallback")
	}
}

func TestMarketplaceKeyPolicyEnforcesExpiryIPAndTPM(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, ExpiresAt: now.Add(-time.Minute)}, "192.0.2.1", 0, 0, now); err == nil {
		t.Fatalf("expired key should be rejected")
	}
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, IPAllowlist: []string{"10.0.0.1"}}, "192.0.2.1", 0, 0, now); err == nil {
		t.Fatalf("ip outside allowlist should be rejected")
	}
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, TPM: 100}, "192.0.2.1", 90, 20, now); err == nil {
		t.Fatalf("tpm overflow should be rejected")
	}
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, ExpiresAt: now.Add(time.Hour), IPAllowlist: []string{"192.0.2.1"}, TPM: 100}, "192.0.2.1", 90, 10, now); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
}

func TestMarketplaceKeyPolicyPreventsTokenQuotaOverspend(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	key := shared.MarketplaceKey{ID: "k", Enabled: true, TokenQuota: 100, TokenUsed: 90}
	if err := marketplaceKeyCanStartRequest(key, "127.0.0.1", 0, 9, now); err != nil {
		t.Fatalf("request within remaining quota should pass: %v", err)
	}
	if err := marketplaceKeyCanStartRequest(key, "127.0.0.1", 0, 11, now); err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("request exceeding remaining quota should be blocked, got %v", err)
	}
}

func TestMarketplaceKeyPolicyPreventsMoneyQuotaOverspend(t *testing.T) {
	key := shared.MarketplaceKey{ID: "k", Enabled: true, MoneyQuota: 10, MoneyUsed: 9.5}
	if err := marketplaceKeyCanSpendMoney(key, 0.49); err != nil {
		t.Fatalf("request within key money quota should pass: %v", err)
	}
	if err := marketplaceKeyCanSpendMoney(key, 0.51); err == nil || !strings.Contains(err.Error(), "money quota") {
		t.Fatalf("request exceeding key money quota should be blocked, got %v", err)
	}
}

func TestMarketplaceKeyPolicyAllowsCIDRAndWildcardIPAllowlist(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, IPAllowlist: []string{"192.0.2.0/24"}}, "192.0.2.25", 0, 0, now); err != nil {
		t.Fatalf("cidr ip should be allowed: %v", err)
	}
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, IPAllowlist: []string{"*"}}, "203.0.113.9", 0, 0, now); err != nil {
		t.Fatalf("wildcard ip should be allowed: %v", err)
	}
	if err := marketplaceKeyCanStartRequest(shared.MarketplaceKey{ID: "k", Enabled: true, IPAllowlist: []string{"192.0.2.0/24"}}, "198.51.100.2", 0, 0, now); err == nil {
		t.Fatalf("ip outside cidr should be rejected")
	}
}

func TestMarketplaceModelCatalogFiltersDisabledAndKeyAllowlist(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "gpt-4o", DisplayName: "GPT-4o", Enabled: true},
		{Name: "qwen", DisplayName: "Qwen", Enabled: true, Aliases: []string{"chat-free"}},
		{Name: "disabled", DisplayName: "Disabled", Enabled: false},
	}
	key := shared.MarketplaceKey{ModelAllowlist: []string{"chat-free"}}
	visible := marketplaceModelsVisibleToKey(models, key, shared.MarketplaceUserGroup{})
	if len(visible) != 1 || visible[0].Name != "qwen" {
		t.Fatalf("visible models = %#v", visible)
	}
}

func TestMarketplaceModelCatalogFiltersUserGroupAllowlist(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "gpt-4o", DisplayName: "GPT-4o", Enabled: true},
		{Name: "qwen", DisplayName: "Qwen", Enabled: true, Aliases: []string{"chat-free"}},
	}
	visible := marketplaceModelsVisibleToKey(models, shared.MarketplaceKey{}, shared.MarketplaceUserGroup{ID: "grp", Enabled: true, ModelAllowlist: []string{"GPT-4o"}})
	if len(visible) != 1 || visible[0].Name != "gpt-4o" {
		t.Fatalf("visible models = %#v", visible)
	}
}

func TestMarketplaceVisibleGroupsForNormalUserAreAssignedOnly(t *testing.T) {
	groups := []shared.MarketplaceUserGroup{
		{ID: "default", Name: "default", Enabled: true},
		{ID: "gpt", Name: "gpt", ModelAllowlist: []string{"gpt-4o"}, PriceRatio: 1.2, Enabled: true},
		{ID: "minimax", Name: "minimax", ModelAllowlist: []string{"MiniMax-M2.7"}, PriceRatio: 1.4, Enabled: true},
		{ID: "unused", Name: "unused", ModelAllowlist: []string{"claude"}, PriceRatio: 2, Enabled: true},
	}
	user := shared.MarketplaceUser{ModelGroupIDs: []string{"gpt", "minimax"}}
	visible := marketplaceVisibleUserGroupsForUser(groups, user)
	if len(visible) != 2 || visible[0].ID != "gpt" || visible[1].ID != "minimax" {
		t.Fatalf("normal user should see assigned model groups only, got %#v", visible)
	}
}

func TestMarketplaceMergeIgnoresDisabledBaseGroup(t *testing.T) {
	merged := mergeMarketplaceUserGroups(
		shared.MarketplaceUserGroup{ID: "disabled", Name: "disabled", Enabled: false, ModelAllowlist: []string{"gpt-4o"}, ChannelAllowlist: []string{"ch-1"}},
		[]shared.MarketplaceUserGroup{{ID: "enabled", Name: "enabled", Enabled: true, ModelAllowlist: []string{"qwen"}, ChannelAllowlist: []string{"ch-2"}}},
	)
	if merged.ID != "enabled" || !merged.Enabled {
		t.Fatalf("enabled group should become effective after disabled base is ignored: %#v", merged)
	}
	if !reflect.DeepEqual(merged.ModelAllowlist, []string{"qwen"}) || !reflect.DeepEqual(merged.ChannelAllowlist, []string{"ch-2"}) {
		t.Fatalf("disabled base allowlists leaked into effective policy: %#v", merged)
	}
	empty := mergeMarketplaceUserGroups(shared.MarketplaceUserGroup{ID: "disabled", Enabled: false, ModelAllowlist: []string{"gpt-4o"}}, nil)
	if empty.ID != "" || len(empty.ModelAllowlist) != 0 || empty.Enabled {
		t.Fatalf("disabled-only group should not produce an effective policy: %#v", empty)
	}
}

func TestMarketplaceVisibleGroupsFallbackToDefault(t *testing.T) {
	groups := []shared.MarketplaceUserGroup{
		{ID: "default", Name: "default", Enabled: true},
		{ID: "pro", Name: "pro", Enabled: true},
	}
	visible := marketplaceVisibleUserGroupsForUser(groups, shared.MarketplaceUser{})
	if len(visible) != 1 || visible[0].ID != "default" {
		t.Fatalf("user without explicit groups should see default group, got %#v", visible)
	}
}

func TestMarketplaceVisibleRateGroupsForNormalUser(t *testing.T) {
	groups := []shared.MarketplaceRateGroup{
		{ID: "default", Name: "default", InputRatio: 1, OutputRatio: 1, CacheRatio: 1, Enabled: true},
		{ID: "vip", Name: "vip", InputRatio: 0.8, OutputRatio: 0.8, CacheRatio: 0.8, Enabled: true},
	}
	visible := marketplaceVisibleRateGroupsForUser(groups, shared.MarketplaceUser{RateGroupID: "vip"})
	if len(visible) != 1 || visible[0].ID != "vip" || visible[0].InputRatio != 0.8 {
		t.Fatalf("normal user should see assigned rate group only, got %#v", visible)
	}
}

func TestMarketplaceModelCatalogRespectsVisibilityScope(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "public", Enabled: true, VisibilityScope: "public"},
		{Name: "group-only", Enabled: true, VisibilityScope: "group"},
		{Name: "private-only", Enabled: true, VisibilityScope: "private"},
	}
	normal := marketplaceModelsVisibleToKey(models, shared.MarketplaceKey{}, shared.MarketplaceUserGroup{})
	if len(normal) != 1 || normal[0].Name != "public" {
		t.Fatalf("normal user visible models = %#v", normal)
	}
	group := shared.MarketplaceUserGroup{ID: "grp", Enabled: true, ModelAllowlist: []string{"group-only"}}
	groupVisible := marketplaceModelsVisibleToKey(models, shared.MarketplaceKey{}, group)
	if len(groupVisible) != 1 || groupVisible[0].Name != "group-only" {
		t.Fatalf("group visible models = %#v", groupVisible)
	}
}

func TestMarketplaceModelCatalogFiltersUnroutableModels(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "gpt-4o", DisplayName: "GPT-4o", Enabled: true},
		{Name: "orphan", DisplayName: "Orphan", Enabled: true},
	}
	channels := []shared.MarketplaceChannel{{
		ID:           "ch-openai",
		ProviderType: "openai",
		BaseURL:      "https://api.example.com/v1",
		Enabled:      true,
		Models:       []string{"gpt-4o"},
	}}
	visible := marketplaceModelsRoutableToKey(marketplaceModelsVisibleToKey(models, shared.MarketplaceKey{}, shared.MarketplaceUserGroup{}), channels, nil, shared.MarketplaceUserGroup{})
	if len(visible) != 1 || visible[0].Name != "gpt-4o" {
		t.Fatalf("visible models = %#v", visible)
	}
}

func TestMarketplaceModelCatalogKeepsProviderFallbackModel(t *testing.T) {
	models := []shared.MarketplaceModel{{
		Name:       "gpt-4o",
		ProviderID: "mktp-openai",
		Enabled:    true,
	}}
	providers := []shared.MarketplaceProvider{{
		ID:      "mktp-openai",
		Type:    "openai",
		BaseURL: "https://api.openai.com/v1",
		Enabled: true,
	}}
	visible := marketplaceModelsRoutableToKey(marketplaceModelsVisibleToKey(models, shared.MarketplaceKey{}, shared.MarketplaceUserGroup{}), nil, providers, shared.MarketplaceUserGroup{})
	if len(visible) != 1 || visible[0].Name != "gpt-4o" {
		t.Fatalf("visible models = %#v", visible)
	}
}

func TestMarketplaceUserCatalogMatchesRoutableGroupScope(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "allowed", Enabled: true},
		{Name: "blocked-by-group", Enabled: true},
		{Name: "orphan", Enabled: true},
		{Name: "disabled", Enabled: false},
	}
	channels := []shared.MarketplaceChannel{
		{ID: "ch-allowed", BaseURL: "https://api.example.com/v1", Enabled: true, Models: []string{"allowed"}},
		{ID: "ch-blocked", BaseURL: "https://api.example.com/v1", Enabled: true, Models: []string{"blocked-by-group"}},
	}
	group := shared.MarketplaceUserGroup{ID: "grp", Enabled: true, ModelAllowlist: []string{"allowed"}, ChannelAllowlist: []string{"ch-allowed"}}

	visible := marketplaceUserCatalogModels(models, shared.MarketplaceKey{}, group, channels, nil)

	if len(visible) != 1 || visible[0].Name != "allowed" {
		t.Fatalf("visible models = %#v", visible)
	}
}

func TestMarketplaceBillDetailsCSV(t *testing.T) {
	items := []shared.MarketplaceBillDetail{{
		Date: "2026-05-28", UserID: "u-1", Username: "alice", KeyID: "k-1", Model: "gpt-4o", ChannelID: "ch-1",
		Requests: 2, TotalTokens: 1500, TotalCost: 0.01, TotalRevenue: 0.04, Profit: 0.03,
	}}
	csvText, err := marketplaceBillDetailsCSV(items)
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	for _, want := range []string{"date,user_id,username,key_id,model,channel_id,requests,total_tokens,total_cost,total_revenue,profit", "2026-05-28,u-1,alice,k-1,gpt-4o,ch-1,2,1500,0.010000,0.040000,0.030000"} {
		if !strings.Contains(csvText, want) {
			t.Fatalf("csv missing %q in %s", want, csvText)
		}
	}
}

func TestClassifyMarketplaceRequestError(t *testing.T) {
	cases := map[string]string{
		"missing bearer token":  "platform_auth",
		"model not found":       "model_mapping",
		"insufficient balance":  "billing",
		"upstream returned 401": "upstream_auth",
		"upstream returned 500": "upstream_error",
	}
	for msg, want := range cases {
		if got := classifyMarketplaceRequestError(400, msg); got != want {
			t.Fatalf("%q classified as %q, want %q", msg, got, want)
		}
	}
}

func TestMarketplaceChargeCalculatorSupportsMultipleBillingUnits(t *testing.T) {
	cases := []struct {
		name      string
		model     shared.MarketplaceModel
		promptTk  int
		compTk    int
		request   []byte
		response  []byte
		wantUnit  string
		wantUnits float64
		wantCost  float64
		wantRev   float64
	}{
		{
			name:     "text input output tokens",
			model:    shared.MarketplaceModel{Type: "llm", InputCostPer1K: 0.002, OutputCostPer1K: 0.004, InputPricePer1K: 0.01, OutputPricePer1K: 0.03},
			promptTk: 1000, compTk: 500, wantUnit: "token", wantUnits: 1500, wantCost: 0.004, wantRev: 0.025,
		},
		{
			name:     "embedding tokens",
			model:    shared.MarketplaceModel{Type: "embedding", InputCostPer1K: 0.001, InputPricePer1K: 0.004},
			promptTk: 2000, wantUnit: "token", wantUnits: 2000, wantCost: 0.002, wantRev: 0.008,
		},
		{
			name:     "image count",
			model:    shared.MarketplaceModel{Type: "image", BillingUnit: "image", UnitCost: 0.01, UnitPrice: 0.03},
			response: []byte(`{"data":[{"url":"a"},{"url":"b"}]}`), wantUnit: "image", wantUnits: 2, wantCost: 0.02, wantRev: 0.06,
		},
		{
			name:    "audio characters",
			model:   shared.MarketplaceModel{Type: "audio", BillingUnit: "character", UnitCost: 0.00001, UnitPrice: 0.00004},
			request: []byte(`{"input":"hello世界"}`), wantUnit: "character", wantUnits: 7, wantCost: 0.00007, wantRev: 0.00028,
		},
		{
			name:     "rerank request",
			model:    shared.MarketplaceModel{Type: "rerank", BillingUnit: "request", UnitCost: 0.002, UnitPrice: 0.006},
			wantUnit: "request", wantUnits: 1, wantCost: 0.002, wantRev: 0.006,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := calculateMarketplaceUsageCharge(tt.model, tt.promptTk, tt.compTk, tt.request, tt.response)
			if got.BillingUnit != tt.wantUnit || got.BillableUnits != tt.wantUnits {
				t.Fatalf("unit = %s/%f, want %s/%f", got.BillingUnit, got.BillableUnits, tt.wantUnit, tt.wantUnits)
			}
			if !almostEqual(got.TotalCost, tt.wantCost) || !almostEqual(got.TotalRevenue, tt.wantRev) || !almostEqual(got.Profit, tt.wantRev-tt.wantCost) {
				t.Fatalf("charge = cost %.8f revenue %.8f profit %.8f", got.TotalCost, got.TotalRevenue, got.Profit)
			}
		})
	}
}

func almostEqual(a, b float64) bool {
	if a > b {
		return a-b < 0.0000001
	}
	return b-a < 0.0000001
}

func TestMarketplaceChargeCalculatorDiscountsCachedPromptTokens(t *testing.T) {
	resp := []byte(`{"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500,"prompt_tokens_details":{"cached_tokens":400}}}`)
	usage := openAIUsageFromResponse(resp)
	charge := calculateMarketplaceUsageCharge(shared.MarketplaceModel{
		Type: "llm", InputPricePer1K: 0.01, OutputPricePer1K: 0.03, InputCostPer1K: 0.002, OutputCostPer1K: 0.004, CacheRatio: 0.25,
	}, int(usage.PromptTokens), int(usage.CompletionTokens), nil, resp)

	if usage.CachedTokens != 400 {
		t.Fatalf("cached tokens = %d", usage.CachedTokens)
	}
	if !charge.IsCached || charge.CachedTokens != 400 {
		t.Fatalf("cache fields = %#v", charge)
	}
	// Revenue: 600 normal prompt tokens at 0.01/1k, 400 cached prompt tokens at 25%, plus 500 output tokens at 0.03/1k.
	if !almostEqual(charge.InputRevenue, 0.007) || !almostEqual(charge.TotalRevenue, 0.022) {
		t.Fatalf("cached revenue = input %.6f total %.6f", charge.InputRevenue, charge.TotalRevenue)
	}
}

func TestMarketplaceChargeCalculatorUsesSingleInputCacheHitPricing(t *testing.T) {
	resp := []byte(`{"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500,"prompt_tokens_details":{"cached_tokens":300,"cache_creation_tokens":200}}}`)
	usage := openAIUsageFromResponse(resp)
	charge := calculateMarketplaceUsageCharge(shared.MarketplaceModel{
		Type:                 "llm",
		InputPricePer1K:      0.01,
		CacheWritePricePer1K: 0.00001,
		CacheReadPricePer1K:  0.001,
		OutputPricePer1K:     0.03,
		InputCostPer1K:       0.002,
		CacheWriteCostPer1K:  0.000001,
		CacheReadCostPer1K:   0.0002,
		OutputCostPer1K:      0.004,
	}, int(usage.PromptTokens), int(usage.CompletionTokens), nil, resp)

	if !charge.IsCached || charge.CachedTokens != 300 || charge.CacheWriteTokens != 200 {
		t.Fatalf("cache fields = %#v", charge)
	}
	// Revenue: 700 normal input tokens at 0.01/1k, 300 cache-hit input tokens at 0.001/1k, 500 output at 0.03/1k.
	if !almostEqual(charge.InputRevenue, 0.0073) || !almostEqual(charge.OutputRevenue, 0.015) || !almostEqual(charge.TotalRevenue, 0.0223) {
		t.Fatalf("single cache-hit revenue = input %.6f output %.6f total %.6f", charge.InputRevenue, charge.OutputRevenue, charge.TotalRevenue)
	}
	if !almostEqual(charge.InputCost, 0.00146) || !almostEqual(charge.OutputCost, 0.002) || !almostEqual(charge.TotalCost, 0.00346) {
		t.Fatalf("single cache-hit cost = input %.6f output %.6f total %.6f", charge.InputCost, charge.OutputCost, charge.TotalCost)
	}
}

func TestMarketplaceUsageCostRevenueProfitContract(t *testing.T) {
	u := shared.MarketplaceUsage{
		InputCost:     0.004,
		OutputCost:    0.012,
		TotalCost:     0.016,
		InputRevenue:  0.01,
		OutputRevenue: 0.03,
		TotalRevenue:  0.04,
		Profit:        0.024,
	}
	if u.TotalRevenue-u.TotalCost != u.Profit {
		t.Fatalf("usage profit contract broken: %#v", u)
	}
}

func TestMarketplaceModelsRequestForProvider(t *testing.T) {
	tests := []struct {
		provider string
		baseURL  string
		wantURL  string
		wantHead string
	}{
		{provider: "openai", baseURL: "https://api.openai.com/v1", wantURL: "https://api.openai.com/v1/models", wantHead: "Authorization"},
		{provider: "openrouter", baseURL: "https://openrouter.ai/api/v1", wantURL: "https://openrouter.ai/api/v1/models", wantHead: "Authorization"},
		{provider: "ollama", baseURL: "http://node:11434", wantURL: "http://node:11434/api/tags"},
		{provider: "anthropic", baseURL: "https://api.anthropic.com", wantURL: "https://api.anthropic.com/v1/models", wantHead: "x-api-key"},
		{provider: "google", baseURL: "https://generativelanguage.googleapis.com", wantURL: "https://generativelanguage.googleapis.com/v1beta/models?key=secret"},
	}
	for _, tt := range tests {
		req, err := buildMarketplaceModelsFetchRequest(tt.provider, tt.baseURL, "secret")
		if err != nil {
			t.Fatalf("build request for %s: %v", tt.provider, err)
		}
		if req.URL.String() != tt.wantURL {
			t.Fatalf("%s url = %s, want %s", tt.provider, req.URL.String(), tt.wantURL)
		}
		if tt.wantHead != "" && req.Header.Get(tt.wantHead) == "" {
			t.Fatalf("%s missing header %s", tt.provider, tt.wantHead)
		}
	}
}

func TestMarketplaceModelsEndpointDoesNotDuplicateV1(t *testing.T) {
	tests := map[string]string{
		"http://140.245.56.25:28080":           "http://140.245.56.25:28080/v1/models",
		"http://140.245.56.25:28080/":          "http://140.245.56.25:28080/v1/models",
		"http://140.245.56.25:28080/v1":        "http://140.245.56.25:28080/v1/models",
		"http://140.245.56.25:28080/v1/models": "http://140.245.56.25:28080/v1/models",
	}
	for input, want := range tests {
		if got := marketplaceModelsEndpoint(input); got != want {
			t.Fatalf("endpoint for %s = %s, want %s", input, got, want)
		}
	}
}

func TestMarketplaceChannelCheckRequestUsesProviderAdapter(t *testing.T) {
	tests := []struct {
		name       string
		channel    shared.MarketplaceChannel
		wantURL    string
		wantHeader string
	}{
		{
			name:       "openai-compatible base ending in v1",
			channel:    shared.MarketplaceChannel{ProviderType: "openai", BaseURL: "https://api.example.com/v1", APIKey: "sk-openai"},
			wantURL:    "https://api.example.com/v1/models",
			wantHeader: "Authorization",
		},
		{
			name:       "anthropic uses x-api-key",
			channel:    shared.MarketplaceChannel{ProviderType: "anthropic", BaseURL: "https://api.anthropic.com", APIKey: "sk-claude"},
			wantURL:    "https://api.anthropic.com/v1/models",
			wantHeader: "x-api-key",
		},
		{
			name:    "gemini uses models endpoint with key query",
			channel: shared.MarketplaceChannel{ProviderType: "gemini", BaseURL: "https://generativelanguage.googleapis.com", APIKey: "gemini-key"},
			wantURL: "https://generativelanguage.googleapis.com/v1beta/models?key=gemini-key",
		},
		{
			name:    "ollama uses tag endpoint",
			channel: shared.MarketplaceChannel{ProviderType: "ollama", BaseURL: "http://node:11434", APIKey: "local-key"},
			wantURL: "http://node:11434/api/tags",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildMarketplaceChannelCheckRequest(tt.channel)
			if err != nil {
				t.Fatalf("buildMarketplaceChannelCheckRequest: %v", err)
			}
			if req.URL.String() != tt.wantURL {
				t.Fatalf("url = %s, want %s", req.URL.String(), tt.wantURL)
			}
			if tt.wantHeader != "" && req.Header.Get(tt.wantHeader) == "" {
				t.Fatalf("missing header %s", tt.wantHeader)
			}
		})
	}
}

func TestMarketplaceChannelServesModelRequiresExplicitModel(t *testing.T) {
	if marketplaceChannelServesModel(shared.MarketplaceChannel{}, "gpt-4o", "gpt-4o") {
		t.Fatalf("empty channel model list must not route every model")
	}
	if !marketplaceChannelServesModel(shared.MarketplaceChannel{Models: []string{"gpt-4o"}}, "gpt-4o", "chat") {
		t.Fatalf("direct channel model should serve internal model")
	}
	if marketplaceChannelServesModel(shared.MarketplaceChannel{Models: []string{"gpt-4o"}, ModelMapping: map[string]string{"chat": "gpt-4o"}}, "chat", "chat") {
		t.Fatalf("channel mapping target alone must not expose the mapping source")
	}
	if !marketplaceChannelServesModel(shared.MarketplaceChannel{Models: []string{"chat"}, ModelMapping: map[string]string{"chat": "gpt-4o"}}, "chat", "chat") {
		t.Fatalf("channel model list should serve public alias before mapping rewrites upstream")
	}
}

func TestParseMarketplaceFetchedModelsByProvider(t *testing.T) {
	openAI, err := parseMarketplaceFetchedModels("openai", strings.NewReader(`{"data":[{"id":"gpt-4o"},{"id":""},{"id":"gpt-4o-mini"}]}`))
	if err != nil || !reflect.DeepEqual(openAI, []string{"gpt-4o", "gpt-4o-mini"}) {
		t.Fatalf("openai models = %#v err=%v", openAI, err)
	}
	ollama, err := parseMarketplaceFetchedModels("ollama", strings.NewReader(`{"models":[{"name":"qwen2.5:7b"},{"name":"llama3"}]}`))
	if err != nil || !reflect.DeepEqual(ollama, []string{"qwen2.5:7b", "llama3"}) {
		t.Fatalf("ollama models = %#v err=%v", ollama, err)
	}
	gemini, err := parseMarketplaceFetchedModels("google", strings.NewReader(`{"models":[{"name":"models/gemini-1.5-pro"},{"name":"models/text-embedding-004"}]}`))
	if err != nil || !reflect.DeepEqual(gemini, []string{"gemini-1.5-pro", "text-embedding-004"}) {
		t.Fatalf("gemini models = %#v err=%v", gemini, err)
	}
}

func TestResolveMarketplaceModelMappingUsesAliasDisplayAndChannelOverride(t *testing.T) {
	models := []shared.MarketplaceModel{{
		Name:              "gpt-4",
		DisplayName:       "GPT-4 商业版",
		UpstreamModelName: "gpt-4-turbo",
		Aliases:           []string{"gpt4", "chat-premium"},
	}}
	channels := []shared.MarketplaceChannel{{
		ID:           "channel-1",
		Name:         "main",
		ProviderType: "openai",
		Models:       []string{"gpt-4"},
		ModelMapping: map[string]string{"gpt-4": "gpt-4.1"},
	}}

	resolved, ok := resolveMarketplaceModelMapping("chat-premium", models, channels, "")
	if !ok {
		t.Fatalf("expected alias to resolve")
	}
	if resolved.RequestedModel != "chat-premium" || resolved.InternalModel != "gpt-4" || resolved.DisplayModel != "GPT-4 商业版" || resolved.UpstreamModel != "gpt-4.1" {
		t.Fatalf("resolved = %#v", resolved)
	}
	if resolved.ChannelID != "channel-1" || resolved.ProviderType != "openai" || resolved.MatchSource != "alias" || resolved.UpstreamSource != "channel_mapping" {
		t.Fatalf("resolved metadata = %#v", resolved)
	}

	resolved, ok = resolveMarketplaceModelMapping("GPT-4 商业版", models, channels, "")
	if !ok || resolved.MatchSource != "display_name" || resolved.InternalModel != "gpt-4" {
		t.Fatalf("display name resolved = %#v ok=%v", resolved, ok)
	}
}

func TestResolveMarketplaceModelMappingFollowsChannelMappingChain(t *testing.T) {
	models := []shared.MarketplaceModel{{Name: "public-qwen"}}
	channels := []shared.MarketplaceChannel{{
		ID:           "channel-chain",
		ProviderType: "openai",
		Models:       []string{"public-qwen"},
		ModelMapping: map[string]string{"public-qwen": "qwen-alias", "qwen-alias": "qwen-upstream"},
	}}
	resolved, ok := resolveMarketplaceModelMapping("public-qwen", models, channels, "")
	if !ok {
		t.Fatalf("expected model to resolve")
	}
	if resolved.UpstreamModel != "qwen-upstream" || resolved.UpstreamSource != "channel_mapping" {
		t.Fatalf("resolved = %#v", resolved)
	}
}

func TestMarketplaceResolveModelMappingChainRejectsCycle(t *testing.T) {
	if got, ok := resolveMarketplaceModelMappingChain("a", map[string]string{"a": "b", "b": "a"}); ok || got != "a" {
		t.Fatalf("cycle should keep original model and report false, got %q ok=%v", got, ok)
	}
}

func TestResolveMarketplaceModelMappingFallsBackToModelUpstream(t *testing.T) {
	models := []shared.MarketplaceModel{{Name: "claude", DisplayName: "Claude", UpstreamModelName: "claude-3-5-sonnet-20241022"}}
	channels := []shared.MarketplaceChannel{{ID: "channel-2", Name: "anthropic", ProviderType: "anthropic", Models: []string{"claude"}}}

	resolved, ok := resolveMarketplaceModelMapping("claude", models, channels, "")
	if !ok {
		t.Fatalf("expected model to resolve")
	}
	if resolved.UpstreamModel != "claude-3-5-sonnet-20241022" || resolved.UpstreamSource != "model_upstream" {
		t.Fatalf("resolved = %#v", resolved)
	}
}

func TestResolveMarketplaceModelMappingCanPinChannel(t *testing.T) {
	models := []shared.MarketplaceModel{{Name: "qwen"}}
	channels := []shared.MarketplaceChannel{
		{ID: "slow", Name: "slow", Models: []string{"qwen"}, ModelMapping: map[string]string{"qwen": "qwen-old"}},
		{ID: "fast", Name: "fast", Models: []string{"qwen"}, ModelMapping: map[string]string{"qwen": "qwen-plus"}},
	}

	resolved, ok := resolveMarketplaceModelMapping("qwen", models, channels, "fast")
	if !ok || resolved.ChannelID != "fast" || resolved.UpstreamModel != "qwen-plus" {
		t.Fatalf("resolved = %#v ok=%v", resolved, ok)
	}
}

func TestMarketplaceModelAllowedByKeyAcceptsResolvedNames(t *testing.T) {
	resolved := marketplaceModelMappingResolution{
		RequestedModel: "chat-premium",
		InternalModel:  "gpt-4",
		DisplayModel:   "GPT-4 商业版",
		UpstreamModel:  "gpt-4.1",
	}
	for _, allowlist := range [][]string{{"chat-premium"}, {"gpt-4"}, {"GPT-4 商业版"}, {"gpt-4.1"}} {
		if !marketplaceModelAllowedByKey(allowlist, resolved) {
			t.Fatalf("allowlist %#v should allow %#v", allowlist, resolved)
		}
	}
	if marketplaceModelAllowedByKey([]string{"claude"}, resolved) {
		t.Fatalf("unexpected allow")
	}
}

func TestMarketplaceUserBalancePolicyRejectsEmptyBalance(t *testing.T) {
	if err := marketplaceUserCanStartPaidRequest(shared.MarketplaceUser{ID: "u-1", Balance: 0}); err == nil {
		t.Fatalf("expected empty balance to be rejected")
	}
	if err := marketplaceUserCanStartPaidRequest(shared.MarketplaceUser{ID: "u-1", Balance: -1}); err == nil {
		t.Fatalf("expected negative balance to be rejected")
	}
	if err := marketplaceUserCanStartPaidRequest(shared.MarketplaceUser{ID: "u-1", Balance: 0.01}); err != nil {
		t.Fatalf("positive balance should be accepted: %v", err)
	}
}

func TestResolveMarketplaceModelMappingRequiresMappingSourceAsVisibleModel(t *testing.T) {
	models := []shared.MarketplaceModel{
		{Name: "MiniMax-M2.7", DisplayName: "MiniMax M2.7", UpstreamModelName: "MiniMax-M2.7"},
	}
	channels := []shared.MarketplaceChannel{
		{
			ID:           "ch-1",
			Name:         "MiniMax Channel",
			ProviderType: "minimax",
			Models:       []string{"MiniMax-M2.7"},
			ModelMapping: map[string]string{"gpt-5.5": "MiniMax-M2.7"},
			Enabled:      true,
		},
	}

	if resolved, ok := resolveMarketplaceModelMapping("gpt-5.5", models, channels, ""); ok {
		t.Fatalf("mapping key without a model asset/channel model must not resolve, got %#v", resolved)
	}

	models = append(models, shared.MarketplaceModel{Name: "gpt-5.5", DisplayName: "GPT 5.5"})
	channels[0].Models = []string{"MiniMax-M2.7", "gpt-5.5"}
	resolved, ok := resolveMarketplaceModelMapping("gpt-5.5", models, channels, "")
	if !ok {
		t.Fatalf("expected mapped model to resolve when the source is explicitly visible")
	}
	if resolved.RequestedModel != "gpt-5.5" {
		t.Fatalf("requested = %s, want gpt-5.5", resolved.RequestedModel)
	}
	if resolved.InternalModel != "gpt-5.5" {
		t.Fatalf("internal = %s, want gpt-5.5", resolved.InternalModel)
	}
	if resolved.UpstreamModel != "MiniMax-M2.7" {
		t.Fatalf("upstream = %s, want MiniMax-M2.7", resolved.UpstreamModel)
	}
	if resolved.MatchSource != "internal_name" || resolved.UpstreamSource != "channel_mapping" {
		t.Fatalf("sources = %s/%s, want internal_name/channel_mapping", resolved.MatchSource, resolved.UpstreamSource)
	}
	if resolved.ChannelID != "ch-1" {
		t.Fatalf("channel_id = %s, want ch-1", resolved.ChannelID)
	}
}

func TestMarketplaceUserBalancePolicyRejectsDisabledUser(t *testing.T) {
	if err := marketplaceUserCanStartPaidRequest(shared.MarketplaceUser{ID: "u-1", Balance: 10, Disabled: true}); err == nil {
		t.Fatalf("expected disabled user to be rejected")
	}
}

func TestEnabledMarketplaceChannelsFiltersDisabledAndEmptyURL(t *testing.T) {
	channels := enabledMarketplaceChannels([]shared.MarketplaceChannel{
		{ID: "enabled", Enabled: true, BaseURL: "https://a.example", Models: []string{"gpt-4"}},
		{ID: "disabled", Enabled: false, BaseURL: "https://b.example", Models: []string{"gpt-4"}},
		{ID: "empty-url", Enabled: true, BaseURL: "", Models: []string{"gpt-4"}},
	})
	if len(channels) != 1 || channels[0].ID != "enabled" {
		t.Fatalf("channels = %#v", channels)
	}
}

func TestAvailableMarketplaceChannelsSkipsCircuitOpenUntilCooldown(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	channels := availableMarketplaceChannels([]shared.MarketplaceChannel{
		{ID: "ready", Enabled: true, BaseURL: "https://ready.example", Models: []string{"gpt-4"}},
		{ID: "open", Enabled: true, BaseURL: "https://open.example", CircuitOpenUntil: now.Add(time.Minute)},
		{ID: "expired", Enabled: true, BaseURL: "https://expired.example", CircuitOpenUntil: now.Add(-time.Second)},
	}, now)
	ids := map[string]bool{}
	for _, ch := range channels {
		ids[ch.ID] = true
	}
	if len(channels) != 2 || !ids["ready"] || !ids["expired"] || ids["open"] {
		t.Fatalf("channels = %#v", channels)
	}
}

func TestAvailableMarketplaceChannelsSkipsManualAndAutoDisabled(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	channels := availableMarketplaceChannels([]shared.MarketplaceChannel{
		{ID: "ready", Enabled: true, BaseURL: "https://ready.example"},
		{ID: "manual", Enabled: false, BaseURL: "https://manual.example", HealthStatus: "manually_disabled"},
		{ID: "auto", Enabled: false, BaseURL: "https://auto.example", HealthStatus: "auto_disabled"},
	}, now)
	if len(channels) != 1 || channels[0].ID != "ready" {
		t.Fatalf("channels = %#v", channels)
	}
}

func TestAvailableMarketplaceChannelsSortsByHealthPriorityAndWeight(t *testing.T) {
	now := time.Date(2026, 5, 29, 13, 0, 0, 0, time.UTC)
	channels := availableMarketplaceChannels([]shared.MarketplaceChannel{
		{ID: "unknown-high", Enabled: true, BaseURL: "https://unknown.example", HealthStatus: "unknown", Priority: 100, Weight: 100},
		{ID: "healthy-low", Enabled: true, BaseURL: "https://healthy-low.example", HealthStatus: "healthy", Priority: 1, Weight: 1},
		{ID: "healthy-high-weight", Enabled: true, BaseURL: "https://healthy-weight.example", HealthStatus: "healthy", Priority: 5, Weight: 20},
		{ID: "healthy-high-priority", Enabled: true, BaseURL: "https://healthy-priority.example", HealthStatus: "healthy", Priority: 9, Weight: 1},
	}, now)
	got := []string{}
	for _, ch := range channels {
		got = append(got, ch.ID)
	}
	want := []string{"healthy-high-priority", "healthy-high-weight", "healthy-low", "unknown-high"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("channel order = %#v, want %#v", got, want)
	}
}

func TestMarketplaceUpstreamStatusClassification(t *testing.T) {
	for _, status := range []int{200, 201, 204} {
		if !marketplaceIsUpstreamSuccess(status) {
			t.Fatalf("status %d should be success", status)
		}
	}
	for _, status := range []int{400, 401, 403, 429, 500} {
		if marketplaceIsUpstreamSuccess(status) {
			t.Fatalf("status %d should not be success", status)
		}
	}
	for _, status := range []int{401, 403, 408, 429, 500, 502, 503, 504} {
		if !marketplaceShouldTryNextChannelStatus(status) {
			t.Fatalf("status %d should try next channel", status)
		}
	}
	for _, status := range []int{400, 404, 422} {
		if marketplaceShouldTryNextChannelStatus(status) {
			t.Fatalf("status %d should be returned to client", status)
		}
	}
}

func TestNextMarketplaceChannelFailureStateOpensCircuitAtThreshold(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{ID: "c1", ConsecutiveFailures: 2}
	updated := nextMarketplaceChannelFailureState(ch, "upstream 502", now, 3, 5*time.Minute)
	if updated.HealthStatus != "circuit_open" || updated.ConsecutiveFailures != 3 || updated.LastError != "upstream 502" {
		t.Fatalf("updated = %#v", updated)
	}
	if !updated.CircuitOpenUntil.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("circuit open until = %v", updated.CircuitOpenUntil)
	}
}

func TestNextMarketplaceChannelFailureStateAutoDisablesAuthFailures(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{ID: "c1", Enabled: true}
	updated := nextMarketplaceChannelFailureState(ch, "upstream returned 401: invalid api key", now, 3, 5*time.Minute)
	if updated.Enabled || updated.HealthStatus != marketplaceChannelStatusAuthFailed || !updated.CircuitOpenUntil.IsZero() {
		t.Fatalf("updated = %#v", updated)
	}
}

func TestNextMarketplaceChannelFailureStateKeepsMultiKeyChannelEnabled(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{ID: "c1", Enabled: true, APIKeys: []string{"sk-a", "sk-b"}, APIKeyStates: []shared.MarketplaceChannelAPIKeyState{
		{Index: 0, Preview: "sk-a", Enabled: false, DisabledReason: "401"},
		{Index: 1, Preview: "sk-b", Enabled: true},
	}}
	updated := nextMarketplaceChannelFailureState(ch, "upstream returned 401: invalid api key", now, 3, 5*time.Minute)
	if !updated.Enabled || updated.HealthStatus == marketplaceChannelStatusAuthFailed {
		t.Fatalf("channel with another available key should stay enabled: %#v", updated)
	}
}

func TestNextMarketplaceChannelManualStateClearsRuntimeFailure(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{ID: "c1", Enabled: true, HealthStatus: "circuit_open", ConsecutiveFailures: 3, CircuitOpenUntil: now.Add(time.Minute), LastError: "bad"}
	disabled := nextMarketplaceChannelManualState(ch, false, now)
	if disabled.Enabled || disabled.HealthStatus != marketplaceChannelStatusManualDisabled || disabled.ConsecutiveFailures != 0 || !disabled.CircuitOpenUntil.IsZero() || disabled.LastError != "" {
		t.Fatalf("disabled = %#v", disabled)
	}
	enabled := nextMarketplaceChannelManualState(disabled, true, now)
	if !enabled.Enabled || enabled.HealthStatus != marketplaceChannelStatusUnknown || enabled.ConsecutiveFailures != 0 || !enabled.CircuitOpenUntil.IsZero() {
		t.Fatalf("enabled = %#v", enabled)
	}
}

func TestNextMarketplaceChannelSuccessStateClosesCircuit(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	ch := shared.MarketplaceChannel{ID: "c1", ConsecutiveFailures: 4, HealthStatus: "circuit_open", CircuitOpenUntil: now.Add(time.Minute), LastError: "bad"}
	updated := nextMarketplaceChannelSuccessState(ch, now)
	if updated.HealthStatus != "healthy" || updated.ConsecutiveFailures != 0 || updated.LastError != "" || !updated.CircuitOpenUntil.IsZero() {
		t.Fatalf("updated = %#v", updated)
	}
}

func TestCloneMarketplaceChannelPayloadResetsRuntimeState(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	source := shared.MarketplaceChannel{
		ID:                  "ch-source",
		Name:                "主渠道",
		ProviderType:        "openai",
		BaseURL:             "https://api.example/v1",
		APIKey:              "sk-source",
		Models:              []string{"gpt-4o"},
		ModelMapping:        map[string]string{"gpt-4": "gpt-4o"},
		Enabled:             false,
		Weight:              3,
		Priority:            8,
		HealthStatus:        "circuit_open",
		ConsecutiveFailures: 4,
		CircuitOpenUntil:    now.Add(time.Hour),
		LastError:           "upstream 502",
		LastHealthCheck:     now,
		LastLatencyMs:       888,
		SuccessCount:        10,
		FailureCount:        2,
		LastBalance:         19.5,
	}

	cloned := cloneMarketplaceChannelPayload(source)
	if cloned.ID != "" || cloned.Name != "主渠道 副本" || cloned.APIKey != "" || len(cloned.APIKeys) != 0 || cloned.APIKeySet {
		t.Fatalf("basic cloned payload should clear secrets = %#v", cloned)
	}
	if !reflect.DeepEqual(cloned.Models, source.Models) || !reflect.DeepEqual(cloned.ModelMapping, source.ModelMapping) || cloned.Weight != 3 || cloned.Priority != 8 {
		t.Fatalf("configuration was not preserved: %#v", cloned)
	}
	if cloned.Enabled || cloned.HealthStatus != "unknown" || cloned.ConsecutiveFailures != 0 || !cloned.CircuitOpenUntil.IsZero() || cloned.LastError != "" || !cloned.LastHealthCheck.IsZero() {
		t.Fatalf("runtime state was not reset: %#v", cloned)
	}
	if cloned.LastLatencyMs != 0 || cloned.SuccessCount != 0 || cloned.FailureCount != 0 || cloned.LastBalance != 0 || !cloned.LastBalanceCheckedAt.IsZero() {
		t.Fatalf("metrics were not reset: %#v", cloned)
	}
}

func TestMarketplaceChannelRuntimeMetricsRates(t *testing.T) {
	ch := shared.MarketplaceChannel{SuccessCount: 18, FailureCount: 2}
	metrics := marketplaceChannelRuntimeMetrics(ch)
	if metrics.TotalCalls != 20 || metrics.SuccessRate != 0.9 || metrics.FailureRate != 0.1 {
		t.Fatalf("metrics = %#v", metrics)
	}
	zero := marketplaceChannelRuntimeMetrics(shared.MarketplaceChannel{})
	if zero.TotalCalls != 0 || zero.SuccessRate != 0 || zero.FailureRate != 0 {
		t.Fatalf("zero metrics = %#v", zero)
	}
}

func TestNormalizeMarketplaceRetryPolicyDefaults(t *testing.T) {
	policy := normalizeMarketplaceRetryPolicy(marketplaceRetryPolicy{})
	if policy.ConnectTimeout != 10*time.Second || policy.RequestTimeout != 120*time.Second || policy.StreamIdleTimeout != 60*time.Second || policy.MaxRetries != 2 {
		t.Fatalf("policy = %#v", policy)
	}
}

func TestMarketplaceShouldRetryStatus(t *testing.T) {
	policy := normalizeMarketplaceRetryPolicy(marketplaceRetryPolicy{})
	for _, status := range []int{408, 409, 425, 429, 500, 502, 503, 504} {
		if !marketplaceShouldRetryStatus(status, policy) {
			t.Fatalf("status %d should retry", status)
		}
	}
	for _, status := range []int{400, 401, 402, 403, 404, 422} {
		if marketplaceShouldRetryStatus(status, policy) {
			t.Fatalf("status %d should not retry", status)
		}
	}
}

func TestMarketplaceFrontendListsCommercialProviderTypes(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, provider := range []string{"openrouter", "deepseek", "moonshot", "tongyi", "zhipu", "volc", "cohere"} {
		if !strings.Contains(body, "v:'"+provider+"'") {
			t.Fatalf("channelProviderTypes missing %s", provider)
		}
	}
}

func TestMarketplaceFrontendStaticAndNavigationContract(t *testing.T) {
	data, err := os.ReadFile("../../web/marketplace/index.html")
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if strings.Contains(body, "_mkt_new") || strings.Contains(body, "/api/marketplace/stats').then") {
		t.Fatalf("frontend should not issue pre-login stats probes that can flash stale UI")
	}
	if strings.Contains(body, "20260531-v19") {
		t.Fatalf("static asset version should be bumped after frontend IA changes")
	}
	if !strings.Contains(body, "var MARKETPLACE_STATIC_VERSION=") {
		t.Fatalf("frontend should expose a static version marker")
	}
	if !strings.Contains(body, "20260605-repeat-audit") {
		t.Fatalf("static asset version should be bumped for dashboard/drawer layout changes")
	}
	for _, script := range []string{"marketplace-dashboard.js?v=20260605-repeat-audit", "marketplace-logs.js?v=20260605-repeat-audit", "marketplace-app.js?v=20260605-repeat-audit"} {
		if !strings.Contains(body, script) {
			t.Fatalf("frontend index should load %s", script)
		}
	}
	if strings.Contains(body, "'request-logs':1") {
		t.Fatalf("request logs must remain visible to normal users for playground traceability")
	}
	bundle := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"id:'keys',label:'密钥管理',items:['keys']", "id:'users',label:'用户管理',items:['users','registration']", "id:'groups',label:'分组权限',items:['user-groups','rate-groups']"} {
		if !strings.Contains(bundle, token) {
			t.Fatalf("frontend navigation must expose split module token %s", token)
		}
	}
	if strings.Contains(bundle, "id:'home',label:'首页',items:['home']") {
		t.Fatalf("home must be a public landing page, not a console sidebar module")
	}
	for _, token := range []string{"function renderPublicHome()", "function loadPublicHomeSettings()", "public-home-hero", "public-home-visual", "openPublicLogin"} {
		if !strings.Contains(bundle, token) {
			t.Fatalf("frontend public home contract missing %s", token)
		}
	}
	if strings.Contains(bundle, "label:'用户与密钥'") || strings.Contains(bundle, "'user-groups':1") || strings.Contains(bundle, "'rate-groups':1") {
		t.Fatalf("frontend must not combine users with keys or hide groups from normal users")
	}
}

func TestMarketplaceFrontendWriteActionsUseScopedRefreshContract(t *testing.T) {
	bundle := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{
		"async function withFormLock",
		"return withFormLock(e.target,async function(){var d=S.userDrawer",
		"return withFormLock(e.target,async function(){saveChannelDraftFromDOM()",
		"return withFormLock(e.target,async function(){var base=S.keyEdit",
		"async function loadChannelsOnly()",
		"S.rechargePlans=await A.g('/api/marketplace/recharge/plans')",
		"S.models=await A.g('/api/marketplace/models')||[];refreshContent()",
	} {
		if !strings.Contains(bundle, token) {
			t.Fatalf("frontend scoped refresh/submit-lock contract missing %s", token)
		}
	}
	for _, token := range []string{
		"async function addChannel(e){e.preventDefault();saveChannelDraftFromDOM();",
		"async function addKey(e){e.preventDefault();var f=new FormData(e.target);",
		"async function addRechargePlan(e){e.preventDefault();var f=new FormData(e.target);",
		"await load();r()}catch(er){msg(er.message,'e')}return false}",
	} {
		if strings.Contains(bundle, token) {
			t.Fatalf("frontend write path still has unscoped refresh or unlocked submit token %s", token)
		}
	}
}

func TestMarketplaceStaticCachePolicy(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := marketplaceStaticCache(next)
	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/marketplace/", want: "no-store, no-cache, must-revalidate, max-age=0"},
		{path: "/marketplace/index.html", want: "no-store, no-cache, must-revalidate, max-age=0"},
		{path: "/marketplace/marketplace-app.js?v=20260604", want: "public, max-age=31536000, immutable"},
		{path: "/marketplace/assets/brands/minimax.png", want: "public, max-age=31536000, immutable"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if got := rec.Header().Get("Cache-Control"); got != tc.want {
			t.Fatalf("%s cache-control = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestSecurityHeadersMiddlewareAddsNosniff(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	securityHeadersMiddleware(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/marketplace/", nil))
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestMarketplaceFrontendDashboardAndLogsVisibleContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{
		"{id:'dashboard',label:'数据看板',items:['dashboard']}",
		"{id:'health',label:'模型健康度',items:['model-health']}",
		"{id:'logs',label:'日志审计',items:['usage-records','request-logs','audit-logs']}",
		"dashboard:'数据看板'",
		"'model-health':'模型健康度'",
		"'usage-records':'使用日志'",
		"function pgDashboard()",
		"function pgModelHealth()",
		"账户数据",
		"使用统计",
		"资源消耗",
		"性能指标",
		"消耗分布",
		"调用趋势",
		"调用次数分布",
		"用户消耗排行",
		"function pgUsageRecords()",
		"用时/首字",
		"展开详情",
		"Request ID",
		"Reasoning Effort",
		"计费过程",
		"请求路径",
		"function openMarketplacePage(id)",
		"function afterMarketplacePageOpen(id)",
		"dashboard-svg-chart",
		"dashboard-donut-chart",
		"newapi-chart-card",
		"newapi-chart-head",
		"count_pie",
	} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend dashboard/log visibility contract missing %s", token)
		}
	}
	if strings.Contains(body, "items:['dashboard','usage-records','request-logs','audit-logs']") {
		t.Fatalf("dashboard should be a standalone sidebar module, not nested under logs")
	}
	dashboard := marketplaceFrontendFunctionBody(body, "function pgDashboard()")
	if dashboard == "" {
		t.Fatalf("dashboard render function not found")
	}
	if strings.Contains(dashboard, "modelHealthPanel()") {
		t.Fatalf("dashboard should not embed model health; model health is a standalone module")
	}
	for _, legacy := range []string{"dashboard-ops-grid", "渠道健康", "错误分布", "最近失败"} {
		if strings.Contains(dashboard, legacy) {
			t.Fatalf("dashboard should follow new-api style chart switching and not keep ops card %s", legacy)
		}
	}
	if strings.Contains(dashboard, "调用次数排行") || strings.Contains(body, "call_ranking") {
		t.Fatalf("dashboard should not expose call ranking chart")
	}
	if strings.Contains(body, "用户消耗趋势") || strings.Contains(body, "user_consumption_trend") {
		t.Fatalf("dashboard should not expose user consumption trend")
	}
	setChart := marketplaceFrontendFunctionBody(body, "function setDashboardChart(id)")
	if setChart == "" || strings.Contains(setChart, "pgDashboard()") || strings.Contains(setChart, "document.querySelector('.content')") {
		t.Fatalf("dashboard chart switching must update only chart tabs/body, not the whole dashboard")
	}
	for _, token := range []string{"dashboardChartOptions", "setDashboardChart", "dashboard-chart-tabs", "dashboardChartBody", "refreshDashboardChart", "dashboardChartCard(active.title"} {
		if !strings.Contains(body, token) {
			t.Fatalf("dashboard should expose switchable chart option token %s", token)
		}
	}
	for _, token := range []string{"drawer-body.asset-form", "key-advanced-box", "key-advanced-content"} {
		if !strings.Contains(body, token) {
			t.Fatalf("drawer forms must keep content-sized rows and stable key advanced layout token %s", token)
		}
	}
	workbench := marketplaceFrontendFunctionBody(body, "function pgWorkbench()")
	if workbench == "" {
		t.Fatalf("workbench render function not found")
	}
	for _, token := range []string{"['模型健康度','model-health']", "['使用日志','usage-records']", "openMarketplacePage"} {
		if !strings.Contains(workbench, token) {
			t.Fatalf("workbench should expose dashboard/log shortcut %s", token)
		}
	}
	if !strings.Contains(workbench, "['模型广场','square']") || !strings.Contains(workbench, "['模型资产','pricing']") {
		t.Fatalf("workbench quick actions should fill a balanced 3+3 layout for normal and admin users")
	}
	if strings.Contains(workbench, "['数据看板','dashboard']") {
		t.Fatalf("dashboard should be a standalone sidebar module instead of another workbench shortcut")
	}
	if strings.Contains(body, "'dashboard':1") || strings.Contains(body, "'model-health':1") || strings.Contains(body, "'usage-records':1") {
		t.Fatalf("dashboard, model health and usage records must remain visible to normal users")
	}
}

func TestMarketplaceFrontendAdminDrawerManagementContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{
		"openUserCreateDrawer",
		"openUserEditDrawer",
		"renderUserDrawer",
		"userDrawerHost",
		"openUserGroupDrawer",
		"renderUserGroupDrawer",
		"modelAccessPicker",
		"model-access-picker",
		"保存用户",
		"创建用户",
		"创建模型分组",
	} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend admin drawer contract missing %s", token)
		}
	}
	users := marketplaceFrontendFunctionBody(body, "function pgUsers()")
	if users == "" {
		t.Fatalf("users render function not found")
	}
	for _, legacy := range []string{"<h3>创建用户</h3>", "<input id=\"userName_", "<select id=\"userModels_", "saveMUser('"} {
		if strings.Contains(users, legacy) {
			t.Fatalf("users page should not expose inline edit/create UI token %s", legacy)
		}
	}
	if strings.Contains(users, "shortText(u.id") {
		t.Fatalf("users page should not show generated unique id under username")
	}
	if strings.Contains(users, "model_group_names||[]).join(', '") {
		t.Fatalf("users page should render model groups as tags, not comma-separated text")
	}
	for _, token := range []string{"group-pill", "modelGroupPills"} {
		if !strings.Contains(body, token) {
			t.Fatalf("users page should use new-api style group badge token %s", token)
		}
	}
	drawer := marketplaceFrontendFunctionBody(body, "function renderUserDrawer()")
	if drawer == "" {
		t.Fatalf("user drawer render function not found")
	}
	if strings.Contains(drawer, "<select name=\"model_group_ids\" multiple") || strings.Contains(drawer, "class=\"compact-multi\"") {
		t.Fatalf("user drawer should use tag/picker model group selection, not a native large multi-select")
	}
	for _, token := range []string{"modelGroupPicker", "selected-model-groups", "model-group-picker"} {
		if !strings.Contains(body, token) {
			t.Fatalf("user drawer should expose tag/picker model group selection token %s", token)
		}
	}
	groups := marketplaceFrontendFunctionBody(body, "function pgUserGroups()")
	if groups == "" {
		t.Fatalf("model groups render function not found")
	}
	if strings.Contains(groups, "<h3>添加模型分组</h3>") || strings.Contains(groups, "name=\"model_allowlist\" placeholder") {
		t.Fatalf("model group page should use drawer and model picker, not inline CSV form")
	}
	groupDrawer := marketplaceFrontendFunctionBody(body, "function renderUserGroupDrawer()")
	saveGroup := marketplaceFrontendFunctionBody(body, "async function saveUserGroupDrawer(e)")
	if strings.Contains(groups, "default_balance") || strings.Contains(groups, "默认余额") || strings.Contains(groupDrawer, "default_balance") || strings.Contains(groupDrawer, "默认余额") || strings.Contains(saveGroup, "default_balance") ||
		strings.Contains(groups, "兼容倍率") || strings.Contains(groupDrawer, "兼容倍率") || strings.Contains(groupDrawer, "name=\"price_ratio\"") || strings.Contains(saveGroup, "parseFloat(f.get('price_ratio") {
		t.Fatalf("model groups are permission groups only and must not expose balance/quota/ratio fields")
	}
	for _, token := range []string{"model-access-item '+(on?'selected':'')", "classList.toggle(\\'selected\\',this.checked)"} {
		if !strings.Contains(body, token) {
			t.Fatalf("model group picker click contract missing %s", token)
		}
	}
	health := marketplaceFrontendFunctionBody(body, "function pgModelHealth()")
	if health == "" {
		t.Fatalf("model health render function not found")
	}
	if strings.Contains(health, "GPT分组") {
		t.Fatalf("model health group filter must use actual model groups, not hardcoded image labels")
	}
	for _, legacy := range []string{"5 分钟窗口", "模型健康度按 5 分钟窗口统计", "20% 以下标红", "单独映射出的模型按用户可见名称展示", "<span class=\"chip active\">24h</span>"} {
		if strings.Contains(health, legacy) {
			t.Fatalf("model health page should not expose implementation explanation %s", legacy)
		}
	}
	for _, token := range []string{"modelHealthGroups", "setModelHealthGroup", "modelHealthRowsForGroup", "fallbackModelHealthRows", "modelHealthSourceRows"} {
		if !strings.Contains(body, token) {
			t.Fatalf("model health should use real group/model filters token %s", token)
		}
	}
	if strings.Contains(body, "setModelHealthModel") || strings.Contains(health, "<span>模型</span>") {
		t.Fatalf("model health should filter only by group, not by individual model")
	}
	for _, token := range []string{"data-tip", "成功", "失败", "成功率", "0 次 · 成功 0 · 失败 0 · 成功率 100%", "modelHealthWindowSlots", "modelHealthBucketMinutes"} {
		if !strings.Contains(body, token) {
			t.Fatalf("model health bar tooltip contract missing %s", token)
		}
	}
	if strings.Contains(body, "for(var i=287") || strings.Contains(body, "repeat(288") {
		t.Fatalf("model health timeline should be compact, not 24h/288 bars")
	}
	for _, token := range []string{"emptyHealthSegment", "0 次 · 成功 0 · 失败 0 · 成功率 100%", "healthBarClass(100)"} {
		if !strings.Contains(body, token) {
			t.Fatalf("model health missing no-call-is-healthy token %s", token)
		}
	}
}

func TestMarketplaceFrontendIconVisualSystemContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"function uiIcon(", "function iconButton(", "metric-card-icon", "quick-action", "btn-icon-inline", "hero-visual-mark", "login-metric-icon", "workbenchActionIcon"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing icon visual system token %s", token)
		}
	}
	for _, token := range []string{".ui-icon{display:block", ".btn-icon-inline{display:block", ".btn .btn-icon-inline{margin-left:0", ".metric-card-icon,.login-metric-icon,.hero-visual-mark{display:flex!important;align-items:center!important;justify-content:center!important", "metricCard(label,value,icon){return'<div class=\"mini-metric metric-card\">'+metricIcon(icon)", ".metric-card-icon>svg,.login-metric-icon>svg,.hero-visual-mark>svg{position:absolute!important;top:50%!important;left:50%!important;transform:translate(-50%,-50%)!important"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend icon centering contract missing %s", token)
		}
	}
	for _, token := range []string{".drawer-backdrop,.channel-drawer,.key-drawer{animation:none!important", "openUserCreateDrawer(){S.userDrawer={mode:'create'};refreshUserDrawerHost()", "openUserGroupDrawer(id){", "refreshUserGroupDrawerHost()"} {
		if !strings.Contains(body, token) {
			t.Fatalf("drawer stability contract missing %s", token)
		}
	}
	for _, token := range []string{".drawer-backdrop{z-index:1500!important}", ".channel-drawer{width:min(760px,100vw)!important", ".model-drawer,.price-template-drawer{width:min(920px,100vw)!important", ".login-metrics .login-metric-icon{position:absolute!important;left:14px!important;top:50%!important"} {
		if !strings.Contains(body, token) {
			t.Fatalf("drawer/icon final override missing %s", token)
		}
	}
	for _, token := range []string{"channelDrawerHost", "refreshChannelDrawerHost", "openChannelDrawer(idx){", "refreshChannelDrawerHost()"} {
		if !strings.Contains(body, token) {
			t.Fatalf("channel drawer should refresh only drawer host, missing %s", token)
		}
	}
	for _, token := range []string{"var chinaVendors=['DeepSeek','Qwen','Kimi','智谱 GLM','豆包','MiniMax']", "renderOverridePreviewFromText", ".standard-template-card .price-pills{display:grid;grid-template-columns:repeat(2,minmax(0,1fr))"} {
		if !strings.Contains(body, token) {
			t.Fatalf("marketplace UI refinement contract missing %s", token)
		}
	}
	for _, token := range []string{".workbench-page .quick-actions{grid-template-columns:repeat(3,minmax(0,1fr))", "pricing-submodule-tabs", "pricingModuleBody", "setPricingTab", "channel-models-action textarea", ".channel-drawer .mapping-row{grid-template-columns:minmax(0,1fr) 24px minmax(0,1fr) 34px"} {
		if !strings.Contains(body, token) {
			t.Fatalf("balanced first-viewport UI contract missing %s", token)
		}
	}
	billing := marketplaceFrontendFunctionBody(body, "function pgUsage()")
	if strings.Contains(billing, "onclick=\"exportBillDetails()\">导出 CSV</button></div>'") {
		t.Fatalf("bill export action should not occupy a standalone filter-grid column")
	}
	if !strings.Contains(billing, "bill-export-action") {
		t.Fatalf("bill export action should live in the usage card header toolbar")
	}
	for _, token := range []string{"publicHomeBrandChips(['OpenAI','Claude','Gemini'", "<h3>映射测试</h3>"} {
		if strings.Contains(body, token) {
			t.Fatalf("marketplace UI should not contain obsolete token %s", token)
		}
	}
	if strings.Contains(body, `<button class="btn btn-p">登录</button>`) || strings.Contains(body, `<button class="btn btn-p">注册</button>`) {
		t.Fatalf("primary auth actions should use icon buttons, not dry text-only buttons")
	}
}

func TestMarketplaceFrontendChannelListDensityContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	start := strings.Index(body, "function pgChannels(){")
	end := strings.Index(body, "function channelModelsFromInput(){")
	if start < 0 || end <= start {
		t.Fatalf("channel list render function not found")
	}
	channelList := body[start:end]
	if strings.Contains(channelList, "var keyText=c.api_key_set") || strings.Contains(channelList, "已保存密钥") || strings.Contains(channelList, "未保存密钥") {
		t.Fatalf("channel list should not show saved-key noise in the primary channel cell")
	}
	if strings.Contains(channelList, "brandLine(c.name,c.provider_type") || strings.Contains(channelList, "brandAvatar(channelBrandValue(c),'tiny')+esc(c.provider_type") {
		t.Fatalf("channel list should not repeat provider type twice in the channel cell")
	}
	if !strings.Contains(channelList, "channelSummaryLine(c)") {
		t.Fatalf("channel list should use a compact summary line")
	}
	channelDrawer := marketplaceFrontendFunctionBody(body, "function renderChannelDrawer()")
	if strings.Contains(channelDrawer, "<textarea name=\"models\" id=\"mktChModels\"") || strings.Contains(channelDrawer, "<input name=\"models\" id=\"mktChModels\"") {
		t.Fatalf("channel drawer should manage models as controlled chips, not raw text input")
	}
	for _, token := range []string{"channelModelsChipEditor", "channel-model-chip", "addChannelModelFromInput", "removeChannelModel("} {
		if !strings.Contains(body, token) {
			t.Fatalf("channel drawer missing controlled model chip token %s", token)
		}
	}
	openDrawer := marketplaceFrontendFunctionBody(body, "function openChannelDrawer(idx)")
	if strings.Contains(openDrawer, "S.channelModels=models.length") {
		t.Fatalf("channel drawer should not persist or replay fetched upstream model lists; fetch results are transient")
	}
	if !strings.Contains(body, "S.channelDraft&&S.channelDraft.model_options") {
		t.Fatalf("saving a channel should preserve saved model options without a fetched upstream list")
	}
}

func TestMarketplaceFrontendAccountAndUsageLayoutContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	if strings.Contains(body, `<div class="page"><div class="stats"><div class="stat"><div class="sv">'+money(u.balance`) {
		t.Fatalf("account page should not use oversized legacy stat cards as the primary layout")
	}
	if !strings.Contains(body, "account-shell") || !strings.Contains(body, "account-summary") {
		t.Fatalf("account page should use compact account shell layout")
	}
	for _, token := range []string{"profileDrawerHost", "openProfileDrawer('profile')", "openProfileDrawer('password')", "renderProfileDrawer", "refreshProfileDrawerHost"} {
		if !strings.Contains(body, token) {
			t.Fatalf("profile page should use drawer editing token %s", token)
		}
	}
	profile := marketplaceFrontendFunctionBody(body, "function pgProfileSettings()")
	if strings.Contains(profile, "<h3>个人资料</h3>") || strings.Contains(profile, "<h3>修改密码</h3>") {
		t.Fatalf("profile/password edit forms should be opened in a drawer, not shown as two uneven cards")
	}
	if strings.Contains(body, `colspan="8">'+em('暂无使用记录')`) {
		t.Fatalf("usage table empty state colspan must match visible columns")
	}
	if !strings.Contains(body, "usage-table") {
		t.Fatalf("usage page should use explicit usage-table layout hook")
	}
}

func TestMarketplaceFrontendPricingTemplatesAndChannelFetchContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"STANDARD_PRICE_TEMPLATES", "DeepSeek", "MiniMax", "GLM", "应用标准定价", "standard-template-grid", "openModelFromTemplate", "channelModelsLoading", "vendor-tabs", "renderVendorTabs", "modelPriceHTML", "brandIconPath", "priceTemplateDrawerHost", "openPriceTemplateDrawer", "renderModelSquareBody", "renderModelAssetVendorBody", "inferModelModalities", "modelCapabilityPreset", "toggleFetchedModelModality", "channelModelOptionsForPayload", "modality-chip", "model_options", "input_modalities", "output_modalities", "modelModalitySelector", "modelInputModalities", "modelOutputModalities", "pricingTemplatePage", "modelAssetsPage"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing pricing template token %s", token)
		}
	}
	if strings.Contains(body, "能力类型") || strings.Contains(body, "capability-preset") || strings.Contains(body, "setFetchedModelPreset") || strings.Contains(body, "capabilityPresetOptions") {
		t.Fatalf("channel model preview should not expose a separate capability type preset; type is derived from input/output modalities")
	}
	if !strings.Contains(body, "fetched-models-card") || !strings.Contains(body, "fetched-model-row") {
		t.Fatalf("channel model preview after fetch should use compact fetched-models layout")
	}
	if !strings.Contains(body, "点击模型即可加入支持模型") || !strings.Contains(body, "全部加入") {
		t.Fatalf("channel model preview should add fetched models directly into the models field")
	}
	preview := marketplaceFrontendFunctionBody(body, "function renderChannelModelPreview()")
	if strings.Contains(preview, "natural-map") || strings.Contains(preview, " → ") {
		t.Fatalf("channel fetch preview should show only model names, not natural a-to-a mappings")
	}
	if strings.Contains(body, "p.url?' · '") || strings.Contains(body, "res.url||''") || strings.Contains(body, "source:res.source||''") {
		t.Fatalf("channel model discovery UI should not expose provider /models URL")
	}
	if strings.Contains(body, "async function fetchModels(){") && strings.Contains(body, "S.channelModels={models:res.models||[],selected:selected,total:res.total||0,url") {
		t.Fatalf("fetchModels still stores provider URL in UI state")
	}
	if strings.Contains(body, "'入 '+money") || strings.Contains(body, " / 写 ") || strings.Contains(body, " / 读 ") || strings.Contains(body, " / 出 ") {
		t.Fatalf("model pricing UI should use explicit four-part labels, not compressed 入/写/读/出 strings")
	}
	if strings.Contains(body, "非 Token 成本") || strings.Contains(body, "非 Token 售价") {
		t.Fatalf("model asset form should not force non-token cost/sale fields into the capability/spec section")
	}
	for _, token := range []string{"renderChannelRequestOverrideEditor", "addChannelBodyOverride", "addChannelHeaderOverride", "provider_rewrite", "添加 Body", "添加 Header", "提供商重写"} {
		if !strings.Contains(body, token) {
			t.Fatalf("channel override UI missing token %s", token)
		}
	}
}

func TestMarketplaceFrontendInviteDeletionContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"delInvite", "A.d('/api/marketplace/invites/", "删除邀请码", "邀请码列表"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing invite deletion token %s", token)
		}
	}
	if strings.Contains(body, "<th>创建时间</th></tr>") {
		t.Fatalf("invite table should include an operation column for deletion")
	}
}

func TestBuildMarketplaceModelsForImportPreservesModalities(t *testing.T) {
	models := buildMarketplaceModelsForImport(marketplaceModelImportRequest{
		Models:         []string{"text-embedding-3-small", "qwen-vl-plus"},
		CapabilityTags: []string{"api"},
		ModelOptions: map[string]marketplaceModelImportOption{
			"text-embedding-3-small": {
				InputModalities:  []string{"text"},
				OutputModalities: []string{"embedding"},
			},
			"qwen-vl-plus": {
				InputModalities:  []string{"image", "text"},
				OutputModalities: []string{"text"},
			},
		},
	})
	if len(models) != 2 {
		t.Fatalf("models len = %d", len(models))
	}
	if models[0].Type != "embedding" || models[0].SupportsStream || !stringSliceContains(models[0].CapabilityTags, "input:text") || !stringSliceContains(models[0].CapabilityTags, "output:embedding") {
		t.Fatalf("embedding model modalities not preserved: %#v", models[0])
	}
	if models[1].Type != "vision" || !models[1].SupportsVision || !models[1].SupportsStream || !stringSliceContains(models[1].CapabilityTags, "input:image") || !stringSliceContains(models[1].CapabilityTags, "output:text") {
		t.Fatalf("vision model modalities not preserved: %#v", models[1])
	}
}

func TestInferMarketplaceModelModalitiesHandlesProviderMultimodalFamilies(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		out  []string
	}{
		{name: "gpt-4o-audio-preview", in: []string{"text", "image", "audio"}, out: []string{"text", "audio"}},
		{name: "gemini-1.5-pro", in: []string{"text", "image", "audio", "video"}, out: []string{"text"}},
		{name: "claude-3-5-sonnet-20241022", in: []string{"text", "image"}, out: []string{"text"}},
		{name: "gpt-image-1", in: []string{"text", "image"}, out: []string{"image"}},
	}
	for _, tc := range cases {
		in, out := inferMarketplaceModelModalitiesFromName(tc.name)
		for _, want := range tc.in {
			if !stringSliceContains(in, want) {
				t.Fatalf("%s input = %#v, missing %s", tc.name, in, want)
			}
		}
		for _, want := range tc.out {
			if !stringSliceContains(out, want) {
				t.Fatalf("%s output = %#v, missing %s", tc.name, out, want)
			}
		}
	}
}

func TestBuildMarketplaceModelsFromChannelSyncInfersModalities(t *testing.T) {
	models := buildMarketplaceModelsFromChannelSync(shared.MarketplaceChannel{ProviderType: "openai", ModelOptions: map[string]shared.MarketplaceChannelModelOption{
		"qwen-vl-plus": {Type: "LLM", InputModalities: []string{"text"}, OutputModalities: []string{"text"}},
	}}, []string{"text-embedding-3-small", "qwen-vl-plus", "bge-reranker-v2"})
	if len(models) != 3 {
		t.Fatalf("models len = %d", len(models))
	}
	if models[0].Type != "embedding" || models[0].SupportsStream || models[0].BillingUnit != "token" || !stringSliceContains(models[0].CapabilityTags, "output:embedding") {
		t.Fatalf("embedding sync model = %#v", models[0])
	}
	if models[1].Type != "LLM" || models[1].SupportsVision || !models[1].SupportsStream || !stringSliceContains(models[1].CapabilityTags, "input:text") {
		t.Fatalf("explicit channel option should override inferred vision sync model = %#v", models[1])
	}
	if models[2].Type != "rerank" || models[2].BillingUnit != "request" || models[2].SupportsStream || !stringSliceContains(models[2].CapabilityTags, "output:rerank") {
		t.Fatalf("rerank sync model = %#v", models[2])
	}
}

func TestMarketplaceSelectChannelsForBatchRequiresAllRequestedIDs(t *testing.T) {
	channels := []shared.MarketplaceChannel{{ID: "ch-a", Name: "A"}, {ID: "ch-b", Name: "B"}}
	all, err := marketplaceSelectChannelsForBatch(channels, nil)
	if err != nil || len(all) != 2 {
		t.Fatalf("empty selection should mean all channels, got len=%d err=%v", len(all), err)
	}
	selected, err := marketplaceSelectChannelsForBatch(channels, []string{"ch-b", "ch-a"})
	if err != nil || len(selected) != 2 || selected[0].ID != "ch-b" || selected[1].ID != "ch-a" {
		t.Fatalf("explicit selection should preserve requested IDs, got %#v err=%v", selected, err)
	}
	if _, err := marketplaceSelectChannelsForBatch(channels, []string{"ch-a", "missing"}); err == nil {
		t.Fatalf("missing channel id should fail instead of being silently ignored")
	}
}

func TestMarketplaceFrontendUsageRecordsModuleContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"usage-records", "使用日志", "loadUsageRecords", "client_ip", "Key 使用日志"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing usage records token %s", token)
		}
	}
	start := strings.Index(body, "function pgUsageRecords()")
	end := strings.Index(body, "async function loadUsageRecords")
	if start < 0 || end <= start {
		t.Fatalf("usage records module not found")
	}
	if strings.Contains(body[start:end], "<th>请求</th>") {
		t.Fatalf("usage records should not expose marketplace request id as the primary usage column")
	}
}

func TestMarketplaceFrontendPlaygroundLocalRefreshAndReasoningContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"renderChatMessage", "reasoning-box", "updatePlaygroundKey", "updatePlaygroundModel", "reasoning_content", "splitThinkBlock", "chatMessagesForRequest", "messages:chatMessagesForRequest()"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing playground token %s", token)
		}
	}
	if !strings.Contains(body, "<think[^>]*>") {
		t.Fatalf("playground should collapse provider think blocks with optional attributes")
	}
	if strings.Contains(body, `id="plKey" onchange="S.playKeyID=this.value;S.playgroundResult={};r()`) {
		t.Fatalf("key selection must update local playground state without full page render")
	}
	if strings.Contains(body, `id="plModel" onchange="S.playModel=this.value;chatHist=[];S.playgroundResult={};r()`) {
		t.Fatalf("model selection must not clear the page conversation or full-render")
	}
}

func TestMarketplaceFrontendKeyLocalRefreshContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"keyRowsHTML", "refreshKeyRows", "refreshKeyDrawer", "keyDrawerHost", "keyRows"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing key local refresh token %s", token)
		}
	}
	for _, token := range []string{"key-main-cell", "key-secret-row", "key-quota-cell", "key-limit-cell", "key-scope-cell"} {
		if !strings.Contains(body, token) {
			t.Fatalf("key table should use grouped new-api-style cell layout token %s", token)
		}
	}
	for _, signature := range []string{
		"function openKeyCreateDrawer()",
		"function closeKeyCreateDrawer()",
		"function openKeyDrawer(id)",
		"function closeKeyDrawer()",
		"async function revealKey(id)",
		"function hideKey(id)",
	} {
		fn := marketplaceFrontendFunctionBody(body, signature)
		if fn == "" {
			t.Fatalf("frontend missing function %s", signature)
		}
		if strings.Contains(fn, ";r()") || strings.Contains(fn, "\nr()") {
			t.Fatalf("%s must use local key refresh instead of full page render", signature)
		}
	}
}

func TestMarketplaceFrontendBillingAndOperationalUICleanupContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{
		"这里只显示月度汇总",
		"调用明细已合并到账单明细",
		"普通用户只显示本账号消费",
		"使用记录已作为独立日志模块",
		"每页 50 条，渠道和密钥优先显示名称",
	} {
		if strings.Contains(body, token) {
			t.Fatalf("frontend should not show explanatory helper copy token %s", token)
		}
	}
	billing := marketplaceFrontendFunctionBody(body, "function pgBills()")
	if strings.Contains(billing, `id="billYear" type="number"`) || strings.Contains(billing, `id="billMonth" type="number"`) {
		t.Fatalf("monthly bills should use select controls for year and month")
	}
	for _, token := range []string{"billYearOptions", "billMonthOptions", "<select id=\"billYear\"", "<select id=\"billMonth\""} {
		if !strings.Contains(body, token) {
			t.Fatalf("billing period selector missing token %s", token)
		}
	}
	if !strings.Contains(body, "bill-period-group") {
		t.Fatalf("billing year/month selectors should be visually grouped")
	}
	for _, token := range []string{`class="btn btn-p" onclick="loadBillsFiltered`, `class="btn btn-p" onclick="loadBillDetails`, `class="btn btn-p" onclick="loadUsagePage`, `class="btn btn-p" onclick="loadRequestLogs`, `class="btn btn-p" onclick="loadUsageRecords`, `iconButton('创建密钥','key','btn-p'`} {
		if strings.Contains(body, token) {
			t.Fatalf("passive query/create controls should not be primary blue buttons: %s", token)
		}
	}
	groups := marketplaceFrontendFunctionBody(body, "function userGroupRows()")
	if strings.Contains(groups, "RPM '+(g.rate_limit_per_min||0)") || !strings.Contains(body, "limitDisplay") {
		t.Fatalf("model group zero limits should display as unlimited, not RPM 0 / TPM 0")
	}
	for _, token := range []string{"iconButton('添加渠道','plus','btn-p", "iconButton('创建套餐','plus','btn-p", "iconButton('创建兑换码','plus','btn-p", "iconButton('新增模型','plus','btn-p", "iconButton('添加用户','plus','btn-p", "iconButton('新增模板','plus','btn-p"} {
		if strings.Contains(body, token) {
			t.Fatalf("page-level create/open actions should not be primary blue before click: %s", token)
		}
	}
	for _, token := range []string{".key-table{min-width:860px!important", ".key-table th,.key-table td{padding:8px 10px!important", ".key-secret-row code{padding:4px 6px!important"} {
		if !strings.Contains(body, token) {
			t.Fatalf("key list compact layout missing token %s", token)
		}
	}
	if strings.Contains(body, "有效期：'+esc(fmtDateTime(k.expires_at))+'</span>") || !strings.Contains(body, "key-expiry-date") || !strings.Contains(body, "fmtDateOnly(k.expires_at)") {
		t.Fatalf("key table should render expiry as compact date-only text in a fixed row position")
	}
	for _, token := range []string{".key-table{min-width:760px!important", ".user-config-table td:nth-child(4) .group-pill-list{justify-content:center!important", ".model-square-card .brand-copy span{display:none!important", ".user-balance-line{display:grid", "rateGroupDisplayName", "user-display-cell", ".user-config-table{min-width:1120px!important"} {
		if !strings.Contains(body, token) {
			t.Fatalf("final visual alignment override missing token %s", token)
		}
	}
	users := marketplaceFrontendFunctionBody(body, "function pgUsers()")
	if strings.Contains(users, "默认倍率") || !strings.Contains(users, "rateGroupDisplayName(u.rate_group_name||u.rate_group_id)") {
		t.Fatalf("user table should normalize default rate group to default")
	}
}

func TestMarketplaceFrontendModelCardsDashboardAndHomeCleanupContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	card := marketplaceFrontendFunctionBody(body, "function modelSquareCard(m)")
	if strings.Contains(card, "model-square-upstream") || strings.Contains(card, "model-square-tags") || strings.Contains(card, "visibility_scope") || strings.Contains(card, "modelCapabilityBadges") {
		t.Fatalf("model square cards should not expose upstream, tags, or visibility clutter")
	}
	if strings.Contains(card, "brandLine(m.display_name||m.name,m.name") || !strings.Contains(card, "brandLine(title,''") {
		t.Fatalf("model square card should render model name once, not display name plus internal name")
	}
	assets := marketplaceFrontendFunctionBody(body, "function modelAssetRows(models)")
	if strings.Contains(assets, "上游 ") || strings.Contains(assets, "visibility_scope") || strings.Contains(assets, "modelPriceHTML") || strings.Contains(assets, "price-cost") || strings.Contains(assets, "model-spec") {
		t.Fatalf("model asset rows should not expose upstream, visibility, price blocks, or spec clutter")
	}
	if strings.Contains(assets, "brandLine(m.display_name||m.name,m.name") {
		t.Fatalf("model asset rows should render model name once")
	}
	for _, token := range []string{"compact-source", "model-status-badges", "modelCapabilityBadges(m)"} {
		if !strings.Contains(assets, token) {
			t.Fatalf("model asset rows should use compact modality/status layout token %s", token)
		}
	}
	for _, token := range []string{"modelModalitySummary", "model-square-badges", "price-free", "modelCompactPrice", "model-price-compact"} {
		if !strings.Contains(body, token) {
			t.Fatalf("model square card cleanup missing token %s", token)
		}
	}
	if strings.Contains(card, "bd(free?'免费':'收费'") {
		t.Fatalf("model card status badges should not stack free/paid badge above the model name")
	}
	dashboard := marketplaceFrontendFunctionBody(body, "function dashboardSummaryGrid(st,fin,lat)")
	if strings.Contains(dashboard, "30d 趋势") || strings.Contains(dashboard, "+' 点'") {
		t.Fatalf("dashboard summary should not show unexplained 30d trend point counts")
	}
	trend := marketplaceFrontendFunctionBody(body, "function trendBars(items,formatFn,title,icon)")
	for _, token := range []string{"chart-axis-title", "请求数", "日期"} {
		if !strings.Contains(trend, token) && !strings.Contains(body, token) {
			t.Fatalf("trend chart should expose axis label token %s", token)
		}
	}
	for _, token := range []string{"compactTokenAmount", "24h Tokens"} {
		if !strings.Contains(body, token) {
			t.Fatalf("dashboard token unit formatting missing token %s", token)
		}
	}
	home := marketplaceFrontendFunctionBody(body, "function renderPublicHome()")
	if strings.Contains(home, "public-home-actions'+docsBtn+supportBtn+primary") {
		t.Fatalf("public home should not duplicate the primary login button in the top-right nav")
	}
	square := marketplaceFrontendFunctionBody(body, "function pgSquare()")
	if strings.Contains(square, "进入模型体验','play','btn-p") {
		t.Fatalf("model experience shortcut should not be a primary blue button before click")
	}
	if !strings.Contains(body, "playground-system-prompt") {
		t.Fatalf("playground system prompt needs an explicit layout hook")
	}
}

func TestMarketplaceFrontendListLocalRefreshContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"rechargeOrderRows", "redeemCodeRows", "requestLogRows", "usageRecordRows", "refreshRechargeOrders", "refreshRequestLogs"} {
		if !strings.Contains(body, token) {
			t.Fatalf("frontend missing list local refresh token %s", token)
		}
	}
	for _, signature := range []string{
		"async function loadRechargeOrders(offset)",
		"async function loadRedeemCodes(offset)",
		"async function loadRequestLogs(offset)",
		"async function loadUsageRecords(offset)",
	} {
		fn := marketplaceFrontendFunctionBody(body, signature)
		if fn == "" {
			t.Fatalf("frontend missing function %s", signature)
		}
		if strings.Contains(fn, ";r()") || strings.Contains(fn, "\nr()") || strings.Contains(fn, "refreshContent()") {
			t.Fatalf("%s must use local list refresh instead of full page render", signature)
		}
	}
}

func TestMarketplaceFrontendSystemSettingsLocalRefreshContract(t *testing.T) {
	body := marketplaceFrontendBundleForTest(t)
	for _, token := range []string{"renderSystemSettingsSectionBody", "refreshSystemSettingsSection", "settingsSectionBody", "settingsSectionList", "systemSettingsOptionTabs"} {
		if !strings.Contains(body, token) {
			t.Fatalf("system settings local refresh token missing %s", token)
		}
	}
	for _, token := range []string{
		"['storage','存储']",
		"['performance','性能监控']",
		"['metrics','模型性能指标']",
		"['routing','路由策略']",
		"['websocket','WebSocket']",
		"performance_setting.disk_cache_enabled",
		"performance_setting.monitor_enabled",
		"perf_metrics_setting.enabled",
		"general_setting.max_request_body_mb",
		"general_setting.request_body_storage_strategy",
		"routing.session_sticky_enabled",
		"routing.session_sticky_ttl_seconds",
		"routing.channel_selection_strategy",
		"routing.response_header_passthrough_enabled",
		"routing.response_header_passthrough_allowlist",
		"websocket.auth_enabled",
	} {
		if !strings.Contains(body, token) {
			t.Fatalf("system settings missing new-api operations token %s", token)
		}
	}
	for _, signature := range []string{
		"function openSystemSettingsSection(cat,section)",
		"function setSystemOptionEditorMode(key,mode)",
		"async function saveSystemOptionSection(e)",
	} {
		fn := marketplaceFrontendFunctionBody(body, signature)
		if fn == "" {
			t.Fatalf("frontend missing function %s", signature)
		}
		if strings.Contains(fn, "refreshContent()") || strings.Contains(fn, ";r()") || strings.Contains(fn, "\nr()") {
			t.Fatalf("%s must update only the settings section, not the whole module", signature)
		}
	}
}

func marketplaceFrontendFunctionBody(body, signature string) string {
	start := strings.Index(body, signature)
	if start < 0 {
		return ""
	}
	end := len(body)
	for _, marker := range []string{"\nfunction ", "\nasync function "} {
		if idx := strings.Index(body[start+1:], marker); idx >= 0 && start+1+idx < end {
			end = start + 1 + idx
		}
	}
	return body[start:end]
}

func marketplaceFrontendBundleForTest(t *testing.T) string {
	t.Helper()
	files := []string{
		"../../web/marketplace/index.html",
		"../../web/marketplace/marketplace-logs.js",
		"../../web/marketplace/marketplace-billing.js",
		"../../web/marketplace/marketplace-channels.js",
		"../../web/marketplace/marketplace-keys.js",
		"../../web/marketplace/marketplace-dashboard.js",
		"../../web/marketplace/marketplace-app.js",
		"../../web/marketplace/utility-first.css",
	}
	var b strings.Builder
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestMarketplaceSystemSettingsNormalizePriceTemplates(t *testing.T) {
	settings := normalizeMarketplaceSystemSettings(shared.MarketplaceSystemSettings{PriceTemplates: []shared.MarketplacePriceTemplate{
		{Vendor: "  DeepSeek ", Name: " deepseek-chat ", Display: "", Context: -1, Tags: nil},
		{ID: "dup", Vendor: "MiniMax", Name: "m1"},
		{ID: "dup", Vendor: "MiniMax", Name: "m2"},
		{Vendor: "", Name: "skip"},
	}})
	if len(settings.PriceTemplates) != 3 {
		t.Fatalf("templates = %#v", settings.PriceTemplates)
	}
	first := settings.PriceTemplates[0]
	if first.Vendor != "DeepSeek" || first.Name != "deepseek-chat" || first.Display != "deepseek-chat" || first.Context != 0 || first.ID == "" || first.Tags == nil {
		t.Fatalf("normalized first template = %#v", first)
	}
	if settings.PriceTemplates[1].ID != "dup" || settings.PriceTemplates[2].ID != "dup-2" {
		t.Fatalf("duplicate ids should be made unique: %#v", settings.PriceTemplates)
	}
}

func TestMarketplaceProviderAdapterSelection(t *testing.T) {
	cases := map[string]string{
		"openai":     "openai",
		"openrouter": "openai",
		"deepseek":   "openai",
		"moonshot":   "openai",
		"tongyi":     "openai",
		"zhipu":      "openai",
		"volc":       "openai",
		"cohere":     "openai",
		"ollama":     "openai",
		"anthropic":  "claude",
		"claude":     "claude",
		"google":     "gemini",
		"gemini":     "gemini",
	}
	for provider, want := range cases {
		adapter := marketplaceAdapterForProvider(provider)
		if adapter.Name() != want {
			t.Fatalf("provider %s adapter = %s, want %s", provider, adapter.Name(), want)
		}
	}
}

func TestMarketplaceProviderAdapterCapabilities(t *testing.T) {
	openai := marketplaceAdapterForProvider("openai")
	for _, capability := range []string{"chat", "completion", "embedding", "image", "audio", "rerank", "responses"} {
		if !openai.Supports(capability) {
			t.Fatalf("openai adapter should support %s", capability)
		}
	}
	claude := marketplaceAdapterForProvider("anthropic")
	if !claude.Supports("chat") || claude.Supports("embedding") || claude.Supports("image") {
		t.Fatalf("claude capabilities are wrong")
	}
	gemini := marketplaceAdapterForProvider("gemini")
	if !gemini.Supports("chat") || !gemini.Supports("embedding") || gemini.Supports("rerank") {
		t.Fatalf("gemini capabilities are wrong")
	}
}

func TestMarketplaceProviderAdapterModelFetchContract(t *testing.T) {
	tests := []struct {
		provider string
		baseURL  string
		body     string
		wantURL  string
		wantHead string
		want     []string
	}{
		{provider: "openai", baseURL: "https://api.openai.com/v1", body: `{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`, wantURL: "https://api.openai.com/v1/models", wantHead: "Authorization", want: []string{"gpt-4o", "gpt-4o-mini"}},
		{provider: "ollama", baseURL: "http://node:11434", body: `{"models":[{"name":"qwen2.5:7b"}]}`, wantURL: "http://node:11434/api/tags", want: []string{"qwen2.5:7b"}},
		{provider: "anthropic", baseURL: "https://api.anthropic.com", body: `{"data":[{"id":"claude-3-5-sonnet-20241022"}]}`, wantURL: "https://api.anthropic.com/v1/models", wantHead: "x-api-key", want: []string{"claude-3-5-sonnet-20241022"}},
		{provider: "gemini", baseURL: "https://generativelanguage.googleapis.com", body: `{"models":[{"name":"models/gemini-1.5-pro"}]}`, wantURL: "https://generativelanguage.googleapis.com/v1beta/models?key=secret", want: []string{"gemini-1.5-pro"}},
	}
	for _, tt := range tests {
		adapter := marketplaceAdapterForProvider(tt.provider)
		req, err := adapter.BuildModelsFetchRequest(tt.baseURL, "secret")
		if err != nil {
			t.Fatalf("build request for %s: %v", tt.provider, err)
		}
		if req.URL.String() != tt.wantURL {
			t.Fatalf("%s url = %s, want %s", tt.provider, req.URL.String(), tt.wantURL)
		}
		if tt.wantHead != "" && req.Header.Get(tt.wantHead) == "" {
			t.Fatalf("%s missing header %s", tt.provider, tt.wantHead)
		}
		models, err := adapter.ParseModelsResponse(strings.NewReader(tt.body))
		if err != nil || !reflect.DeepEqual(models, tt.want) {
			t.Fatalf("%s models = %#v err=%v", tt.provider, models, err)
		}
	}
}

func TestMarketplaceProviderAdapterDefaultModels(t *testing.T) {
	claude := marketplaceAdapterForProvider("anthropic")
	if defaults := claude.DefaultModels(); len(defaults) == 0 || !strings.Contains(defaults[0], "claude") {
		t.Fatalf("claude defaults = %#v", defaults)
	}
	gemini := marketplaceAdapterForProvider("google")
	if defaults := gemini.DefaultModels(); len(defaults) == 0 || !strings.Contains(defaults[0], "gemini") {
		t.Fatalf("gemini defaults = %#v", defaults)
	}
	openai := marketplaceAdapterForProvider("openai")
	if defaults := openai.DefaultModels(); len(defaults) != 0 {
		t.Fatalf("openai defaults = %#v", defaults)
	}
}

func TestMarketplaceProviderAdapterConvertsChatRequests(t *testing.T) {
	body := []byte(`{"model":"public","messages":[{"role":"user","content":"hi"}],"max_tokens":12}`)
	openai := marketplaceAdapterForProvider("openai")
	path, out, err := openai.ConvertRequest("/v1/chat/completions", body, "upstream")
	if err != nil || path != "/v1/chat/completions" || string(out) != string(body) {
		t.Fatalf("openai conversion path=%s body=%s err=%v", path, string(out), err)
	}
	reasoningBody := []byte(`{"model":"public","messages":[{"role":"user","content":"hi"}],"max_tokens":12,"reasoning_effort":"high","extra_body":{"google":{"thinking_config":{"thinking_budget":5324,"include_thoughts":true}}}}`)
	path, out, err = openai.ConvertRequest("/v1/chat/completions", reasoningBody, "upstream")
	if err != nil || path != "/v1/chat/completions" || string(out) != string(reasoningBody) {
		t.Fatalf("openai should preserve reasoning params path=%s body=%s err=%v", path, string(out), err)
	}
	claude := marketplaceAdapterForProvider("anthropic")
	path, out, err = claude.ConvertRequest("/v1/chat/completions", body, "claude-3-5-sonnet-20241022")
	if err != nil || path != "/v1/messages" || !strings.Contains(string(out), `"model":"claude-3-5-sonnet-20241022"`) {
		t.Fatalf("claude conversion path=%s body=%s err=%v", path, string(out), err)
	}
	path, out, err = claude.ConvertRequest("/v1/chat/completions", reasoningBody, "claude-3-5-sonnet-20241022")
	if err != nil || !strings.Contains(string(out), `"thinking"`) || !strings.Contains(string(out), `"budget_tokens":16384`) {
		t.Fatalf("claude reasoning conversion path=%s body=%s err=%v", path, string(out), err)
	}
	gemini := marketplaceAdapterForProvider("gemini")
	path, out, err = gemini.ConvertRequest("/v1/chat/completions", body, "gemini-1.5-pro")
	if err != nil || path != "/v1beta/models/gemini-1.5-pro:generateContent" || !strings.Contains(string(out), `"contents"`) {
		t.Fatalf("gemini conversion path=%s body=%s err=%v", path, string(out), err)
	}
	path, out, err = gemini.ConvertRequest("/v1/chat/completions", reasoningBody, "gemini-1.5-pro")
	if err != nil || !strings.Contains(string(out), `"thinkingConfig"`) || !strings.Contains(string(out), `"thinkingBudget":5324`) || !strings.Contains(string(out), `"includeThoughts":true`) {
		t.Fatalf("gemini reasoning conversion path=%s body=%s err=%v", path, string(out), err)
	}
	streamBody := []byte(`{"model":"gemini-public","messages":[{"role":"user","content":"hello"}],"max_tokens":8,"stream":true}`)
	path, out, err = gemini.ConvertRequest("/v1/chat/completions", streamBody, "gemini-1.5-pro")
	if err != nil || path != "/v1beta/models/gemini-1.5-pro:streamGenerateContent?alt=sse" || !strings.Contains(string(out), `"contents"`) {
		t.Fatalf("gemini stream conversion path=%s body=%s err=%v", path, string(out), err)
	}
	ollama := marketplaceAdapterForProvider("ollama")
	path, out, err = ollama.ConvertRequest("/v1/chat/completions", body, "llama3")
	if err != nil || path != "/api/chat" || !strings.Contains(string(out), `"model":"llama3"`) || !strings.Contains(string(out), `"messages"`) {
		t.Fatalf("ollama conversion path=%s body=%s err=%v", path, string(out), err)
	}
}

func TestMarketplaceProviderAdapterAppliesAuth(t *testing.T) {
	openaiReq, _ := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat/completions", nil)
	marketplaceAdapterForProvider("openai").ApplyAuth(openaiReq.Header, "sk-openai")
	if got := openaiReq.Header.Get("Authorization"); got != "Bearer sk-openai" {
		t.Fatalf("openai auth = %q", got)
	}
	claudeReq, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
	marketplaceAdapterForProvider("anthropic").ApplyAuth(claudeReq.Header, "sk-claude")
	if got := claudeReq.Header.Get("x-api-key"); got != "sk-claude" || claudeReq.Header.Get("anthropic-version") == "" {
		t.Fatalf("claude auth key=%q version=%q", got, claudeReq.Header.Get("anthropic-version"))
	}
	geminiReq, _ := http.NewRequest(http.MethodPost, "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent", nil)
	marketplaceAdapterForProvider("gemini").ApplyAuth(geminiReq.Header, "sk-gemini")
	if got := geminiReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("gemini should not set auth header, got %q", got)
	}
}

func TestMarketplaceProviderAdapterRequestURL(t *testing.T) {
	openai := marketplaceAdapterForProvider("openai")
	if got := openai.RequestURL("https://api.example.com/v1", "/v1/chat/completions", "sk"); got != "https://api.example.com/v1/chat/completions" {
		t.Fatalf("openai url = %q", got)
	}
	gemini := marketplaceAdapterForProvider("gemini")
	got := gemini.RequestURL("https://generativelanguage.googleapis.com", "/v1beta/models/gemini-1.5-pro:generateContent", "sk gemini")
	want := "https://generativelanguage.googleapis.com/v1beta/models/gemini-1.5-pro:generateContent?key=sk+gemini"
	if got != want {
		t.Fatalf("gemini url = %q, want %q", got, want)
	}
}

func TestMarketplaceProviderAdapterConvertsResponses(t *testing.T) {
	claudeRaw := []byte(`{"id":"msg_1","model":"claude-3-5-sonnet-20241022","content":[{"type":"text","text":"你好"}],"usage":{"input_tokens":7,"output_tokens":11},"stop_reason":"end_turn"}`)
	converted, ok, err := marketplaceAdapterForProvider("anthropic").ConvertResponseBody("/v1/messages", claudeRaw, "claude-public")
	if err != nil || !ok || !strings.Contains(string(converted), `"object":"chat.completion"`) || !strings.Contains(string(converted), `"model":"claude-public"`) {
		t.Fatalf("claude response ok=%v body=%s err=%v", ok, string(converted), err)
	}
	geminiRaw := []byte(`{"candidates":[{"content":{"parts":[{"text":"你好"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":7,"totalTokenCount":12}}`)
	converted, ok, err = marketplaceAdapterForProvider("gemini").ConvertResponseBody("/v1beta/models/gemini-1.5-pro:generateContent", geminiRaw, "gemini-public")
	if err != nil || !ok || !strings.Contains(string(converted), `"object":"chat.completion"`) || !strings.Contains(string(converted), `"model":"gemini-public"`) {
		t.Fatalf("gemini response ok=%v body=%s err=%v", ok, string(converted), err)
	}
	ollamaRaw := []byte(`{"model":"llama3","message":{"role":"assistant","content":"你好"},"done":true,"prompt_eval_count":5,"eval_count":7}`)
	converted, ok, err = marketplaceAdapterForProvider("ollama").ConvertResponseBody("/api/chat", ollamaRaw, "ollama-public")
	if err != nil || !ok || !strings.Contains(string(converted), `"object":"chat.completion"`) || !strings.Contains(string(converted), `"model":"ollama-public"`) || !strings.Contains(string(converted), `"total_tokens":12`) {
		t.Fatalf("ollama response ok=%v body=%s err=%v", ok, string(converted), err)
	}
	openaiRaw := []byte(`{"id":"chatcmpl-1"}`)
	converted, ok, err = marketplaceAdapterForProvider("openai").ConvertResponseBody("/v1/chat/completions", openaiRaw, "gpt")
	if err != nil || ok || string(converted) != string(openaiRaw) {
		t.Fatalf("openai response ok=%v body=%s err=%v", ok, string(converted), err)
	}
}

func TestMarketplaceRelayCandidatesBuildsChannelsAndProviderFallback(t *testing.T) {
	resolved := marketplaceModelMappingResolution{RequestedModel: "public-qwen", InternalModel: "qwen", UpstreamModel: "qwen-upstream"}
	channels := []shared.MarketplaceChannel{
		{ID: "allowed", BaseURL: "https://allowed.example/v1/", APIKey: "sk-allowed", Models: []string{"qwen"}, ModelMapping: map[string]string{"qwen": "qwen-plus"}, ProviderType: "openai"},
		{ID: "blocked", BaseURL: "https://blocked.example/v1", APIKey: "sk-blocked", Models: []string{"qwen"}, ProviderType: "openai"},
		{ID: "other-model", BaseURL: "https://other.example/v1", APIKey: "sk-other", Models: []string{"glm"}, ProviderType: "openai"},
	}
	group := shared.MarketplaceUserGroup{ID: "grp", Enabled: true, ChannelAllowlist: []string{"allowed"}}
	provider := shared.MarketplaceProvider{ID: "provider", BaseURL: "https://provider.example/v1", APIKey: "sk-provider", Type: "openai", Enabled: true}

	candidates := marketplaceRelayCandidates(resolved, "public-qwen", channels, shared.MarketplaceModel{ProviderID: "provider"}, provider, true, group)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].ChannelID != "allowed" || candidates[0].ProviderID != "provider" || candidates[0].BaseURL != "https://allowed.example/v1" || candidates[0].APIKey != "sk-allowed" {
		t.Fatalf("candidate = %#v", candidates[0])
	}
	if got := marketplaceCandidateUpstreamModel(candidates[0], resolved, "public-qwen"); got != "qwen-plus" {
		t.Fatalf("upstream model = %q", got)
	}

	unscoped := marketplaceRelayCandidates(resolved, "public-qwen", channels[:1], shared.MarketplaceModel{ProviderID: "provider"}, provider, true, shared.MarketplaceUserGroup{ID: "grp", Enabled: true})
	if len(unscoped) != 2 || unscoped[1].ProviderID != "provider" || unscoped[1].ChannelID != "" {
		t.Fatalf("provider fallback candidates = %#v", unscoped)
	}
}

func TestSortMarketplaceChannelsKeepsPriorityBeforeWeight(t *testing.T) {
	channels := []shared.MarketplaceChannel{
		{ID: "weight-heavy", Priority: 1, Weight: 100, HealthStatus: marketplaceChannelStatusHealthy},
		{ID: "priority-high", Priority: 2, Weight: 1, HealthStatus: marketplaceChannelStatusHealthy},
		{ID: "priority-high-b", Priority: 2, Weight: 5, HealthStatus: marketplaceChannelStatusHealthy},
	}
	sortMarketplaceChannels(channels)
	if channels[0].Priority != 2 || channels[1].Priority != 2 || channels[2].ID != "weight-heavy" {
		t.Fatalf("priority should define the first routing tier: %#v", channels)
	}
}

func TestMarketplaceSecretRedactionCoversServiceAndBearerKeys(t *testing.T) {
	input := "Authorization: Bearer cqyd-mkt-abcdefghijklmnopqrstuvwxyz api_key=sk-abcdefghijklmnopqrstuvwxyz token:cqy_svc_redactionfixture123456789"
	redacted := redactMarketplaceSecretPatterns(input)
	for _, leaked := range []string{"cqyd-mkt-abcdefghijklmnopqrstuvwxyz", "sk-abcdefghijklmnopqrstuvwxyz", "cqy_svc_redactionfixture123456789"} {
		if strings.Contains(redacted, leaked) {
			t.Fatalf("secret leaked in %q", redacted)
		}
	}
	if !strings.Contains(redacted, "Bearer [REDACTED]") || !strings.Contains(redacted, "api_key=[REDACTED]") || !strings.Contains(redacted, "token:[REDACTED]") {
		t.Fatalf("redaction did not preserve safe labels: %q", redacted)
	}
}

func TestMarketplaceAuditSanitizationRedactsNestedSensitiveFields(t *testing.T) {
	clean := sanitizeMarketplaceAuditDetail(map[string]any{
		"authorization":   "Bearer cqyd-mkt-secretsecret",
		"header_override": map[string]any{"X-Trace": "ok", "api_key": "sk-secretsecret"},
		"items":           []any{map[string]any{"password": "pass-secret", "text": "token:cqy_svc_secretsecret"}},
	}).(map[string]any)
	encoded, _ := json.Marshal(clean)
	text := string(encoded)
	for _, leaked := range []string{"cqyd-mkt-secretsecret", "sk-secretsecret", "pass-secret", "cqy_svc_secretsecret"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("sensitive value leaked in %s", text)
		}
	}
}

func TestNormalizeParamOverrideDropsSensitiveFieldsAndRedactsValues(t *testing.T) {
	out := normalizeParamOverride(map[string]any{
		"temperature":   0.2,
		"stream":        true,
		"api_key":       "sk-secretsecret",
		"nested":        map[string]any{"token": "cqy_svc_secretsecret", "safe": "ok"},
		"custom_header": "Bearer cqyd-mkt-secretsecret",
	})
	if _, ok := out["stream"]; ok {
		t.Fatalf("stream should not be overrideable: %#v", out)
	}
	if _, ok := out["api_key"]; ok {
		t.Fatalf("api_key should not be stored: %#v", out)
	}
	encoded, _ := json.Marshal(out)
	text := string(encoded)
	for _, leaked := range []string{"sk-secretsecret", "cqy_svc_secretsecret", "cqyd-mkt-secretsecret"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("override leaked secret in %s", text)
		}
	}
	if !strings.Contains(text, "temperature") || !strings.Contains(text, "safe") {
		t.Fatalf("safe values missing after normalization: %s", text)
	}
}

func TestMarketplaceBillDetailsCSVRedactsDefensively(t *testing.T) {
	items := []shared.MarketplaceBillDetail{{
		Date: "2026-05-30", UserID: "mktu-95d81fff6ef2", Username: "alice", KeyID: "cqy_svc_redactionfixture123456789", Model: "gpt-4o", ChannelID: "mktc-95d81fff6ef2",
		Requests: 1, TotalTokens: 10,
	}}
	csvText, err := marketplaceBillDetailsCSV(items)
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	for _, leaked := range []string{"mktu-95d81fff6ef2", "cqy_svc_redactionfixture123456789", "mktc-95d81fff6ef2"} {
		if strings.Contains(csvText, leaked) {
			t.Fatalf("csv leaked secret in %s", csvText)
		}
	}
}

func TestMarketplaceModelExportPayloadIsPortable(t *testing.T) {
	items := []shared.MarketplaceModel{{
		ID:                   "mktm-internal",
		Name:                 "qwen3",
		DisplayName:          "Qwen 3",
		ProviderID:           "mktp-internal",
		RateGroupID:          "mktr-internal",
		UpstreamModelName:    "qwen/qwen3",
		Aliases:              []string{"qwen-latest"},
		CapabilityTags:       []string{"chat", "tool"},
		VisibilityScope:      "public",
		DefaultParams:        map[string]any{"temperature": 0.2},
		Type:                 "LLM",
		ContextLength:        32768,
		MaxOutputTokens:      4096,
		SupportsFunctionCall: true,
		SupportsStream:       true,
		InputPricePer1K:      0.01,
		OutputPricePer1K:     0.02,
		InputCostPer1K:       0.003,
		OutputCostPer1K:      0.006,
		BillingUnit:          "token",
		Enabled:              true,
	}}

	payload := marketplaceModelExportPayload(items, []string{"qwen3"})
	if payload.Total != 1 || len(payload.Items) != 1 {
		t.Fatalf("payload = %#v", payload)
	}
	item := payload.Items[0]
	if item.ID != "" || item.ProviderID != "" || item.RateGroupID != "" {
		t.Fatalf("export should not carry internal IDs: %#v", item)
	}
	if item.Name != "qwen3" || item.DisplayName != "Qwen 3" || item.UpstreamModelName != "qwen/qwen3" || !item.SupportsStream {
		t.Fatalf("portable fields missing: %#v", item)
	}
}

func TestMarketplaceChannelExportPayloadRedactsSecrets(t *testing.T) {
	items := []shared.MarketplaceChannel{{
		ID:                "mktc-internal",
		Name:              "openai",
		ProviderType:      "openai",
		BaseURL:           "https://api.example.com/v1",
		APIKey:            "sk-secretsecret",
		APIKeys:           []string{"sk-a-secret", "sk-b-secret"},
		APIKeyMode:        "polling",
		APIKeySet:         true,
		Models:            []string{"qwen3"},
		ModelMapping:      map[string]string{"qwen3": "qwen/qwen3"},
		StatusCodeMapping: map[string]int{"429": 503},
		ParamOverride:     map[string]any{"temperature": 0.2},
		HeaderOverride:    map[string]string{"X-Trace": "on"},
		Tags:              []string{"prod"},
		Remark:            "main",
		Enabled:           true,
		Weight:            2,
		Priority:          100,
	}}

	payload := marketplaceChannelExportPayload(items, []string{"mktc-internal"})
	if payload.Total != 1 || len(payload.Items) != 1 {
		t.Fatalf("payload = %#v", payload)
	}
	item := payload.Items[0]
	if item.ID != "" || item.APIKey != "" || len(item.APIKeys) != 0 {
		t.Fatalf("export should not carry internal IDs or secrets: %#v", item)
	}
	if !item.APIKeySet || item.APIKeyMode != "polling" || item.ModelMapping["qwen3"] != "qwen/qwen3" || item.StatusCodeMapping["429"] != 503 {
		t.Fatalf("portable channel fields missing: %#v", item)
	}
	body, _ := json.Marshal(payload)
	for _, leaked := range []string{"sk-secretsecret", "sk-a-secret", "sk-b-secret", "mktc-internal"} {
		if strings.Contains(string(body), leaked) {
			t.Fatalf("channel export leaked %q in %s", leaked, string(body))
		}
	}
}

func TestMarketplaceChannelImportPayloadNormalizesChannels(t *testing.T) {
	req := marketplaceChannelImportRequest{Channels: []shared.MarketplaceChannel{{
		ID:                "mktc-source",
		Name:              " imported ",
		ProviderType:      "OpenAI",
		BaseURL:           "https://api.example.com/v1/",
		APIKey:            "sk-import",
		APIKeys:           []string{"sk-import", "sk-import-2"},
		APIKeyMode:        "polling",
		Models:            []string{" qwen3 ", "qwen3"},
		ModelMapping:      map[string]string{" qwen3 ": " qwen/qwen3 "},
		StatusCodeMapping: map[string]int{" 429 ": 503},
		ParamOverride:     map[string]any{"temperature": 0.2},
		HeaderOverride:    map[string]string{"X-Trace": " on "},
		Tags:              []string{" prod "},
		Remark:            " copied ",
		Weight:            5,
		Priority:          10,
	}}}

	items, err := buildMarketplaceChannelsForImport(req)
	if err != nil {
		t.Fatalf("build import: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %#v", items)
	}
	ch := items[0]
	if ch.ID != "" || ch.Name != "imported" || ch.ProviderType != "openai" || ch.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("basic import normalization failed: %#v", ch)
	}
	if !ch.Enabled || ch.HealthStatus == "" || ch.Models[0] != "qwen3" || ch.ModelMapping["qwen3"] != "qwen/qwen3" {
		t.Fatalf("runtime import fields failed: %#v", ch)
	}
	if ch.APIKey != "sk-import" || len(ch.APIKeys) != 2 || ch.APIKeyMode != "polling" || ch.ChannelInfo.MultiKeySize != 2 {
		t.Fatalf("key import fields failed: %#v", ch)
	}
}

func TestMarketplacePlaygroundKeyRequiresExplicitUserKey(t *testing.T) {
	_, err := (&Server{}).marketplacePlaygroundKey(context.Background(), "user-1", "")
	if err == nil || !strings.Contains(err.Error(), "请先创建") {
		t.Fatalf("empty playground key should require a user key, got %v", err)
	}
}
