package serverdb

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceUserGroupContract(t *testing.T) {
	group := shared.MarketplaceUserGroup{ID: "grp", Name: "Pro", PriceRatio: 1.2, ModelAllowlist: []string{"gpt-4o"}, ChannelAllowlist: []string{"ch-1"}, RateLimitPerMin: 60, TPM: 100000, DefaultBalance: 10, Enabled: true}
	if group.PriceRatio != 1.2 || group.DefaultBalance != 10 || len(group.ModelAllowlist) != 1 || len(group.ChannelAllowlist) != 1 {
		t.Fatalf("group contract = %#v", group)
	}
}

func TestMarketplacePasswordHashingUsesBcryptAndLegacyVerify(t *testing.T) {
	hash, err := hashPassword("secret")
	if err != nil {
		t.Fatalf("hashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("new password hash should be bcrypt, got %q", hash)
	}
	if !verifyPassword("secret", hash) {
		t.Fatalf("bcrypt hash did not verify")
	}
	if verifyPassword("wrong", hash) {
		t.Fatalf("wrong password verified against bcrypt hash")
	}
	legacySHA256 := "2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b"
	if !verifyPassword("secret", legacySHA256) {
		t.Fatalf("legacy sha256 password hash should remain verifiable for migration")
	}
}

func TestMarketplacePasswordValidationRejectsWeakValues(t *testing.T) {
	for _, password := range []string{"", "   ", "short7"} {
		if err := validateMarketplacePassword(password); err == nil {
			t.Fatalf("weak password accepted: %q", password)
		}
	}
	if err := validateMarketplacePassword("long-enough"); err != nil {
		t.Fatalf("valid password rejected: %v", err)
	}
}

func TestMarketplaceUserGroupStoreMethodContract(t *testing.T) {
	var list func(*Store, context.Context) ([]shared.MarketplaceUserGroup, error) = (*Store).ListMarketplaceUserGroups
	var create func(*Store, context.Context, shared.MarketplaceUserGroup) (shared.MarketplaceUserGroup, error) = (*Store).CreateMarketplaceUserGroup
	var update func(*Store, context.Context, shared.MarketplaceUserGroup) error = (*Store).UpdateMarketplaceUserGroup
	var get func(*Store, context.Context, string) (shared.MarketplaceUserGroup, error) = (*Store).GetMarketplaceUserGroup
	if list == nil || create == nil || update == nil || get == nil {
		t.Fatalf("store user group method contract missing")
	}
}

func TestMarketplaceDefaultGroupsAreSeededByListContracts(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceDefaultGroups",
		"INSERT INTO marketplace_rate_groups",
		"INSERT INTO marketplace_user_groups",
		"'default'",
		"DO UPDATE SET name='default'",
		"input_ratio,output_ratio,cache_ratio",
		"model_allowlist_json",
		"'[]'",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("default group seed contract missing %s", token)
		}
	}
}

func TestMarketplaceGroupNamesRejectDuplicatesContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceUserGroupNameAvailable",
		"ensureMarketplaceRateGroupNameAvailable",
		"lower(btrim(name))=lower(btrim($1))",
		"分组名称已存在",
		"倍率组名称已存在",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("duplicate group name protection missing %s", token)
		}
	}
}

func TestMarketplaceCreateNameDuplicateAuditContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceModelNameAvailable",
		"ensureMarketplaceChannelNameAvailable",
		"ensureMarketplaceProviderNameAvailable",
		"ensureMarketplaceRechargePlanNameAvailable",
		"LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_channels IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_providers IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_recharge_plans IN SHARE ROW EXCLUSIVE MODE",
		"模型名称",
		"渠道名称",
		"供应商名称",
		"充值套餐名称",
		"%s已存在",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("duplicate create audit protection missing %s", token)
		}
	}
}

func TestMarketplaceDeleteCleanupContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"marketplaceOrphanedModelsAfterChannelDelete",
		"cleanupMarketplaceModelReferencesTx",
		"cleanupMarketplaceModelAllowlistsTx",
		"marketplaceRepairableOrphanModels",
		"DELETE FROM marketplace_quotas WHERE model_id=ANY($1)",
		"UPDATE marketplace_users SET model_group_ids_json=$2 WHERE id=$1",
		"UPDATE marketplace_users SET rate_group_id='default' WHERE rate_group_id=$1",
		"UPDATE marketplace_models SET rate_group_id='default'",
		"UPDATE marketplace_models SET provider_id=''",
		"syncMarketplaceAbilitiesTx(ctx, tx)",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("delete cleanup contract missing %s", token)
		}
	}
}

func TestMarketplaceUserDeleteAndAdminGuardContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"marketplaceCannotRemoveLastAdminTx",
		"DELETE FROM marketplace_rate_windows WHERE scope IN (SELECT 'key:' || id FROM marketplace_keys WHERE user_id=$1)",
		"DELETE FROM marketplace_sessions WHERE user_id=$1",
		"DELETE FROM marketplace_quotas WHERE user_id=$1",
		"DELETE FROM marketplace_keys WHERE user_id=$1",
		"last enabled admin cannot be removed",
		"LOCK TABLE marketplace_users IN SHARE ROW EXCLUSIVE MODE",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("user delete/admin guard contract missing %s", token)
		}
	}
}

func TestMarketplaceKeyWriteContracts(t *testing.T) {
	var createWithOptions func(*Store, context.Context, string, shared.MarketplaceKey) (shared.MarketplaceKey, error) = (*Store).CreateMarketplaceKeyWithOptions
	if createWithOptions == nil {
		t.Fatalf("store key create-with-options method contract missing")
	}
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Store) CreateMarketplaceKeyWithOptions(ctx context.Context, userID string, req shared.MarketplaceKey)",
		"createMarketplaceKeyTx(ctx, tx, userID, req)",
		"ensureMarketplaceKeyNameAvailable",
		"LOCK TABLE marketplace_keys IN SHARE ROW EXCLUSIVE MODE",
		"密钥名称已存在",
		"RowsAffected()",
		"return sql.ErrNoRows",
		"DELETE FROM marketplace_rate_windows WHERE scope=$1",
		"MarketplaceRateWindowScope(\"key\", id)",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace key write contract missing %s", token)
		}
	}
	control, err := os.ReadFile("../control/server.go")
	if err != nil {
		t.Fatal(err)
	}
	handler := string(control)
	if strings.Contains(handler, "_ = s.store.UpdateMarketplaceKey(r.Context(), k)") {
		t.Fatalf("key create handler must not create then silently ignore update errors")
	}
	if !strings.Contains(handler, "CreateMarketplaceKeyWithOptions(r.Context(), ss.UserID, req)") {
		t.Fatalf("key create handler should persist options in one store transaction")
	}
}

func TestMarketplaceLimitValidationRejectsNegativeValues(t *testing.T) {
	keyCases := []shared.MarketplaceKey{
		{Name: "k", TokenQuota: -1},
		{Name: "k", MoneyQuota: -0.01},
		{Name: "k", RateLimitPerMin: -1},
		{Name: "k", TPM: -1},
	}
	for _, tc := range keyCases {
		if err := validateMarketplaceKeyLimits(tc); err == nil {
			t.Fatalf("negative key limit accepted: %#v", tc)
		}
	}
	groupCases := []shared.MarketplaceUserGroup{
		{Name: "g", RateLimitPerMin: -1},
		{Name: "g", TPM: -1},
		{Name: "g", DefaultBalance: -0.01},
	}
	for _, tc := range groupCases {
		if err := validateMarketplaceUserGroupLimits(tc); err == nil {
			t.Fatalf("negative group limit accepted: %#v", tc)
		}
	}
	if err := validateMarketplaceKeyLimits(shared.MarketplaceKey{Name: "k"}); err != nil {
		t.Fatalf("zero key limits should be allowed as unlimited: %v", err)
	}
	if err := validateMarketplaceUserGroupLimits(shared.MarketplaceUserGroup{Name: "g"}); err != nil {
		t.Fatalf("zero group limits should be allowed as unlimited: %v", err)
	}
}

func TestMarketplaceRateGroupValidationRejectsInvalidValues(t *testing.T) {
	for _, tc := range []shared.MarketplaceRateGroup{
		{Name: "bad-input", InputRatio: -0.1},
		{Name: "bad-output", OutputRatio: -0.1},
		{Name: "bad-cache", CacheRatio: -0.1},
	} {
		if err := validateMarketplaceRateGroupValues(tc); err == nil {
			t.Fatalf("invalid rate group accepted: %#v", tc)
		}
	}
	normalized := normalizeMarketplaceStoreRateGroup(shared.MarketplaceRateGroup{Name: "ok"})
	if normalized.InputRatio != 1 || normalized.OutputRatio != 1 || normalized.CacheRatio != 0.5 || !normalized.Enabled {
		t.Fatalf("rate group defaults are inconsistent: %#v", normalized)
	}
	if err := validateMarketplaceRateGroupValues(normalized); err != nil {
		t.Fatalf("valid rate group rejected: %v", err)
	}
}

func TestMarketplaceQuotaValidationRejectsNegativeLimit(t *testing.T) {
	if err := validateMarketplaceQuotaValues(shared.MarketplaceQuota{TokenLimit: -1}); err == nil {
		t.Fatalf("negative quota token limit should be rejected")
	}
	if err := validateMarketplaceQuotaValues(shared.MarketplaceQuota{TokenLimit: 0}); err != nil {
		t.Fatalf("zero quota should remain unlimited: %v", err)
	}
}

func TestMarketplaceRiskSettingsRejectNegativeValues(t *testing.T) {
	cases := []shared.MarketplaceRiskSettings{
		{FailureWindowMinutes: -1},
		{MaxFailuresPerWindow: -1},
		{UserRequestWindowMinutes: -1},
		{MaxUserRequestsPerWindow: -1},
	}
	for _, tc := range cases {
		if err := validateMarketplaceRiskSettings(tc); err == nil {
			t.Fatalf("negative risk setting accepted: %#v", tc)
		}
	}
	if err := validateMarketplaceRiskSettings(shared.MarketplaceRiskSettings{}); err != nil {
		t.Fatalf("zero risk thresholds should be allowed as defaults/disabled: %v", err)
	}
}

func TestMarketplaceRiskSettingsReadErrorsFailClosedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Store) GetMarketplaceRiskSettings(")
	if start < 0 {
		t.Fatalf("GetMarketplaceRiskSettings missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	if strings.Contains(fn, "raw, _ := s.GetRuntimeValue") {
		t.Fatalf("risk settings reads must not ignore runtime read errors")
	}
	for _, token := range []string{
		"return settings, err",
		"json.Unmarshal",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("risk settings fail-closed read contract missing %s", token)
		}
	}
}

func TestMarketplaceStringListJSONFromPayloadRejectsNonArrayJSON(t *testing.T) {
	if _, _, err := marketplaceStringListJSONFromPayload(nil, `{"model":"gpt"}`, "模型权限"); err == nil {
		t.Fatalf("object JSON should not be accepted as a string-list field")
	}
	if _, _, err := marketplaceStringListJSONFromPayload(nil, `"gpt-4o"`, "模型权限"); err == nil {
		t.Fatalf("string JSON should not be accepted as a string-list field")
	}
	values, raw, err := marketplaceStringListJSONFromPayload(nil, `[" gpt-4o ","gpt-4o",""]`, "模型权限")
	if err != nil {
		t.Fatalf("array JSON should be accepted: %v", err)
	}
	if len(values) != 1 || values[0] != "gpt-4o" || raw != `["gpt-4o"]` {
		t.Fatalf("string-list JSON was not normalized: values=%#v raw=%s", values, raw)
	}
	values, raw, err = marketplaceStringListJSONFromPayload([]string{" 10.0.0.1 ", "10.0.0.1"}, `{"ignored":true}`, "IP 白名单")
	if err != nil {
		t.Fatalf("explicit list should take precedence over raw JSON: %v", err)
	}
	if len(values) != 1 || values[0] != "10.0.0.1" || raw != `["10.0.0.1"]` {
		t.Fatalf("explicit string list was not normalized: values=%#v raw=%s", values, raw)
	}
}

func TestMarketplaceModelNameJSONArrayEscapesModelName(t *testing.T) {
	got, err := marketplaceModelNameJSONArray(`bad"model`)
	if err != nil {
		t.Fatalf("model json array: %v", err)
	}
	if got != `["bad\"model"]` {
		t.Fatalf("model JSON array was not escaped: %s", got)
	}
}

func TestMarketplaceRechargeAndRedeemWriteContracts(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceActiveUserTx",
		"CreateMarketplaceRechargeOrder",
		"SELECT id FROM marketplace_users WHERE id=$1 AND disabled=false",
		"LOCK TABLE marketplace_recharge_orders IN SHARE ROW EXCLUSIVE MODE",
		"marketplace_recharge_orders WHERE user_id=$1 AND plan_id=$2 AND status='pending'",
		"RedeemMarketplaceCode",
		"FOR UPDATE",
		"user not found or disabled",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace recharge/redeem write contract missing %s", token)
		}
	}
}

func TestMarketplaceRechargePlanValidationRejectsNegativeValues(t *testing.T) {
	cases := []shared.MarketplaceRechargePlan{
		{Name: "bad-amount", Amount: -1, BonusAmount: 0, CreditAmount: 1, Price: 1},
		{Name: "bad-bonus", Amount: 1, BonusAmount: -1, CreditAmount: 1, Price: 1},
		{Name: "bad-price", Amount: 1, BonusAmount: 0, CreditAmount: 1, Price: -0.01},
		{Name: "bad-credit", Amount: 0, BonusAmount: 0, CreditAmount: 0, Price: 0},
	}
	for _, tc := range cases {
		if err := validateMarketplaceRechargePlanValues(normalizeMarketplaceStoreRechargePlan(tc)); err == nil {
			t.Fatalf("invalid recharge plan accepted: %#v", tc)
		}
	}
	if err := validateMarketplaceRechargePlanValues(normalizeMarketplaceStoreRechargePlan(shared.MarketplaceRechargePlan{Name: "ok", Amount: 100, BonusAmount: 20, Price: 99})); err != nil {
		t.Fatalf("valid recharge plan rejected: %v", err)
	}
}

func TestMarketplaceRechargePlanValidationRejectsNonFiniteValues(t *testing.T) {
	cases := []shared.MarketplaceRechargePlan{
		{Name: "nan-amount", Amount: math.NaN(), BonusAmount: 0, CreditAmount: 1, Price: 1},
		{Name: "inf-amount", Amount: math.Inf(1), BonusAmount: 0, CreditAmount: 1, Price: 1},
		{Name: "nan-bonus", Amount: 1, BonusAmount: math.NaN(), CreditAmount: 1, Price: 1},
		{Name: "inf-bonus", Amount: 1, BonusAmount: math.Inf(1), CreditAmount: 1, Price: 1},
		{Name: "nan-credit", Amount: 1, BonusAmount: 0, CreditAmount: math.NaN(), Price: 1},
		{Name: "inf-credit", Amount: 1, BonusAmount: 0, CreditAmount: math.Inf(1), Price: 1},
		{Name: "nan-price", Amount: 1, BonusAmount: 0, CreditAmount: 1, Price: math.NaN()},
		{Name: "inf-price", Amount: 1, BonusAmount: 0, CreditAmount: 1, Price: math.Inf(1)},
	}
	for _, tc := range cases {
		if err := validateMarketplaceRechargePlanValues(normalizeMarketplaceStoreRechargePlan(tc)); err == nil {
			t.Fatalf("non-finite recharge plan value accepted: %#v", tc)
		}
	}
}

func TestNormalizeMarketplaceRechargePaymentMethod(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{raw: "", want: "manual"},
		{raw: " Manual ", want: "manual"},
		{raw: "wechat_pay", want: "wechat_pay"},
		{raw: "alipay-qr", want: "alipay-qr"},
	}
	for _, tc := range cases {
		got, err := normalizeMarketplaceRechargePaymentMethod(tc.raw)
		if err != nil {
			t.Fatalf("normalize %q: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("normalize %q = %q, want %q", tc.raw, got, tc.want)
		}
	}
	for _, raw := range []string{"bad method", "bad/method", strings.Repeat("a", 33)} {
		if _, err := normalizeMarketplaceRechargePaymentMethod(raw); err == nil {
			t.Fatalf("invalid payment method accepted: %q", raw)
		}
	}
}

func TestMarketplaceWriteRowsAffectedContracts(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceRowsAffected",
		"RowsAffected()",
		"return sql.ErrNoRows",
		"UpdateMarketplaceUserGroup",
		"DeleteMarketplaceUserGroup",
		"UpdateMarketplaceRateGroup",
		"DeleteMarketplaceRateGroup",
		"DeleteMarketplaceQuota",
		"UpdateMarketplaceModel",
		"DeleteMarketplaceProvider",
		"UpdateMarketplaceProvider",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace rows affected contract missing %s", token)
		}
	}
}

func TestMarketplaceModelAndChannelDeletesRequireRowsAffectedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, name := range []string{"DeleteMarketplaceModel", "DeleteMarketplaceChannel"} {
		start := strings.Index(src, "func (s *Store) "+name+"(")
		if start < 0 {
			t.Fatalf("%s missing", name)
		}
		fn := src[start:]
		if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
			fn = fn[:next+1]
		}
		if !strings.Contains(fn, "ensureMarketplaceRowsAffected(res)") {
			t.Fatalf("%s must verify delete rows affected", name)
		}
	}
}

func TestMarketplaceUserWriteRowsAffectedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fn := func(name string) string {
		start := strings.Index(src, name)
		if start < 0 {
			t.Fatalf("function missing %s", name)
		}
		part := src[start:]
		if next := strings.Index(part[1:], "\nfunc "); next >= 0 {
			part = part[:next+1]
		}
		return part
	}
	required := map[string][]string{
		"func (s *Store) DeleteMarketplaceUser(ctx context.Context": {
			"res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_users WHERE id=$1`, id)",
			"ensureMarketplaceRowsAffected(res)",
		},
		"func (s *Store) UpdateMarketplaceUser(ctx context.Context": {
			"res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET display_name=$2",
			"ensureMarketplaceRowsAffected(res)",
		},
	}
	for name, tokens := range required {
		part := fn(name)
		for _, token := range tokens {
			if !strings.Contains(part, token) {
				t.Fatalf("user write rows-affected contract missing %s in %s", token, name)
			}
		}
	}
}

func TestMarketplaceReferenceValidationContracts(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceActiveUserTx(ctx, tx, userID)",
		"ensureMarketplaceActiveUserTx(ctx, tx, q.UserID)",
		"ensureMarketplaceModelExistsTx",
		"validateMarketplaceUserGroupRefsTx",
		"SELECT id FROM marketplace_models WHERE id=$1 AND enabled=true",
		"SELECT default_balance FROM marketplace_user_groups WHERE id=$1 AND enabled=true",
		"SELECT id FROM marketplace_rate_groups WHERE id=$1 AND enabled=true",
		"quota model not found or disabled",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace reference validation contract missing %s", token)
		}
	}
}

func TestMarketplaceSelfServiceWritesRequireActiveUserContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"UPDATE marketplace_users SET display_name=$2 WHERE id=$1 AND disabled=false",
		"ensureMarketplaceActiveUserTx(ctx, tx, userID)",
		"INSERT INTO marketplace_user_settings",
		"SELECT password_hash FROM marketplace_users WHERE id=$1 AND disabled=false",
		"UPDATE marketplace_users SET password_hash=$1 WHERE id=$2 AND disabled=false",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("self-service active-user write contract missing %s", token)
		}
	}
}

func TestMarketplaceBulkModelUpdateMustAffectEveryRequestedIDContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Store) BulkUpdateMarketplaceModels(",
		"res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_models SET `",
		"rows, _ := res.RowsAffected()",
		"if int(rows) != len(ids)",
		"return sql.ErrNoRows",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("bulk model update rows-affected contract missing %s", token)
		}
	}
}

func TestMarketplaceAdminCreateUserInitialBalanceIsTransactionalContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Store) CreateMarketplaceUserWithOptions(ctx context.Context, username, password, displayName, groupID, rateGroupID string, modelGroupIDs []string, initialBalance float64)",
		"balanceKind := \"group_default\"",
		"if initialBalance > 0",
		"balanceKind = \"admin_initial\"",
		"balanceDescription = \"管理员初始额度\"",
		"createMarketplaceUserTx(ctx, tx, username, password, displayName, groupID, rateGroupID, modelGroupIDs, initialBalance, balanceKind, balanceDescription)",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("admin create-user initial balance transaction contract missing %s", token)
		}
	}
	control, err := os.ReadFile("../control/server.go")
	if err != nil {
		t.Fatal(err)
	}
	handler := string(control)
	for _, token := range []string{
		"InitialBalance",
		"`json:\"initial_balance\"`",
		"CreateMarketplaceUserWithOptions(r.Context(), p.Username, p.Password, p.DisplayName, p.GroupID, p.RateGroupID, normalizeStringList(p.ModelGroupIDs), p.InitialBalance)",
	} {
		if !strings.Contains(handler, token) {
			t.Fatalf("admin create-user handler initial balance contract missing %s", token)
		}
	}
}

func TestMarketplaceCodeCreateRejectsDuplicatesContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"ensureMarketplaceInviteCodeAvailable",
		"ensureMarketplaceRedeemCodeAvailable",
		"SELECT id FROM marketplace_invite_codes WHERE upper(btrim(code))=upper(btrim($1))",
		"SELECT id FROM marketplace_redeem_codes WHERE upper(btrim(code))=upper(btrim($1))",
		"邀请码已存在",
		"兑换码已存在",
		"LOCK TABLE marketplace_invite_codes IN SHARE ROW EXCLUSIVE MODE",
		"LOCK TABLE marketplace_redeem_codes IN SHARE ROW EXCLUSIVE MODE",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("marketplace code duplicate-create contract missing %s", token)
		}
	}
}

func TestMarketplaceRedeemCodeCannotBeReusedBySameUserContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Store) RedeemMarketplaceCode(")
	if start < 0 {
		t.Fatalf("RedeemMarketplaceCode missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"marketplace_balance_transactions WHERE user_id=$1 AND reference_id=$2 AND kind='redeem'",
		"redeem code already used by user",
		"upper(btrim(code))=upper(btrim($1))",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("redeem single-user-use contract missing %s", token)
		}
	}
	createStart := strings.Index(src, "func (s *Store) CreateMarketplaceRedeemCode(")
	if createStart < 0 {
		t.Fatalf("CreateMarketplaceRedeemCode missing")
	}
	createFn := src[createStart:]
	if next := strings.Index(createFn[1:], "\nfunc "); next >= 0 {
		createFn = createFn[:next+1]
	}
	if !strings.Contains(createFn, "if code.CreditAmount <= 0") || !strings.Contains(createFn, "兑换码额度必须大于 0") {
		t.Fatalf("redeem code creation should reject non-positive credit")
	}
}

func TestMarketplaceCodeCreateStartsUnused(t *testing.T) {
	invite := normalizeMarketplaceStoreInviteCode(shared.MarketplaceInviteCode{Code: "INV", MaxUses: 5, UsedCount: -10, Enabled: true})
	if invite.UsedCount != 0 {
		t.Fatalf("new invite should start unused, got %#v", invite)
	}
	redeem := normalizeMarketplaceStoreRedeemCode(shared.MarketplaceRedeemCode{Code: "PROMO", CreditAmount: 10, MaxUses: 5, UsedCount: -10, Enabled: true})
	if redeem.UsedCount != 0 {
		t.Fatalf("new redeem code should start unused, got %#v", redeem)
	}
	redeem = normalizeMarketplaceStoreRedeemCode(shared.MarketplaceRedeemCode{Code: "PROMO", CreditAmount: 10, MaxUses: 5, UsedCount: 3, Enabled: true})
	if redeem.UsedCount != 0 {
		t.Fatalf("client-supplied used count should not be persisted on create, got %#v", redeem)
	}
}

func TestMarketplaceRechargeConfirmationIsIdempotentContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Store) ConfirmMarketplaceRechargeOrder(")
	if start < 0 {
		t.Fatalf("ConfirmMarketplaceRechargeOrder missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		"status='pending'",
		"if errors.Is(err, sql.ErrNoRows)",
		"SELECT id,user_id,plan_id,plan_name,amount,bonus_amount,credit_amount,payable_amount,currency,status,payment_method,callback_json,created_at,paid_at FROM marketplace_recharge_orders WHERE id=$1",
		"if order.Status == \"paid\"",
		"return order, tx.Commit()",
		"recharge order is not pending",
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("recharge confirmation idempotency contract missing %s", token)
		}
	}
}

func TestMarketplaceChannelAndAccountingRowsAffectedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fn := func(name string) string {
		start := strings.Index(src, name)
		if start < 0 {
			t.Fatalf("function missing %s", name)
		}
		part := src[start:]
		if next := strings.Index(part[1:], "\nfunc "); next >= 0 {
			part = part[:next+1]
		}
		return part
	}
	required := map[string][]string{
		"func (s *Store) UpdateMarketplaceChannel(ctx context.Context":             {"ensureMarketplaceRowsAffected(res)"},
		"func (s *Store) BulkUpdateMarketplaceChannelsEnabled(ctx context.Context": {"rows, _ := res.RowsAffected()", "if int(rows) != len(ids)"},
		"func (s *Store) UpdateMarketplaceChannelRuntimeState(ctx context.Context": {"ensureMarketplaceRowsAffected(res)"},
		"func (s *Store) UpdateMarketplaceChannelBalance(ctx context.Context":      {"ensureMarketplaceRowsAffected(res)"},
		"func (s *Store) IncrementMarketplaceKeyMoneyUsed(ctx context.Context":     {"ensureMarketplaceRowsAffected(res)"},
		"func (s *Store) MarkMarketplaceKeyUsed(ctx context.Context":               {"ensureMarketplaceRowsAffected(res)"},
	}
	for name, tokens := range required {
		part := fn(name)
		for _, token := range tokens {
			if !strings.Contains(part, token) {
				t.Fatalf("marketplace channel/accounting rows-affected contract missing %s in %s", token, name)
			}
		}
	}
}

func TestMarketplaceModelImportUsesLockedNameUpsertContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	fn := func(name string) string {
		start := strings.Index(src, name)
		if start < 0 {
			t.Fatalf("function missing %s", name)
		}
		part := src[start:]
		if next := strings.Index(part[1:], "\nfunc "); next >= 0 {
			part = part[:next+1]
		}
		return part
	}
	for _, name := range []string{
		"func (s *Store) UpsertMarketplaceModels(ctx context.Context",
		"func (s *Store) CreateMissingMarketplaceModels(ctx context.Context",
	} {
		part := fn(name)
		for _, token := range []string{
			"tx, err := s.pg.BeginTx(ctx, nil)",
			"LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE",
			"seenNames := map[string]struct{}{}",
			"tx.QueryRowContext",
			"tx.ExecContext",
			"return out, tx.Commit()",
		} {
			if !strings.Contains(part, token) {
				t.Fatalf("marketplace model import locking contract missing %s in %s", token, name)
			}
		}
	}
}
