package serverdb

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"

	"marketplace/internal/shared"
)

func TestMarketplaceRegistrationContract(t *testing.T) {
	settings := shared.MarketplaceRegistrationSettings{RegisterEnabled: true, InviteRequired: true, DefaultBalance: 5, DefaultGroupID: "grp-basic"}
	if !settings.RegisterEnabled || !settings.InviteRequired || settings.DefaultBalance != 5 || settings.DefaultGroupID == "" {
		t.Fatalf("settings contract = %#v", settings)
	}
	invite := shared.MarketplaceInviteCode{Code: "INVITE-1", MaxUses: 1, UsedCount: 0, Enabled: true}
	if invite.Code == "" || !invite.Enabled {
		t.Fatalf("invite contract = %#v", invite)
	}
}

func TestMarketplaceRegistrationStoreMethodContract(t *testing.T) {
	var getSettings func(*Store, context.Context) (shared.MarketplaceRegistrationSettings, error) = (*Store).GetMarketplaceRegistrationSettings
	var putSettings func(*Store, context.Context, shared.MarketplaceRegistrationSettings) error = (*Store).PutMarketplaceRegistrationSettings
	var createInvite func(*Store, context.Context, shared.MarketplaceInviteCode) (shared.MarketplaceInviteCode, error) = (*Store).CreateMarketplaceInviteCode
	var useInvite func(*Store, context.Context, string) (shared.MarketplaceInviteCode, error) = (*Store).UseMarketplaceInviteCode
	var deleteInvite func(*Store, context.Context, string) error = (*Store).DeleteMarketplaceInviteCode
	var register func(*Store, context.Context, string, string, string, shared.MarketplaceRegistrationSettings, string) (shared.MarketplaceUser, error) = (*Store).RegisterMarketplaceUser
	if getSettings == nil || putSettings == nil || createInvite == nil || useInvite == nil || deleteInvite == nil || register == nil {
		t.Fatalf("registration store contract missing")
	}
}

func TestMarketplaceRegistrationSettingsValidationRejectsInvalidDefaultBalance(t *testing.T) {
	for _, balance := range []float64{-0.01, math.NaN(), math.Inf(1)} {
		err := validateMarketplaceRegistrationSettings(shared.MarketplaceRegistrationSettings{RegisterEnabled: true, DefaultBalance: balance})
		if err == nil {
			t.Fatalf("invalid default balance accepted: %v", balance)
		}
	}
	if err := validateMarketplaceRegistrationSettings(shared.MarketplaceRegistrationSettings{RegisterEnabled: true, DefaultBalance: 10}); err != nil {
		t.Fatalf("valid registration settings rejected: %v", err)
	}
}

func TestMarketplaceRegistrationIsTransactionalContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, token := range []string{
		"func (s *Store) RegisterMarketplaceUser(",
		"func (s *Store) CreateMarketplaceUserWithOptions(",
		"tx, err := s.pg.BeginTx(ctx, nil)",
		"UPDATE marketplace_invite_codes SET used_count=used_count+1",
		"INSERT INTO marketplace_users",
		"INSERT INTO marketplace_balance_transactions",
		"return u, tx.Commit()",
	} {
		if !strings.Contains(src, token) {
			t.Fatalf("transactional registration contract missing %s", token)
		}
	}
	control, err := os.ReadFile("../control/server.go")
	if err != nil {
		t.Fatal(err)
	}
	handler := string(control)
	start := strings.Index(handler, "func (s *Server) handleMarketplaceRegister(")
	if start < 0 {
		t.Fatalf("register handler missing")
	}
	registerHandler := handler[start:]
	if next := strings.Index(registerHandler[1:], "\nfunc "); next >= 0 {
		registerHandler = registerHandler[:next+1]
	}
	if !strings.Contains(registerHandler, "RegisterMarketplaceUser") || strings.Contains(registerHandler, "UseMarketplaceInviteCode") {
		t.Fatalf("register handler must delegate to transactional store registration")
	}
}

func TestMarketplaceRegistrationSettingsReadErrorsFailClosedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Store) GetMarketplaceRegistrationSettings(")
	if start < 0 {
		t.Fatalf("GetMarketplaceRegistrationSettings missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		`raw, _ := s.GetRuntimeValue`,
		`settings.DefaultGroupID, _ = s.GetRuntimeValue`,
		`settings.DefaultBalance, _ = strconv.ParseFloat`,
	} {
		if strings.Contains(fn, token) {
			t.Fatalf("registration settings must not ignore read/parse errors: %s", token)
		}
	}
	for _, token := range []string{
		`return settings, err`,
		`return settings, fmt.Errorf("marketplace registration setting`,
		`strconv.ParseFloat(raw, 64)`,
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("registration settings fail-closed contract missing %s", token)
		}
	}
}

func TestMarketplaceSystemSettingsReadErrorsFailClosedContract(t *testing.T) {
	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	start := strings.Index(src, "func (s *Store) GetMarketplaceSystemSettings(")
	if start < 0 {
		t.Fatalf("GetMarketplaceSystemSettings missing")
	}
	fn := src[start:]
	if next := strings.Index(fn[1:], "\nfunc "); next >= 0 {
		fn = fn[:next+1]
	}
	for _, token := range []string{
		`registration, _ := s.GetMarketplaceRegistrationSettings(ctx)`,
		`_, _ := s.GetRuntimeValue`,
		`raw, _ := s.GetRuntimeValue`,
		`settings.PlatformName, _ = s.GetRuntimeValue`,
		`settings.DefaultRPM, _ = strconv.Atoi(raw)`,
		`_ = json.Unmarshal`,
	} {
		if strings.Contains(fn, token) {
			t.Fatalf("system settings must not ignore read/parse errors: %s", token)
		}
	}
	for _, token := range []string{
		`registration, err := s.GetMarketplaceRegistrationSettings(ctx)`,
		`readRuntime := func(key string) (string, error)`,
		`parseContentItems := func(key string) ([]shared.MarketplaceContentItem, error)`,
		`parseIntSetting := func(key string) (int, error)`,
		`return settings, err`,
	} {
		if !strings.Contains(fn, token) {
			t.Fatalf("system settings fail-closed contract missing %s", token)
		}
	}
}
