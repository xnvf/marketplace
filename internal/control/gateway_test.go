package control

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"marketplace/internal/shared"
)

func TestBearerTokenFromRequest(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer cqy_svc_test")

	token := bearerTokenFromRequest(req)
	if token != "cqy_svc_test" {
		t.Fatalf("token = %q", token)
	}
}

func TestBearerTokenFromRequestRejectsNonBearer(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Basic abc")

	if token := bearerTokenFromRequest(req); token != "" {
		t.Fatalf("token = %q", token)
	}
}

func TestOpenAIUsageFromResponse(t *testing.T) {
	usage := openAIUsageFromResponse([]byte(`{"id":"chatcmpl-1","usage":{"prompt_tokens":12,"completion_tokens":34,"total_tokens":46}}`))
	if usage.PromptTokens != 12 || usage.CompletionTokens != 34 || usage.TotalTokens != 46 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestOpenAIUsageFromResponseFallsBackToTokenSum(t *testing.T) {
	usage := openAIUsageFromResponse([]byte(`{"usage":{"prompt_tokens":5,"completion_tokens":7}}`))
	if usage.TotalTokens != 12 {
		t.Fatalf("total tokens = %d", usage.TotalTokens)
	}
}

func TestOpenAIUsageFromResponseSupportsResponsesAPIUsage(t *testing.T) {
	usage := openAIUsageFromResponse([]byte(`{"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}`))
	if usage.PromptTokens != 3 || usage.CompletionTokens != 4 || usage.TotalTokens != 7 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestOpenAIModelsResponse(t *testing.T) {
	data, err := json.Marshal(openAIModelsResponse(shared.AIServiceInstance{
		ModelAlias:     "qwen-chat",
		OrganizationID: "org-acme",
		CreatedAt:      mustParseTime(t, "2026-05-14T08:00:00Z"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			OwnedBy string `json:"owned_by"`
			Created int64  `json:"created"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Object != "list" || len(payload.Data) != 1 {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Data[0].ID != "qwen-chat" || payload.Data[0].Object != "model" || payload.Data[0].OwnedBy != "org-acme" {
		t.Fatalf("model = %#v", payload.Data[0])
	}
	if payload.Data[0].Created == 0 {
		t.Fatalf("created timestamp not set")
	}
}

func TestOpenAIModelResponse(t *testing.T) {
	model := openAIModelResponse(shared.AIServiceInstance{
		ModelAlias:     "qwen-chat",
		OrganizationID: "org-acme",
		CreatedAt:      mustParseTime(t, "2026-05-14T08:00:00Z"),
	})
	if model.ID != "qwen-chat" || model.Object != "model" || model.OwnedBy != "org-acme" {
		t.Fatalf("model = %#v", model)
	}
	if model.Created == 0 {
		t.Fatalf("created timestamp not set")
	}
}

func TestWriteOpenAIError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeOpenAIError(rec, http.StatusUnauthorized, "missing bearer token", "invalid_request_error")

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", got)
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Message != "missing bearer token" || payload.Error.Type != "invalid_request_error" {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestPoolAIProxyEndpointPreservesQuery(t *testing.T) {
	base, err := url.Parse("http://pool.local:28081")
	if err != nil {
		t.Fatal(err)
	}
	got := poolAIProxyEndpoint(base, "api-version=2026-05-15&trace=abc")
	want := "http://pool.local:28081/api/pool/ai/proxy?api-version=2026-05-15&trace=abc"
	if got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

func TestPoolAIProxyEndpointWithoutQuery(t *testing.T) {
	base, err := url.Parse("http://pool.local:28081/")
	if err != nil {
		t.Fatal(err)
	}
	got := poolAIProxyEndpoint(base, "")
	want := "http://pool.local:28081/api/pool/ai/proxy"
	if got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

func TestBuildPoolEndpointRejectsUnsafeBaseURL(t *testing.T) {
	tests := []string{
		"ftp://pool.local:28081",
		"http://token@pool.local:28081",
		"http://pool.local:28081?next=http://169.254.169.254",
		"http://pool.local:28081#frag",
		"http://pool.local:28081/../admin",
		"http:///missing-host",
	}
	for _, raw := range tests {
		if got, err := buildPoolEndpoint(raw, "/api/pool/tasks", ""); err == nil {
			t.Fatalf("expected %q to be rejected, got endpoint %q", raw, got)
		}
	}
}

func TestBuildPoolEndpointUsesFixedPathAndSanitizedQuery(t *testing.T) {
	got, err := buildPoolEndpoint("pool.local:28081/base/", "/api/pool/ai/proxy", "trace=abc&api-version=2026-05-15")
	if err != nil {
		t.Fatalf("buildPoolEndpoint: %v", err)
	}
	want := "http://pool.local:28081/base/api/pool/ai/proxy?api-version=2026-05-15&trace=abc"
	if got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

func TestBuildPoolEndpointRejectsUnsafeFixedPathAndQuery(t *testing.T) {
	for _, tc := range []struct {
		path     string
		rawQuery string
	}{
		{path: "http://evil.local/api/pool/tasks"},
		{path: "//evil.local/api/pool/tasks"},
		{path: "/api/../admin"},
		{path: "/api/pool/tasks?next=http://evil.local"},
		{path: "/api/pool/tasks#frag"},
		{path: "/api/pool/tasks", rawQuery: "tail=10#frag"},
	} {
		if got, err := buildPoolEndpoint("http://pool.local:28081", tc.path, tc.rawQuery); err == nil {
			t.Fatalf("expected path=%q rawQuery=%q to be rejected, got %q", tc.path, tc.rawQuery, got)
		}
	}
}

func TestWriteOpenAICORSPreflight(t *testing.T) {
	rec := httptest.NewRecorder()
	writeOpenAICORSPreflight(rec)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("allow-origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" {
		t.Fatalf("allow-headers is empty")
	}
}

func TestCopyAndCaptureKeepsResponseTail(t *testing.T) {
	rec := httptest.NewRecorder()
	body := bytes.NewBufferString(strings.Repeat("x", 128) + `data: {"usage":{"prompt_tokens":9,"completion_tokens":3,"total_tokens":12}}`)

	captured := copyAndCapture(rec, body, 96)
	usage := openAIUsageFromResponse(captured)
	if usage.TotalTokens != 12 {
		t.Fatalf("usage = %#v captured=%q", usage, string(captured))
	}
	if rec.Body.Len() == 0 {
		t.Fatalf("response body was not copied")
	}
}

func mustParseTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestBuildGatewayServiceViewsDoNotExposePoolEndpoint(t *testing.T) {
	views := buildGatewayServiceViews([]shared.AIServiceInstance{{
		ID:             "svc-1",
		Name:           "Qwen Service",
		OrganizationID: "org-acme",
		PoolID:         "pool-a001",
		ModelAlias:     "qwen-chat",
		DesiredState:   "running",
		Enabled:        true,
	}}, []shared.Organization{{ID: "org-acme", Name: "Acme"}})
	if len(views) != 1 {
		t.Fatalf("views = %#v", views)
	}
	if views[0].ID != "svc-1" || views[0].ModelAlias != "qwen-chat" || views[0].OrganizationName != "Acme" {
		t.Fatalf("view = %#v", views[0])
	}
	data, err := json.Marshal(views[0])
	if err != nil {
		t.Fatal(err)
	}
	jsonText := string(data)
	for _, forbidden := range []string{"endpoint", "pool_id", "pool-a001", "140.245", "28081"} {
		if strings.Contains(jsonText, forbidden) {
			t.Fatalf("gateway service view leaked %q in %s", forbidden, jsonText)
		}
	}
}

func TestRewriteOpenAIRequestModelForBackendPrefersServedModelAlias(t *testing.T) {
	body := []byte(`{"model":"qwen3-4b","messages":[{"role":"user","content":"hi"}]}`)
	out, changed := rewriteOpenAIRequestModelForBackend(body, "qwen3-4b", shared.AIServiceDeploySpec{ModelAlias: "qwen3-4b", ModelMountPath: "/models/qwen3"})
	if changed || string(out) != string(body) {
		t.Fatalf("served model alias should not be rewritten to mount path: changed=%v body=%s", changed, string(out))
	}
}

func TestRewriteOpenAIRequestModelForBackendFallsBackToModelMountPath(t *testing.T) {
	body := []byte(`{"model":"Qwen2.5-0.5B","messages":[{"role":"user","content":"hi"}]}`)
	out, changed := rewriteOpenAIRequestModelForBackend(body, "Qwen2.5-0.5B", shared.AIServiceDeploySpec{ModelMountPath: "/cqyd/models/Qwen/Qwen2.5-0.5B-Instruct"})
	if !changed {
		t.Fatalf("expected model rewrite")
	}
	var payload struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Model != "/cqyd/models/Qwen/Qwen2.5-0.5B-Instruct" {
		t.Fatalf("model = %q", payload.Model)
	}
}

func TestRewriteOpenAIRequestModelForBackendKeepsUnknownJSON(t *testing.T) {
	body := []byte(`{"messages":[]}`)
	out, changed := rewriteOpenAIRequestModelForBackend(body, "qwen", shared.AIServiceDeploySpec{ModelMountPath: "/models/qwen"})
	if changed || string(out) != string(body) {
		t.Fatalf("unexpected rewrite changed=%v body=%s", changed, string(out))
	}
}

func TestOpenAITokenClassification(t *testing.T) {
	if !isMarketplaceToken("cqyd-mkt-abc") {
		t.Fatalf("marketplace token not detected")
	}
	if isMarketplaceToken("cqy_svc_abc") {
		t.Fatalf("service token should not be marketplace token")
	}
}

func TestServerOpenAIHandlersRejectMarketplaceKeys(t *testing.T) {
	server := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"qwen","messages":[]}`))
	req.Header.Set("Authorization", "Bearer cqyd-mkt-test")
	rec := httptest.NewRecorder()

	server.handleOpenAIChatCompletions(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "missing bearer token") || !strings.Contains(rec.Body.String(), "Marketplace") {
		t.Fatalf("unexpected response: %s", rec.Body.String())
	}
}

func TestMarketplaceModelsEndpointsValidateUserStateContract(t *testing.T) {
	body, err := os.ReadFile("gateway.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	if strings.Count(src, "marketplaceUserCanStartRequest(user)") < 3 {
		t.Fatalf("marketplace key endpoints must validate owning user state")
	}
}

func TestMarketplaceWebSessionRevalidatesUserStateContract(t *testing.T) {
	body, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Server) validateMarketplaceSession",
		"marketplaceUserCanStartRequest(user)",
		"ses.IsAdmin = user.IsAdmin",
		"s.mktClearSession(w, r)",
		`"authenticated": false`,
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace web session validation missing %s", token)
		}
	}
}

func TestMarketplaceGatewaySettlementWriteFailuresAreLoggedContract(t *testing.T) {
	body, err := os.ReadFile("gateway.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"logSettlementErrors := []string{}",
		"recordSettlementErr := func(stage string, err error)",
		"settlement write failed",
		"recordSettlementErr(\"usage\", err)",
		"recordSettlementErr(\"settle_refund\", err)",
		"recordSettlementErr(\"settle_deduct\", err)",
		"recordSettlementErr(\"key_money\", err)",
		"recordSettlementErr(\"key_usage\", err)",
		"recordSettlementErr(\"bill\", err)",
		"recordSettlementErr(\"quota_release\", err)",
		"if err := s.store.CreateMarketplaceUsage",
		"if err := s.store.MarkMarketplaceKeyUsed",
		"if err := s.store.UpsertMarketplaceBill",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace settlement failure logging contract missing %s", token)
		}
	}
	for _, forbidden := range []string{
		"_, _ = s.store.AdjustMarketplaceUserBalance(r.Context()",
		"_, _ = s.store.DeductMarketplaceUserBalance(r.Context()",
		"_ = s.store.IncrementMarketplaceKeyMoneyUsed(r.Context()",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("marketplace settlement write error is still ignored: %s", forbidden)
		}
	}
}

func TestMarketplaceCapabilityFromPath(t *testing.T) {
	cases := map[string]string{
		"/v1/chat/completions":     "chat",
		"/v1/completions":          "completion",
		"/v1/embeddings":           "embedding",
		"/v1/images/generations":   "image",
		"/v1/audio/transcriptions": "audio",
		"/v1/rerank":               "rerank",
		"/v1/responses":            "responses",
	}
	for path, want := range cases {
		if got := marketplaceCapabilityFromPath(path); got != want {
			t.Fatalf("capability for %s = %q, want %q", path, got, want)
		}
	}
	if got := marketplaceCapabilityFromPath("/v1/unknown"); got != "unknown" {
		t.Fatalf("unknown capability = %q", got)
	}
}

func TestWriteMarketplaceUnsupportedCapabilityUsesOpenAIError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeMarketplaceUnsupportedCapability(rec, "/v1/images/generations")
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload openAIErrorPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Type != "invalid_request_error" || !strings.Contains(payload.Error.Message, "image") {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestMarketplaceProxyRequestURLNormalizesVersionedBase(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com":                     "https://api.example.com/v1/chat/completions",
		"https://api.example.com/":                    "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1":                  "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/chat/completions",
	}
	for base, want := range cases {
		if got := marketplaceProxyRequestURL(base, "/v1/chat/completions"); got != want {
			t.Fatalf("request URL for %q = %q, want %q", base, got, want)
		}
	}
}

func TestOpenAIRequestInputModalitiesDetectsChatImagesAndVideos(t *testing.T) {
	body := []byte(`{"model":"vision-video","messages":[{"role":"user","content":[{"type":"text","text":"看一下"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA="}},{"type":"video_url","video_url":{"url":"https://cdn.example.com/demo.mp4"}}]}]}`)
	got := openAIRequestInputModalities("/v1/chat/completions", "application/json", body)
	for _, want := range []string{"text", "image", "video"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("modalities = %#v, missing %s", got, want)
		}
	}
}

func TestOpenAIRequestInputModalitiesDetectsChatAudioAndMultipartAudio(t *testing.T) {
	body := []byte(`{"model":"audio-chat","messages":[{"role":"user","content":[{"type":"text","text":"转写这段音频"},{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}}]}]}`)
	got := openAIRequestInputModalities("/v1/chat/completions", "application/json", body)
	for _, want := range []string{"text", "audio"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("modalities = %#v, missing %s", got, want)
		}
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("model", "whisper-1"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("RIFF....WAVE")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got = openAIRequestInputModalities("/v1/audio/transcriptions", writer.FormDataContentType(), buf.Bytes())
	if len(got) != 1 || got[0] != "audio" {
		t.Fatalf("multipart audio modalities = %#v", got)
	}
}

func TestMarketplaceModelSupportsInputModalities(t *testing.T) {
	textOnly := shared.MarketplaceModel{Name: "qwen", Type: "LLM", CapabilityTags: []string{"input:text"}}
	if err := marketplaceModelSupportsInputModalities(textOnly, []string{"text"}); err != nil {
		t.Fatalf("text model should allow text: %v", err)
	}
	if err := marketplaceModelSupportsInputModalities(textOnly, []string{"text", "image"}); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("text model should reject image, got %v", err)
	}

	vision := shared.MarketplaceModel{Name: "qwen-vl", Type: "vision", SupportsVision: true, CapabilityTags: []string{"input:text", "input:image"}}
	if err := marketplaceModelSupportsInputModalities(vision, []string{"text", "image"}); err != nil {
		t.Fatalf("vision model should allow image: %v", err)
	}
	if err := marketplaceModelSupportsInputModalities(vision, []string{"video"}); err == nil || !strings.Contains(err.Error(), "video") {
		t.Fatalf("vision model should reject video, got %v", err)
	}

	video := shared.MarketplaceModel{Name: "video", Type: "video", CapabilityTags: []string{"input:text", "input:video"}}
	if err := marketplaceModelSupportsInputModalities(video, []string{"text", "video"}); err != nil {
		t.Fatalf("video model should allow video: %v", err)
	}

	audio := shared.MarketplaceModel{Name: "whisper", Type: "audio"}
	if err := marketplaceModelSupportsInputModalities(audio, []string{"audio"}); err != nil {
		t.Fatalf("audio model should allow audio: %v", err)
	}
	if err := marketplaceModelSupportsInputModalities(textOnly, []string{"audio"}); err == nil || !strings.Contains(err.Error(), "audio") {
		t.Fatalf("text model should reject audio, got %v", err)
	}
}

func TestMarketplaceRelayCandidatesSupportingInputModalitiesUsesChannelOptions(t *testing.T) {
	resolved := marketplaceModelMappingResolution{InternalModel: "qwen-vl", UpstreamModel: "qwen-vl"}
	candidates := []marketplaceRelayCandidate{{
		ChannelID:    "text-only",
		ProviderType: "openai",
		RouteReason:  "channel",
		Mapping:      map[string]string{},
		Channel:      shared.MarketplaceChannel{ID: "text-only", Name: "文字渠道", ModelOptions: map[string]shared.MarketplaceChannelModelOption{"qwen-vl": {InputModalities: []string{"text"}}}},
	}, {
		ChannelID:    "vision",
		ProviderType: "openai",
		RouteReason:  "channel",
		Mapping:      map[string]string{},
		Channel:      shared.MarketplaceChannel{ID: "vision", Name: "视觉渠道", ModelOptions: map[string]shared.MarketplaceChannelModelOption{"qwen-vl": {InputModalities: []string{"text", "image"}}}},
	}}
	filtered, errText := marketplaceRelayCandidatesSupportingInputModalities(candidates, resolved, "qwen-vl", []string{"text", "image"})
	if len(filtered) != 1 || filtered[0].ChannelID != "vision" {
		t.Fatalf("filtered = %#v err=%s", filtered, errText)
	}
	if !strings.Contains(errText, "image") {
		t.Fatalf("expected rejected channel reason to mention image, got %q", errText)
	}
}

func TestMarketplaceAdapterSupportsInputModalitiesByProvider(t *testing.T) {
	if err := marketplaceAdapterSupportsInputModalities(marketplaceAdapterForProvider("openai"), []string{"text", "image", "video", "audio"}); err != nil {
		t.Fatalf("openai-compatible should pass multimodal inputs: %v", err)
	}
	if err := marketplaceAdapterSupportsInputModalities(marketplaceAdapterForProvider("gemini"), []string{"text", "image", "video", "audio"}); err != nil {
		t.Fatalf("gemini should pass multimodal inputs: %v", err)
	}
	if err := marketplaceAdapterSupportsInputModalities(marketplaceAdapterForProvider("claude"), []string{"text", "image"}); err != nil {
		t.Fatalf("claude should pass image inputs: %v", err)
	}
	if err := marketplaceAdapterSupportsInputModalities(marketplaceAdapterForProvider("claude"), []string{"video"}); err == nil || !strings.Contains(err.Error(), "video") {
		t.Fatalf("claude should reject video, got %v", err)
	}
	if err := marketplaceAdapterSupportsInputModalities(marketplaceAdapterForProvider("claude"), []string{"audio"}); err == nil || !strings.Contains(err.Error(), "audio") {
		t.Fatalf("claude should reject audio, got %v", err)
	}
}

func TestConvertOpenAIChatRequestToClaudeMessagesPreservesImageBlocks(t *testing.T) {
	body := []byte(`{"model":"claude-public","messages":[{"role":"user","content":[{"type":"text","text":"描述图片"},{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}]}]}`)
	out, err := openAIChatRequestToClaudeMessages(body, "claude-3-5-sonnet-20241022")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 1 || len(payload.Messages[0].Content) != 2 {
		t.Fatalf("messages = %#v", payload.Messages)
	}
	if payload.Messages[0].Content[0]["type"] != "text" || payload.Messages[0].Content[0]["text"] != "描述图片" {
		t.Fatalf("text block = %#v", payload.Messages[0].Content[0])
	}
	source, ok := payload.Messages[0].Content[1]["source"].(map[string]any)
	if payload.Messages[0].Content[1]["type"] != "image" || !ok || source["type"] != "base64" || source["media_type"] != "image/png" || source["data"] != "QUJD" {
		t.Fatalf("image block = %#v", payload.Messages[0].Content[1])
	}
}

func TestConvertOpenAIChatRequestToClaudeMessagesRejectsVideo(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"https://cdn.example.com/a.mp4"}}]}]}`)
	_, err := openAIChatRequestToClaudeMessages(body, "claude-3-5-sonnet-20241022")
	if err == nil || !strings.Contains(err.Error(), "video") {
		t.Fatalf("expected video rejection, got %v", err)
	}
}

func TestConvertOpenAIChatRequestToClaudeMessagesRejectsAudio(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}}]}]}`)
	_, err := openAIChatRequestToClaudeMessages(body, "claude-3-5-sonnet-20241022")
	if err == nil || !strings.Contains(err.Error(), "audio") {
		t.Fatalf("expected audio rejection, got %v", err)
	}
}

func TestConvertOpenAIChatRequestToGeminiGenerateContentPreservesAudio(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"转写"},{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}},{"type":"audio_url","audio_url":{"url":"https://cdn.example.com/demo.mp3"}}]}]}`)
	out, err := openAIChatRequestToGeminiGenerateContent(body)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Contents []struct {
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
				FileData *struct {
					MimeType string `json:"mimeType"`
					FileURI  string `json:"fileUri"`
				} `json:"fileData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Contents) != 1 || len(payload.Contents[0].Parts) != 3 {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Contents[0].Parts[1].InlineData == nil || payload.Contents[0].Parts[1].InlineData.MimeType != "audio/wav" || payload.Contents[0].Parts[1].InlineData.Data != "UklGRg==" {
		t.Fatalf("inline audio part = %#v", payload.Contents[0].Parts[1])
	}
	if payload.Contents[0].Parts[2].FileData == nil || payload.Contents[0].Parts[2].FileData.MimeType != "audio/mpeg" || payload.Contents[0].Parts[2].FileData.FileURI != "https://cdn.example.com/demo.mp3" {
		t.Fatalf("file audio part = %#v", payload.Contents[0].Parts[2])
	}
}

func TestConvertOpenAIChatRequestToGeminiGenerateContentPreservesImageAndVideo(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"分析"},{"type":"image_url","image_url":{"url":"data:image/png;base64,SU1H"}},{"type":"video_url","video_url":{"url":"https://cdn.example.com/demo.mp4"}}]}]}`)
	out, err := openAIChatRequestToGeminiGenerateContent(body)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Contents []struct {
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
				FileData *struct {
					MimeType string `json:"mimeType"`
					FileURI  string `json:"fileUri"`
				} `json:"fileData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Contents) != 1 || len(payload.Contents[0].Parts) != 3 {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Contents[0].Parts[0].Text != "分析" {
		t.Fatalf("text part = %#v", payload.Contents[0].Parts[0])
	}
	if payload.Contents[0].Parts[1].InlineData == nil || payload.Contents[0].Parts[1].InlineData.MimeType != "image/png" || payload.Contents[0].Parts[1].InlineData.Data != "SU1H" {
		t.Fatalf("image part = %#v", payload.Contents[0].Parts[1])
	}
	if payload.Contents[0].Parts[2].FileData == nil || payload.Contents[0].Parts[2].FileData.MimeType != "video/mp4" || payload.Contents[0].Parts[2].FileData.FileURI != "https://cdn.example.com/demo.mp4" {
		t.Fatalf("video part = %#v", payload.Contents[0].Parts[2])
	}
}

func TestConvertOpenAIChatRequestToClaudeMessages(t *testing.T) {
	body := []byte(`{"model":"claude-public","messages":[{"role":"system","content":"你是助手"},{"role":"user","content":"你好"}],"max_tokens":128,"temperature":0.2}`)
	out, err := openAIChatRequestToClaudeMessages(body, "claude-3-5-sonnet-20241022")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Model       string   `json:"model"`
		System      string   `json:"system"`
		MaxTokens   int      `json:"max_tokens"`
		Temperature *float64 `json:"temperature"`
		Messages    []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Model != "claude-3-5-sonnet-20241022" || payload.System != "你是助手" || payload.MaxTokens != 128 {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Temperature == nil || *payload.Temperature != 0.2 {
		t.Fatalf("temperature = %#v", payload.Temperature)
	}
	if len(payload.Messages) != 1 || payload.Messages[0].Role != "user" || payload.Messages[0].Content != "你好" {
		t.Fatalf("messages = %#v", payload.Messages)
	}
}

func TestConvertClaudeMessagesResponseToOpenAIChat(t *testing.T) {
	body := []byte(`{"id":"msg_1","model":"claude-3-5-sonnet-20241022","content":[{"type":"text","text":"你好"}],"usage":{"input_tokens":7,"output_tokens":11},"stop_reason":"end_turn"}`)
	out, err := claudeMessagesResponseToOpenAIChat(body, "claude-public")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Index        int                            `json:"index"`
			FinishReason string                         `json:"finish_reason"`
			Message      struct{ Role, Content string } `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens, CompletionTokens, TotalTokens int `json:",omitempty"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != "msg_1" || payload.Object != "chat.completion" || payload.Model != "claude-public" {
		t.Fatalf("payload = %#v", payload)
	}
	if len(payload.Choices) != 1 || payload.Choices[0].Message.Role != "assistant" || payload.Choices[0].Message.Content != "你好" || payload.Choices[0].FinishReason != "stop" {
		t.Fatalf("choices = %#v", payload.Choices)
	}
}

func TestConvertClaudeStreamEventToOpenAIChunk(t *testing.T) {
	chunk, ok := claudeStreamEventToOpenAIChunk("content_block_delta", []byte(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"你"}}`), "claude-public")
	if !ok || !strings.Contains(string(chunk), `"delta":{"content":"你"}`) {
		t.Fatalf("chunk ok=%v body=%s", ok, string(chunk))
	}
	chunk, ok = claudeStreamEventToOpenAIChunk("message_stop", []byte(`{"type":"message_stop"}`), "claude-public")
	if !ok || !strings.Contains(string(chunk), `"finish_reason":"stop"`) {
		t.Fatalf("stop chunk ok=%v body=%s", ok, string(chunk))
	}
}

func TestConvertGeminiStreamLineToOpenAIChunk(t *testing.T) {
	chunk, ok := geminiStreamLineToOpenAIChunk([]byte(`data: {"candidates":[{"content":{"parts":[{"text":"好"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`), "gemini-public")
	if !ok || !strings.Contains(string(chunk), `"delta":{"content":"好"}`) || !strings.Contains(string(chunk), `"model":"gemini-public"`) {
		t.Fatalf("chunk ok=%v body=%s", ok, string(chunk))
	}
	chunk, ok = geminiStreamLineToOpenAIChunk([]byte(`data: {"candidates":[{"finishReason":"MAX_TOKENS"}]}`), "gemini-public")
	if !ok || !strings.Contains(string(chunk), `"finish_reason":"length"`) {
		t.Fatalf("finish chunk ok=%v body=%s", ok, string(chunk))
	}
	chunk, ok = geminiStreamLineToOpenAIChunk([]byte(`data: {"candidates":[{"finishReason":"SAFETY"}]}`), "gemini-public")
	if !ok || !strings.Contains(string(chunk), `"finish_reason":"content_filter"`) {
		t.Fatalf("safety chunk ok=%v body=%s", ok, string(chunk))
	}
}

func TestWriteGeminiStreamCaptureKeepsUsageAcrossChunks(t *testing.T) {
	rec := httptest.NewRecorder()
	body := strings.NewReader(`data: {"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":3,"totalTokenCount":9}}

` + `data: {"candidates":[{"finishReason":"SAFETY"}]}

`)

	captured := writeGeminiStreamAsOpenAI(rec, body, "gemini-public")
	usage := openAIUsageFromResponse(captured)
	if usage.PromptTokens != 6 || usage.CompletionTokens != 3 || usage.TotalTokens != 9 {
		t.Fatalf("usage = %#v captured=%q", usage, string(captured))
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("stream response missing done: %q", rec.Body.String())
	}
}

func TestWriteClaudeStreamCaptureKeepsUsageAcrossEvents(t *testing.T) {
	rec := httptest.NewRecorder()
	body := strings.NewReader(`event: message_start
data: {"type":"message_start","message":{"id":"msg_stream","usage":{"input_tokens":5,"output_tokens":0}}}

event: content_block_delta
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}

event: message_delta
data: {"type":"message_delta","usage":{"output_tokens":4}}

event: message_stop
data: {"type":"message_stop"}

`)

	captured := writeClaudeStreamAsOpenAI(rec, body, "claude-public")
	usage := openAIUsageFromResponse(captured)
	if usage.PromptTokens != 5 || usage.CompletionTokens != 4 || usage.TotalTokens != 9 {
		t.Fatalf("usage = %#v captured=%q", usage, string(captured))
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("stream response missing done: %q", rec.Body.String())
	}
}

func TestOpenAIRequestWantsStream(t *testing.T) {
	if !openAIRequestWantsStream([]byte(`{"stream":true}`)) {
		t.Fatalf("expected stream")
	}
	if openAIRequestWantsStream([]byte(`{"stream":false}`)) || openAIRequestWantsStream([]byte(`{}`)) {
		t.Fatalf("unexpected stream")
	}
}

func TestEstimateOpenAIRequestTokensIncludesChatInputAndMaxTokens(t *testing.T) {
	body := []byte(`{"model":"qwen","messages":[{"role":"system","content":"system prompt"},{"role":"user","content":"hello world"}],"max_tokens":64}`)
	estimated := estimateOpenAIRequestTokens("/v1/chat/completions", body)
	if estimated < 66 {
		t.Fatalf("estimated tokens = %d, want input estimate plus max_tokens", estimated)
	}
}

func TestOpenAIModelFromMultipartRequest(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("model", "whisper-1"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("RIFF....WAVE")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if got := openAIModelFromRequestBody(writer.FormDataContentType(), buf.Bytes()); got != "whisper-1" {
		t.Fatalf("model = %q, want whisper-1", got)
	}
	if estimate := estimateOpenAIRequestTokensForContent("/v1/audio/transcriptions", writer.FormDataContentType(), buf.Bytes()); estimate < 1 {
		t.Fatalf("estimated tokens = %d, want positive estimate", estimate)
	}
}

func TestBuildMarketplaceUpstreamRequestPreservesMultipartContentType(t *testing.T) {
	body := []byte("multipart payload")
	req, err := buildMarketplaceUpstreamRequest(
		context.Background(),
		http.MethodPost,
		"https://api.example.com/v1/audio/transcriptions",
		"multipart/form-data; boundary=abc",
		http.Header{"X-Trace": []string{"trace-1"}},
		body,
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("Content-Type"); got != "multipart/form-data; boundary=abc" {
		t.Fatalf("content-type = %q", got)
	}
	if got := req.Header.Get("X-Trace"); got != "trace-1" {
		t.Fatalf("x-trace = %q", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("authorization should not be copied, got %q", got)
	}
}

func TestRewriteOpenAIRequestModelNameSupportsMultipart(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("model", "public-audio"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("language", "zh"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("RIFF....WAVE")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	contentType := writer.FormDataContentType()
	out, outContentType := rewriteOpenAIRequestModelNameForContent(contentType, buf.Bytes(), "public-audio", "upstream-audio")
	if !strings.HasPrefix(outContentType, "multipart/form-data; boundary=") {
		t.Fatalf("content type = %q", outContentType)
	}
	if got := openAIModelFromRequestBody(outContentType, out); got != "upstream-audio" {
		t.Fatalf("rewritten model = %q", got)
	}
	if strings.Contains(string(out), "public-audio") {
		t.Fatalf("old model leaked in multipart body: %s", string(out))
	}
}

func TestConvertOpenAIChatRequestToGeminiGenerateContent(t *testing.T) {
	body := []byte(`{"messages":[{"role":"system","content":"系统"},{"role":"user","content":"你好"}],"temperature":0.3,"max_tokens":64}`)
	out, err := openAIChatRequestToGeminiGenerateContent(body)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			Temperature     float64 `json:"temperature"`
			MaxOutputTokens int     `json:"maxOutputTokens"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.SystemInstruction.Parts[0].Text != "系统" || payload.Contents[0].Role != "user" || payload.Contents[0].Parts[0].Text != "你好" || payload.GenerationConfig.MaxOutputTokens != 64 {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestConvertGeminiResponseToOpenAIChat(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"parts":[{"text":"你好"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":7,"totalTokenCount":12}}`)
	out, err := geminiResponseToOpenAIChat(body, "gemini-public")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string                         `json:"finish_reason"`
			Message      struct{ Role, Content string } `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Model != "gemini-public" || len(payload.Choices) != 1 || payload.Choices[0].Message.Content != "你好" || payload.Choices[0].FinishReason != "stop" || payload.Usage.TotalTokens != 12 {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestRateLimiterRefillsGradually(t *testing.T) {
	now := time.Now()
	rl := &rateLimiter{tokens: 1, lastTime: now}
	if !rl.allow(1) {
		t.Fatalf("first request should consume the initial token")
	}
	if rl.allow(1) {
		t.Fatalf("second immediate request should be rate limited")
	}
	rl.lastTime = time.Now().Add(-30 * time.Second)
	if rl.allow(1) {
		t.Fatalf("half a minute should not refill a full token for 1 RPM")
	}
	rl.lastTime = time.Now().Add(-1 * time.Minute)
	if !rl.allow(1) {
		t.Fatalf("one minute should refill one token for 1 RPM")
	}
	if rl.allow(1) {
		t.Fatalf("refill should be capped to the burst size")
	}
}
