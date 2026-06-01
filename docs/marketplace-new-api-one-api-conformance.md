# Marketplace New API / One API Conformance Matrix

This checklist tracks the marketplace gateway against the core behavior of New API and One API.

## P0 Gateway Core

- [x] OpenAI-compatible `/v1/models` requires a valid marketplace key.
- [x] `/v1/models` only returns models that are visible to the key/user group and have a routable channel/provider.
- [x] `/v1/chat/completions` rejects missing bearer tokens with OpenAI-style errors.
- [x] Model not found is returned as OpenAI-style 404.
- [x] Channel model fetch uses provider-specific model endpoint and auth.
- [x] Channel health check uses the same provider adapter as model fetch.
- [x] Channel models can create missing marketplace model assets without overwriting pricing.
- [x] Channel candidates honor model mapping and user-group channel allowlists.
- [x] Channel routing honors health tier, priority, and weighted randomization.
- [x] Key token quota checks include the current estimated request tokens before upstream dispatch.
- [x] Quota deduction failures after upstream success are recorded in request logs.

## P1 Channel / Ability

- [x] `marketplace_abilities` is synchronized after channel/model changes.
- [x] Ability channel lookup feeds the runtime routing candidate list.
- [x] Disabled/manual-disabled/auth-failed/circuit-open channels are excluded.
- [x] Multi-key selection skips disabled keys.
- [x] Disabled multi-key entries recover after the configured channel cooldown.
- [x] Per-key auth failure is covered by live smoke against a mocked upstream.
- [x] Automatic cooldown recovery is unit-tested.

## P2 Mapping / Adapter

- [x] Model mapping supports display names and aliases.
- [x] Model mapping supports chained redirects and cycle protection.
- [x] OpenAI-compatible, Anthropic, Gemini, and Ollama model-fetch contracts are unit-tested.
- [x] OpenAI-compatible, Anthropic, and Gemini chat conversion paths are unit-tested.
- [ ] Real-provider live tests require user-provided keys for Anthropic/Gemini/Ollama.
- [ ] Images/audio/rerank live routing is still unsupported or partial.

## P3 Billing / Limits

- [x] Free models do not require positive balance.
- [x] Priced models require positive balance.
- [x] Precharge/settlement delta is unit-tested.
- [x] Failed upstream paths refund precharged balance before returning errors.
- [x] Key RPM/TPM/IP/expiry checks are unit-tested.
- [x] Key total token quota is checked before upstream dispatch.
- [ ] Model quota is currently deducted after success; a full pre-consume/refund model still needs schema support.
- [ ] Concurrent balance/quota race tests are not complete.

## P4 Logs / Security

- [x] Request logs include request id, channel/provider, user group, stream, retry, precharge, settlement, status, elapsed, error type.
- [x] Secrets are redacted in audit/log helper tests.
- [x] Key list responses hide full key values.
- [x] Recharge callback requires the marketplace integration token.
- [x] User/admin marketplace API boundaries are covered by live smoke.
- [x] User-facing model catalog is scoped to enabled, allowed, and routable models.
- [ ] Browser/UI regression tests for all log tables and CSV exports are not complete.

## P5 Live Smoke

Run:

```bash
MARKETPLACE_ADMIN_PASSWORD='...' \
MARKETPLACE_UPSTREAM_BASE_URL='http://host:28080/v1' \
MARKETPLACE_UPSTREAM_API_KEY='cqy_svc_...' \
./scripts/marketplace_conformance.sh
```

The script validates login, user/admin API boundaries, channel check/fetch, `/v1/models`, chat, missing bearer, model-not-found, key quota overspend, model quota overspend, failed-upstream precharge refund, and multi-key auth-failure isolation with a mocked upstream.
