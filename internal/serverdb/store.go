package serverdb

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"

	"marketplace/internal/ai"
	"marketplace/internal/shared"
)

type Store struct {
	pg            *sql.DB
	chURL         string
	chDB          string
	chUser        string
	chPassword    string
	httpClient    *http.Client
	retentionDays int
}

type MarketplaceSession struct {
	TokenHash string
	UserID    string
	Username  string
	IsAdmin   bool
	ExpiresAt time.Time
	CreatedAt time.Time
}

func configurePostgresPool(pg *sql.DB, prefix string) {
	maxOpen := envIntWithPrefixes(512, prefix, "POSTGRES_MAX_OPEN_CONNS")
	maxIdle := envIntWithPrefixes(256, prefix, "POSTGRES_MAX_IDLE_CONNS")
	maxLifetimeMinutes := envIntWithPrefixes(30, prefix, "POSTGRES_CONN_MAX_LIFETIME_MINUTES")
	if maxOpen < 1 {
		maxOpen = 1
	}
	if maxIdle < 1 {
		maxIdle = 1
	}
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	if maxLifetimeMinutes < 1 {
		maxLifetimeMinutes = 30
	}
	pg.SetMaxOpenConns(maxOpen)
	pg.SetMaxIdleConns(maxIdle)
	pg.SetConnMaxLifetime(time.Duration(maxLifetimeMinutes) * time.Minute)
}

func envIntWithPrefixes(def int, prefix, name string) int {
	keys := []string{name}
	if strings.TrimSpace(prefix) != "" {
		keys = append([]string{strings.TrimSpace(prefix) + "_" + name}, keys...)
	}
	for _, key := range keys {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil {
				return v
			}
		}
	}
	return def
}

func Open(postgresDSN, clickhouseURL, clickhouseDB, clickhouseUser, clickhousePassword string, retentionDays int) (*Store, error) {
	pg, err := sql.Open("postgres", postgresDSN)
	if err != nil {
		return nil, err
	}
	configurePostgresPool(pg, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := pg.PingContext(ctx); err != nil {
		return nil, err
	}
	s := &Store{
		pg:            pg,
		chURL:         strings.TrimRight(clickhouseURL, "/"),
		chDB:          clickhouseDB,
		chUser:        clickhouseUser,
		chPassword:    clickhousePassword,
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		retentionDays: retentionDays,
	}
	if err := s.initPostgres(ctx); err != nil {
		return nil, err
	}
	if err := s.initClickHouse(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func OpenMarketplace(postgresDSN, clickhouseURL, clickhouseDB, clickHouseUser, clickHousePassword string, retentionDays int) (*Store, error) {
	pg, err := sql.Open("postgres", postgresDSN)
	if err != nil {
		return nil, err
	}
	configurePostgresPool(pg, "MARKETPLACE")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := pg.PingContext(ctx); err != nil {
		return nil, err
	}
	s := &Store{
		pg:            pg,
		chURL:         strings.TrimRight(clickhouseURL, "/"),
		chDB:          clickhouseDB,
		chUser:        clickHouseUser,
		chPassword:    clickHousePassword,
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		retentionDays: retentionDays,
	}
	if err := s.initMarketplacePostgres(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) GetRuntimeValue(ctx context.Context, key string) (string, error) {
	var v string
	err := s.pg.QueryRowContext(ctx, `SELECT value FROM server_runtime WHERE key=$1`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (s *Store) SetRuntimeValue(ctx context.Context, key, value string) error {
	_, err := s.pg.ExecContext(ctx, `INSERT INTO server_runtime (key,value,updated_at) VALUES ($1,$2,NOW()) ON CONFLICT(key) DO UPDATE SET value=$2,updated_at=NOW()`, key, value)
	return err
}

func (s *Store) Close() error {
	return s.pg.Close()
}

func (s *Store) initMarketplacePostgres(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS server_runtime (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS operation_logs (
			id BIGSERIAL PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			method TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '',
			module TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			duration_ms BIGINT NOT NULL DEFAULT 0,
			bytes_written BIGINT NOT NULL DEFAULT 0,
			source_ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_created ON operation_logs (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_user ON operation_logs (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_module ON operation_logs (module, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id BIGSERIAL PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT NOT NULL DEFAULT '',
			detail_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			source_ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_resource ON audit_events (resource_type, resource_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_user ON audit_events (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_role ON audit_events (role, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events (created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS marketplace_users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			is_admin BOOLEAN NOT NULL DEFAULT FALSE,
			disabled BOOLEAN NOT NULL DEFAULT FALSE,
			group_id TEXT NOT NULL DEFAULT '',
			rate_group_id TEXT NOT NULL DEFAULT '',
			model_group_ids_json TEXT NOT NULL DEFAULT '[]',
			balance REAL NOT NULL DEFAULT 0,
			total_recharged REAL NOT NULL DEFAULT 0,
			total_spent REAL NOT NULL DEFAULT 0,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			username TEXT NOT NULL DEFAULT '',
			is_admin BOOLEAN NOT NULL DEFAULT FALSE,
			expires_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_sessions_user ON marketplace_sessions (user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_sessions_expires ON marketplace_sessions (expires_at)`,
		`CREATE TABLE IF NOT EXISTS marketplace_providers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'custom',
			base_url TEXT NOT NULL DEFAULT '',
			api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_channels (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			provider_type TEXT NOT NULL DEFAULT 'openai',
			base_url TEXT NOT NULL DEFAULT '',
			api_key TEXT NOT NULL DEFAULT '',
			api_keys_json TEXT NOT NULL DEFAULT '[]',
			api_key_mode TEXT NOT NULL DEFAULT 'random',
			models_json TEXT NOT NULL DEFAULT '[]',
			model_options_json TEXT NOT NULL DEFAULT '{}',
			model_mapping_json TEXT NOT NULL DEFAULT '{}',
			status_code_mapping_json TEXT NOT NULL DEFAULT '{}',
			param_override_json TEXT NOT NULL DEFAULT '{}',
			header_override_json TEXT NOT NULL DEFAULT '{}',
			tags_json TEXT NOT NULL DEFAULT '[]',
			remark TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			weight INTEGER NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 0,
			health_status TEXT NOT NULL DEFAULT 'unknown',
			consecutive_failures INTEGER NOT NULL DEFAULT 0,
			circuit_open_until TIMESTAMPTZ,
			last_error TEXT NOT NULL DEFAULT '',
			last_latency_ms BIGINT NOT NULL DEFAULT 0,
			success_count BIGINT NOT NULL DEFAULT 0,
			failure_count BIGINT NOT NULL DEFAULT 0,
			last_balance REAL NOT NULL DEFAULT 0,
			last_balance_checked_at TIMESTAMPTZ,
			last_health_check TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_user_settings (
			user_id TEXT PRIMARY KEY,
			setting_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_invite_codes (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			max_uses INTEGER NOT NULL DEFAULT 1,
			used_count INTEGER NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			expires_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_user_groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			price_ratio REAL NOT NULL DEFAULT 1.0,
			model_allowlist_json TEXT NOT NULL DEFAULT '[]',
			channel_allowlist_json TEXT NOT NULL DEFAULT '[]',
			rate_limit_per_min INTEGER NOT NULL DEFAULT 0,
			tokens_per_min BIGINT NOT NULL DEFAULT 0,
			default_balance REAL NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_rate_groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			input_ratio REAL NOT NULL DEFAULT 1.0,
			output_ratio REAL NOT NULL DEFAULT 1.0,
			cache_ratio REAL NOT NULL DEFAULT 0.5,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_models (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			rate_group_id TEXT NOT NULL DEFAULT '',
			upstream_model_name TEXT NOT NULL DEFAULT '',
			aliases_json TEXT NOT NULL DEFAULT '[]',
			capability_tags_json TEXT NOT NULL DEFAULT '[]',
			input_modalities_json TEXT NOT NULL DEFAULT '[]',
			output_modalities_json TEXT NOT NULL DEFAULT '[]',
			visibility_scope TEXT NOT NULL DEFAULT 'public',
			default_params_json TEXT NOT NULL DEFAULT '{}',
			type TEXT NOT NULL DEFAULT 'LLM',
			context_length INTEGER NOT NULL DEFAULT 0,
			max_output_tokens INTEGER NOT NULL DEFAULT 0,
			supports_vision BOOLEAN NOT NULL DEFAULT FALSE,
			supports_function_call BOOLEAN NOT NULL DEFAULT FALSE,
			supports_json_mode BOOLEAN NOT NULL DEFAULT FALSE,
			supports_stream BOOLEAN NOT NULL DEFAULT TRUE,
			price_per_1k REAL NOT NULL DEFAULT 0,
			input_price_per_1k REAL NOT NULL DEFAULT 0,
			cache_write_price_per_1k REAL NOT NULL DEFAULT 0,
			cache_read_price_per_1k REAL NOT NULL DEFAULT 0,
			output_price_per_1k REAL NOT NULL DEFAULT 0,
			input_cost_per_1k REAL NOT NULL DEFAULT 0,
			cache_write_cost_per_1k REAL NOT NULL DEFAULT 0,
			cache_read_cost_per_1k REAL NOT NULL DEFAULT 0,
			output_cost_per_1k REAL NOT NULL DEFAULT 0,
			billing_unit TEXT NOT NULL DEFAULT 'token',
			unit_price REAL NOT NULL DEFAULT 0,
			unit_cost REAL NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_abilities (
			id TEXT PRIMARY KEY,
			group_id TEXT NOT NULL DEFAULT '',
			model_name TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			provider_type TEXT NOT NULL DEFAULT 'openai',
			tags_json TEXT NOT NULL DEFAULT '[]',
			priority INTEGER NOT NULL DEFAULT 0,
			weight INTEGER NOT NULL DEFAULT 1,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(group_id,model_name,channel_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_lookup ON marketplace_abilities (enabled,group_id,model_name,priority DESC,weight DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_channel ON marketplace_abilities (channel_id)`,
		`CREATE TABLE IF NOT EXISTS marketplace_keys (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			key_value TEXT NOT NULL UNIQUE,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			model_allowlist_json TEXT NOT NULL DEFAULT '[]',
			ip_allowlist_json TEXT NOT NULL DEFAULT '[]',
			token_quota BIGINT NOT NULL DEFAULT 0,
			token_used BIGINT NOT NULL DEFAULT 0,
			money_quota REAL NOT NULL DEFAULT 0,
			money_used REAL NOT NULL DEFAULT 0,
			rate_limit_per_min INTEGER NOT NULL DEFAULT 0,
			tokens_per_min BIGINT NOT NULL DEFAULT 0,
			expires_at TIMESTAMPTZ,
			last_used_at TIMESTAMPTZ,
			last_used_ip TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_rate_windows (
			scope TEXT NOT NULL,
			window_start TIMESTAMPTZ NOT NULL,
			requests INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY(scope, window_start)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_rate_windows_updated ON marketplace_rate_windows (updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS marketplace_request_logs (
			id TEXT PRIMARY KEY,
			request_id TEXT NOT NULL DEFAULT '',
			upstream_request_id TEXT NOT NULL DEFAULT '',
			user_id TEXT NOT NULL DEFAULT '',
			key_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			provider_name TEXT NOT NULL DEFAULT '',
			channel_name TEXT NOT NULL DEFAULT '',
			user_group_id TEXT NOT NULL DEFAULT '',
			user_group_name TEXT NOT NULL DEFAULT '',
			client_ip TEXT NOT NULL DEFAULT '',
			stream BOOLEAN NOT NULL DEFAULT FALSE,
			retry_count INTEGER NOT NULL DEFAULT 0,
			phase TEXT NOT NULL DEFAULT 'final',
			attempt_index INTEGER NOT NULL DEFAULT 0,
			route_reason TEXT NOT NULL DEFAULT '',
			upstream_status_code INTEGER NOT NULL DEFAULT 0,
			api_key_index INTEGER NOT NULL DEFAULT -1,
			precharge_status TEXT NOT NULL DEFAULT '',
			settlement_status TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			elapsed_ms BIGINT NOT NULL DEFAULT 0,
			first_token_ms BIGINT NOT NULL DEFAULT 0,
			request_path TEXT NOT NULL DEFAULT '',
			reasoning_effort TEXT NOT NULL DEFAULT '',
			billing_detail_json TEXT NOT NULL DEFAULT '{}',
			error_type TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_created ON marketplace_request_logs (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_request_id ON marketplace_request_logs (request_id)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_user ON marketplace_request_logs (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_key ON marketplace_request_logs (key_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_model ON marketplace_request_logs (model, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_channel ON marketplace_request_logs (channel_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS marketplace_usage (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			key_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			billing_unit TEXT NOT NULL DEFAULT 'token',
			billable_units REAL NOT NULL DEFAULT 0,
			unit_cost REAL NOT NULL DEFAULT 0,
			unit_revenue REAL NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			input_cost REAL NOT NULL DEFAULT 0,
			output_cost REAL NOT NULL DEFAULT 0,
			total_cost REAL NOT NULL DEFAULT 0,
			input_revenue REAL NOT NULL DEFAULT 0,
			output_revenue REAL NOT NULL DEFAULT 0,
			total_revenue REAL NOT NULL DEFAULT 0,
			profit REAL NOT NULL DEFAULT 0,
			is_cached BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_channel_models (
			id TEXT PRIMARY KEY,
			model_id TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			channel_model_name TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_bills (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			year INTEGER NOT NULL,
			month INTEGER NOT NULL,
			total_requests INTEGER NOT NULL DEFAULT 0,
			total_tokens BIGINT NOT NULL DEFAULT 0,
			total_cost REAL NOT NULL DEFAULT 0,
			detail_json TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(user_id, year, month)
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_quotas (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			model_id TEXT NOT NULL,
			token_limit BIGINT NOT NULL DEFAULT 0,
			token_used BIGINT NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(user_id, model_id)
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_balance_transactions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			amount REAL NOT NULL DEFAULT 0,
			balance_after REAL NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			operator_id TEXT NOT NULL DEFAULT '',
			reference_id TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_recharge_plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			amount REAL NOT NULL DEFAULT 0,
			bonus_amount REAL NOT NULL DEFAULT 0,
			credit_amount REAL NOT NULL DEFAULT 0,
			price REAL NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'CNY',
			status TEXT NOT NULL DEFAULT 'enabled',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_recharge_orders (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			plan_id TEXT NOT NULL DEFAULT '',
			plan_name TEXT NOT NULL DEFAULT '',
			amount REAL NOT NULL DEFAULT 0,
			bonus_amount REAL NOT NULL DEFAULT 0,
			credit_amount REAL NOT NULL DEFAULT 0,
			payable_amount REAL NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'CNY',
			status TEXT NOT NULL DEFAULT 'pending',
			payment_method TEXT NOT NULL DEFAULT '',
			callback_json TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			paid_at TIMESTAMPTZ
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_redeem_codes (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			credit_amount REAL NOT NULL DEFAULT 0,
			max_uses INTEGER NOT NULL DEFAULT 1,
			used_count INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'enabled',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			expires_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.pg.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if err := s.ensureMarketplacePostgresCompat(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureMarketplacePostgresCompat(ctx context.Context) error {
	stmts := []string{
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS group_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS rate_group_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS model_group_ids_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS balance REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS total_recharged REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS total_spent REAL NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS marketplace_sessions (token_hash TEXT PRIMARY KEY,user_id TEXT NOT NULL,username TEXT NOT NULL DEFAULT '',is_admin BOOLEAN NOT NULL DEFAULT FALSE,expires_at TIMESTAMPTZ NOT NULL,created_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_sessions_user ON marketplace_sessions (user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_sessions_expires ON marketplace_sessions (expires_at)`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS api_keys_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS api_key_mode TEXT NOT NULL DEFAULT 'random'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS status_code_mapping_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS param_override_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS header_override_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS tags_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS remark TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS model_mapping_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS model_options_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS consecutive_failures INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS circuit_open_until TIMESTAMPTZ`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_latency_ms BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS success_count BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS failure_count BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_balance REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_balance_checked_at TIMESTAMPTZ`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS rate_group_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS upstream_model_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS aliases_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS capability_tags_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS input_modalities_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS output_modalities_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS visibility_scope TEXT NOT NULL DEFAULT 'public'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS default_params_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS context_length INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS max_output_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_vision BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_function_call BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_json_mode BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_stream BOOLEAN NOT NULL DEFAULT TRUE`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS input_price_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_write_price_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_read_price_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS output_price_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS input_cost_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_write_cost_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_read_cost_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS output_cost_per_1k REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS billing_unit TEXT NOT NULL DEFAULT 'token'`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS unit_price REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS unit_cost REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`,
		`CREATE TABLE IF NOT EXISTS marketplace_abilities (id TEXT PRIMARY KEY,group_id TEXT NOT NULL DEFAULT '',model_name TEXT NOT NULL DEFAULT '',channel_id TEXT NOT NULL DEFAULT '',provider_type TEXT NOT NULL DEFAULT 'openai',tags_json TEXT NOT NULL DEFAULT '[]',priority INTEGER NOT NULL DEFAULT 0,weight INTEGER NOT NULL DEFAULT 1,enabled BOOLEAN NOT NULL DEFAULT TRUE,created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),UNIQUE(group_id,model_name,channel_id))`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_lookup ON marketplace_abilities (enabled,group_id,model_name,priority DESC,weight DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_channel ON marketplace_abilities (channel_id)`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS model_allowlist_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS ip_allowlist_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS token_quota BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS token_used BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS money_quota REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS money_used REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS rate_limit_per_min INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS tokens_per_min BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ`,
		`ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS last_used_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_recharge_plans ADD COLUMN IF NOT EXISTS credit_amount REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_recharge_orders ADD COLUMN IF NOT EXISTS callback_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE marketplace_recharge_orders ADD COLUMN IF NOT EXISTS paid_at TIMESTAMPTZ`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS provider_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS upstream_request_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS error_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS provider_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS channel_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS user_group_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS user_group_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS client_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS stream BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS retry_count INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT 'final'`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS attempt_index INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS route_reason TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS upstream_status_code INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS api_key_index INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS precharge_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS settlement_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS first_token_ms BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS request_path TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS billing_detail_json TEXT NOT NULL DEFAULT '{}'`,
		`CREATE TABLE IF NOT EXISTS marketplace_rate_windows (scope TEXT NOT NULL,window_start TIMESTAMPTZ NOT NULL,requests INTEGER NOT NULL DEFAULT 0,updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),PRIMARY KEY(scope, window_start))`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_rate_windows_updated ON marketplace_rate_windows (updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_created ON marketplace_request_logs (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_request_id ON marketplace_request_logs (request_id)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_user ON marketplace_request_logs (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_model ON marketplace_request_logs (model, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_channel ON marketplace_request_logs (channel_id, created_at DESC)`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS provider_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS channel_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS billing_unit TEXT NOT NULL DEFAULT 'token'`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS billable_units REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS unit_cost REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS unit_revenue REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS cached_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS cache_write_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS input_cost REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS output_cost REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS total_cost REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS input_revenue REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS output_revenue REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS total_revenue REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS profit REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS is_cached BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE marketplace_quotas ADD COLUMN IF NOT EXISTS token_used BIGINT NOT NULL DEFAULT 0`,
	}
	for _, stmt := range stmts {
		if _, err := s.pg.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) initPostgres(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS server_runtime (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS managed_pools (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			endpoint TEXT NOT NULL,
			token TEXT NOT NULL,
			controller_id TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS pool_enroll_tokens (
			token TEXT PRIMARY KEY,
			pool_id TEXT NOT NULL,
			pool_name TEXT NOT NULL,
			endpoint TEXT NOT NULL,
			controller_id TEXT NOT NULL,
			pool_token TEXT NOT NULL,
			scrape_interval_seconds INTEGER NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			used_at TIMESTAMPTZ
		)`,
		`CREATE TABLE IF NOT EXISTS pool_snapshots (
			pool_id TEXT PRIMARY KEY,
			pool_name TEXT NOT NULL,
			scraped_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL,
			error_count INTEGER NOT NULL,
			node_count INTEGER NOT NULL,
			controller TEXT NOT NULL,
			payload JSONB NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS tenants (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS projects (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS project_members (
			project_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			role TEXT NOT NULL,
			PRIMARY KEY (project_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL DEFAULT '',
			oidc_sub TEXT NOT NULL DEFAULT '',
			organization_id TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			disabled BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS organization_id TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS roles (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS user_role_bindings (
			user_id TEXT NOT NULL,
			role_id TEXT NOT NULL,
			scope_type TEXT NOT NULL DEFAULT '',
			scope_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (user_id, role_id, scope_type, scope_id)
		)`,
		`CREATE TABLE IF NOT EXISTS api_keys (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			key_hash TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			expires_at TIMESTAMPTZ,
			last_used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id BIGSERIAL PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT NOT NULL DEFAULT '',
			detail_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			source_ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_resource ON audit_events (resource_type, resource_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_user ON audit_events (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events (created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS operation_logs (
			id BIGSERIAL PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			method TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '',
			module TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			duration_ms BIGINT NOT NULL DEFAULT 0,
			bytes_written BIGINT NOT NULL DEFAULT 0,
			source_ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_created ON operation_logs (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_user ON operation_logs (user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_operation_logs_module ON operation_logs (module, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS tenant_quotas (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL UNIQUE,
			max_gpu INTEGER NOT NULL DEFAULT 0,
			max_cpu INTEGER NOT NULL DEFAULT 0,
			max_memory_gib INTEGER NOT NULL DEFAULT 0,
			sync_status TEXT NOT NULL DEFAULT 'pending',
			sync_message TEXT NOT NULL DEFAULT '',
			synced_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS workloads (
			id TEXT PRIMARY KEY,
			k8s_uid TEXT NOT NULL DEFAULT '' UNIQUE,
			project_id TEXT NOT NULL DEFAULT '',
			pool_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			namespace TEXT NOT NULL DEFAULT '',
			workload_type TEXT NOT NULL DEFAULT 'pod',
			node_id TEXT NOT NULL DEFAULT '',
			gpu_count INTEGER NOT NULL DEFAULT 0,
			cpu_request_milli INTEGER NOT NULL DEFAULT 0,
			memory_request_mib INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'unknown',
			source TEXT NOT NULL DEFAULT 'k3s',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE workloads ADD COLUMN IF NOT EXISTS pool_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_workloads_project ON workloads (project_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_workloads_pool ON workloads (pool_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_workloads_namespace ON workloads (namespace, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS control_tasks (
			id TEXT PRIMARY KEY,
			pool_id TEXT NOT NULL,
			task_type TEXT NOT NULL,
			resource_type TEXT NOT NULL DEFAULT '',
			resource_id TEXT NOT NULL DEFAULT '',
			payload_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			status TEXT NOT NULL DEFAULT 'pending',
			dispatch_count INTEGER NOT NULL DEFAULT 0,
			last_dispatch_at TIMESTAMPTZ,
			accepted_at TIMESTAMPTZ,
			started_at TIMESTAMPTZ,
			finished_at TIMESTAMPTZ,
			result_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			error_message TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			operator_user_id TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS organizations (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			kind TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS pool_grants (
			id TEXT PRIMARY KEY,
			organization_id TEXT NOT NULL,
			pool_id TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE (organization_id, pool_id)
		)`,
		`CREATE TABLE IF NOT EXISTS compute_classes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			pool_id TEXT NOT NULL,
			gpu_vendor TEXT NOT NULL DEFAULT '',
			gpu_model TEXT NOT NULL DEFAULT '',
			labels_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_compute_classes_pool ON compute_classes (pool_id, enabled, name)`,
		`CREATE TABLE IF NOT EXISTS ai_model_releases (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			version TEXT NOT NULL DEFAULT '',
			source_uri TEXT NOT NULL,
			download_mode TEXT NOT NULL DEFAULT 'pool_cache',
			transport_type TEXT NOT NULL DEFAULT 'http',
			pool_id TEXT NOT NULL DEFAULT '',
			project_space_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'registered',
			last_error TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS pool_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS project_space_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'registered'`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS download_progress TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS download_message TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS download_size_bytes BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS download_total_bytes BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE ai_model_releases ADD COLUMN IF NOT EXISTS download_speed_bytes BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS pull_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS image_release_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS image_digest TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS ai_service_templates (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			service_type TEXT NOT NULL,
			image TEXT NOT NULL,
			image_release_id TEXT NOT NULL DEFAULT '',
			image_digest TEXT NOT NULL DEFAULT '',
			pool_id TEXT NOT NULL DEFAULT '',
			project_space_id TEXT NOT NULL DEFAULT '',
			command_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			args_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			env_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			default_port INTEGER NOT NULL DEFAULT 8000,
			health_path TEXT NOT NULL DEFAULT '/health',
			metering_mode TEXT NOT NULL DEFAULT 'backend_usage',
			model_source_env TEXT NOT NULL DEFAULT '',
			model_alias_env TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS pool_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS project_space_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS image_release_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_service_templates ADD COLUMN IF NOT EXISTS image_digest TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_ai_service_templates_scope ON ai_service_templates (project_space_id, pool_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS workspace_startup_scripts (
			id TEXT PRIMARY KEY,
			project_space_id TEXT NOT NULL,
			pool_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT 'command',
			command_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			args_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			startup_script TEXT NOT NULL DEFAULT '',
			startup_script_path TEXT NOT NULL DEFAULT '',
			env_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			working_dir TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_workspace_startup_scripts_scope ON workspace_startup_scripts (project_space_id, pool_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS workspace_model_square_items (
			id TEXT PRIMARY KEY,
			pool_id TEXT NOT NULL,
			project_space_id TEXT NOT NULL,
			source_service_instance_id TEXT NOT NULL,
			source_revision_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			model_alias TEXT NOT NULL DEFAULT '',
			model_release_id TEXT NOT NULL DEFAULT '',
			model_name TEXT NOT NULL DEFAULT '',
			model_version TEXT NOT NULL DEFAULT '',
			template_id TEXT NOT NULL DEFAULT '',
			image_name TEXT NOT NULL DEFAULT '',
			image TEXT NOT NULL DEFAULT '',
			image_release_id TEXT NOT NULL DEFAULT '',
			compile_request_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			deploy_spec_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_workspace_model_square_pool ON workspace_model_square_items (pool_id, enabled, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_workspace_model_square_source ON workspace_model_square_items (source_service_instance_id, source_revision_id)`,
		`WITH ranked AS (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY project_space_id, source_service_instance_id, source_revision_id ORDER BY updated_at DESC, created_at DESC, id DESC) AS rn
			FROM workspace_model_square_items
			WHERE enabled = TRUE
		)
		UPDATE workspace_model_square_items w
		SET enabled = FALSE, updated_at = NOW()
		FROM ranked r
		WHERE w.id = r.id AND r.rn > 1`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_workspace_model_square_active_source ON workspace_model_square_items (project_space_id, source_service_instance_id, source_revision_id) WHERE enabled = TRUE`,
		`CREATE TABLE IF NOT EXISTS ai_service_instances (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			organization_id TEXT NOT NULL,
			pool_id TEXT NOT NULL,
			compute_class_id TEXT NOT NULL DEFAULT '',
			model_alias TEXT NOT NULL,
			current_revision_id TEXT NOT NULL DEFAULT '',
			desired_state TEXT NOT NULL DEFAULT 'running',
			replicas INTEGER NOT NULL DEFAULT 1,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_service_instances_org ON ai_service_instances (organization_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_service_instances_pool ON ai_service_instances (pool_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS ai_service_revisions (
			id TEXT PRIMARY KEY,
			service_instance_id TEXT NOT NULL,
			template_id TEXT NOT NULL,
			model_release_id TEXT NOT NULL,
			revision_number INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'accepted',
			compile_request_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			deploy_spec_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_service_revision_number ON ai_service_revisions (service_instance_id, revision_number)`,
		`CREATE TABLE IF NOT EXISTS ai_service_keys (
			id TEXT PRIMARY KEY,
			service_instance_id TEXT NOT NULL,
			name TEXT NOT NULL,
			key_value TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			last_used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_service_keys_service ON ai_service_keys (service_instance_id, updated_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_service_keys_value ON ai_service_keys (key_value)`,
		`CREATE TABLE IF NOT EXISTS gateway_tokens (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			organization_id TEXT NOT NULL,
			name TEXT NOT NULL,
			key_value TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			monthly_token_quota BIGINT NOT NULL DEFAULT 0,
			last_used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_gateway_tokens_value ON gateway_tokens (key_value)`,
		`CREATE INDEX IF NOT EXISTS idx_gateway_tokens_org ON gateway_tokens (organization_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS gateway_upstreams (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			provider_type TEXT NOT NULL DEFAULT 'openai_compatible',
			base_url TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '',
			models_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			priority INTEGER NOT NULL DEFAULT 100,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_gateway_upstreams_enabled ON gateway_upstreams (enabled, priority)`,
		`CREATE TABLE IF NOT EXISTS gateway_model_routes (
			id TEXT PRIMARY KEY,
			model_pattern TEXT NOT NULL,
			target_type TEXT NOT NULL,
			target_id TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			priority INTEGER NOT NULL DEFAULT 100,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_gateway_model_routes_enabled ON gateway_model_routes (enabled, priority)`,
		`CREATE TABLE IF NOT EXISTS ai_usage_ledger (
			id BIGSERIAL PRIMARY KEY,
			organization_id TEXT NOT NULL,
			service_instance_id TEXT NOT NULL,
			service_key_id TEXT NOT NULL DEFAULT '',
			model_alias TEXT NOT NULL DEFAULT '',
			prompt_tokens BIGINT NOT NULL DEFAULT 0,
			completion_tokens BIGINT NOT NULL DEFAULT 0,
			total_tokens BIGINT NOT NULL DEFAULT 0,
			source TEXT NOT NULL DEFAULT '',
			metering_status TEXT NOT NULL DEFAULT '',
			requested_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE ai_usage_ledger ADD COLUMN IF NOT EXISTS user_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_usage_ledger ADD COLUMN IF NOT EXISTS gateway_token_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_usage_ledger ADD COLUMN IF NOT EXISTS target_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE ai_usage_ledger ADD COLUMN IF NOT EXISTS upstream_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_ai_usage_ledger_gateway_token_time ON ai_usage_ledger (gateway_token_id, requested_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_usage_ledger_org_time ON ai_usage_ledger (organization_id, requested_at DESC)`,
		`CREATE TABLE IF NOT EXISTS project_spaces (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			organization_id TEXT NOT NULL,
			pool_id TEXT NOT NULL,
			owner_user_id TEXT NOT NULL,
			storage_quota_bytes BIGINT NOT NULL DEFAULT 0,
			registry_namespace TEXT NOT NULL DEFAULT '',
			resource_password_hash TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE project_spaces ADD COLUMN IF NOT EXISTS storage_quota_bytes BIGINT NOT NULL DEFAULT 0`,
		`ALTER TABLE project_spaces ADD COLUMN IF NOT EXISTS registry_namespace TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE project_spaces ADD COLUMN IF NOT EXISTS resource_password_hash TEXT NOT NULL DEFAULT ''`,
		`UPDATE project_spaces SET registry_namespace = id WHERE registry_namespace = ''`,
		`CREATE TABLE IF NOT EXISTS ai_organization_quotas (
			id TEXT PRIMARY KEY,
			organization_id TEXT NOT NULL UNIQUE,
			monthly_token_quota BIGINT NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='fk_project_members_project') THEN ALTER TABLE project_members ADD CONSTRAINT fk_project_members_project FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE; END IF; END $$`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='fk_project_members_user') THEN ALTER TABLE project_members ADD CONSTRAINT fk_project_members_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE; END IF; END $$`,
		// Marketplace tables
		`CREATE TABLE IF NOT EXISTS marketplace_users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			is_admin BOOLEAN NOT NULL DEFAULT FALSE,
			disabled BOOLEAN NOT NULL DEFAULT FALSE,
			group_id TEXT NOT NULL DEFAULT '',
			rate_group_id TEXT NOT NULL DEFAULT '',
			model_group_ids_json TEXT NOT NULL DEFAULT '[]',
			balance REAL NOT NULL DEFAULT 0,
			total_recharged REAL NOT NULL DEFAULT 0,
			total_spent REAL NOT NULL DEFAULT 0,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_user_settings (
			user_id TEXT PRIMARY KEY,
			setting_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_providers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'custom',
			base_url TEXT NOT NULL DEFAULT '',
			api_key TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_channels (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			provider_type TEXT NOT NULL DEFAULT 'openai',
			base_url TEXT NOT NULL DEFAULT '',
			api_key TEXT NOT NULL DEFAULT '',
			models_json TEXT NOT NULL DEFAULT '[]',
			model_options_json TEXT NOT NULL DEFAULT '{}',
			model_mapping_json TEXT NOT NULL DEFAULT '{}',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			weight INTEGER NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 0,
			health_status TEXT NOT NULL DEFAULT 'unknown',
			last_health_check TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_invite_codes (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			max_uses INTEGER NOT NULL DEFAULT 1,
			used_count INTEGER NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			expires_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_user_groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			price_ratio REAL NOT NULL DEFAULT 1.0,
			model_allowlist_json TEXT NOT NULL DEFAULT '[]',
			channel_allowlist_json TEXT NOT NULL DEFAULT '[]',
			rate_limit_per_min INTEGER NOT NULL DEFAULT 0,
			tokens_per_min BIGINT NOT NULL DEFAULT 0,
			default_balance REAL NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_rate_groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			input_ratio REAL NOT NULL DEFAULT 1.0,
			output_ratio REAL NOT NULL DEFAULT 1.0,
			cache_ratio REAL NOT NULL DEFAULT 0.5,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_models (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			rate_group_id TEXT NOT NULL DEFAULT '',
			upstream_model_name TEXT NOT NULL DEFAULT '',
			aliases_json TEXT NOT NULL DEFAULT '[]',
			type TEXT NOT NULL DEFAULT 'LLM',
			context_length INTEGER NOT NULL DEFAULT 0,
			max_output_tokens INTEGER NOT NULL DEFAULT 0,
			supports_vision BOOLEAN NOT NULL DEFAULT FALSE,
			supports_function_call BOOLEAN NOT NULL DEFAULT FALSE,
			supports_json_mode BOOLEAN NOT NULL DEFAULT FALSE,
			supports_stream BOOLEAN NOT NULL DEFAULT TRUE,
			price_per_1k REAL NOT NULL DEFAULT 0,
			input_price_per_1k REAL NOT NULL DEFAULT 0,
			cache_write_price_per_1k REAL NOT NULL DEFAULT 0,
			cache_read_price_per_1k REAL NOT NULL DEFAULT 0,
			output_price_per_1k REAL NOT NULL DEFAULT 0,
			input_cost_per_1k REAL NOT NULL DEFAULT 0,
			cache_write_cost_per_1k REAL NOT NULL DEFAULT 0,
			cache_read_cost_per_1k REAL NOT NULL DEFAULT 0,
			output_cost_per_1k REAL NOT NULL DEFAULT 0,
			billing_unit TEXT NOT NULL DEFAULT 'token',
			unit_price REAL NOT NULL DEFAULT 0,
			unit_cost REAL NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_abilities (
			id TEXT PRIMARY KEY,
			group_id TEXT NOT NULL DEFAULT '',
			model_name TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			provider_type TEXT NOT NULL DEFAULT 'openai',
			tags_json TEXT NOT NULL DEFAULT '[]',
			priority INTEGER NOT NULL DEFAULT 0,
			weight INTEGER NOT NULL DEFAULT 1,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(group_id,model_name,channel_id)
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_keys (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			key_value TEXT NOT NULL UNIQUE,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			model_allowlist_json TEXT NOT NULL DEFAULT '[]',
			ip_allowlist_json TEXT NOT NULL DEFAULT '[]',
			token_quota BIGINT NOT NULL DEFAULT 0,
			token_used BIGINT NOT NULL DEFAULT 0,
			money_quota REAL NOT NULL DEFAULT 0,
			money_used REAL NOT NULL DEFAULT 0,
			rate_limit_per_min INTEGER NOT NULL DEFAULT 0,
			tokens_per_min BIGINT NOT NULL DEFAULT 0,
			expires_at TIMESTAMPTZ,
			last_used_at TIMESTAMPTZ,
			last_used_ip TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_request_logs (
			id TEXT PRIMARY KEY,
			request_id TEXT NOT NULL DEFAULT '',
			upstream_request_id TEXT NOT NULL DEFAULT '',
			user_id TEXT NOT NULL DEFAULT '',
			key_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			provider_name TEXT NOT NULL DEFAULT '',
			channel_name TEXT NOT NULL DEFAULT '',
			user_group_id TEXT NOT NULL DEFAULT '',
			user_group_name TEXT NOT NULL DEFAULT '',
			client_ip TEXT NOT NULL DEFAULT '',
			stream BOOLEAN NOT NULL DEFAULT FALSE,
			retry_count INTEGER NOT NULL DEFAULT 0,
			phase TEXT NOT NULL DEFAULT 'final',
			attempt_index INTEGER NOT NULL DEFAULT 0,
			route_reason TEXT NOT NULL DEFAULT '',
			upstream_status_code INTEGER NOT NULL DEFAULT 0,
			api_key_index INTEGER NOT NULL DEFAULT -1,
			precharge_status TEXT NOT NULL DEFAULT '',
			settlement_status TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			elapsed_ms BIGINT NOT NULL DEFAULT 0,
			first_token_ms BIGINT NOT NULL DEFAULT 0,
			request_path TEXT NOT NULL DEFAULT '',
			reasoning_effort TEXT NOT NULL DEFAULT '',
			billing_detail_json TEXT NOT NULL DEFAULT '{}',
			error_type TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_usage (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			key_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			channel_id TEXT NOT NULL DEFAULT '',
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			billing_unit TEXT NOT NULL DEFAULT 'token',
			billable_units REAL NOT NULL DEFAULT 0,
			unit_cost REAL NOT NULL DEFAULT 0,
			unit_revenue REAL NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			input_cost REAL NOT NULL DEFAULT 0,
			output_cost REAL NOT NULL DEFAULT 0,
			total_cost REAL NOT NULL DEFAULT 0,
			input_revenue REAL NOT NULL DEFAULT 0,
			output_revenue REAL NOT NULL DEFAULT 0,
			total_revenue REAL NOT NULL DEFAULT 0,
			profit REAL NOT NULL DEFAULT 0,
			is_cached BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_channel_models (
			id TEXT PRIMARY KEY,
			model_id TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			channel_model_name TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_bills (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			year INTEGER NOT NULL,
			month INTEGER NOT NULL,
			total_requests INTEGER NOT NULL DEFAULT 0,
			total_tokens BIGINT NOT NULL DEFAULT 0,
			total_cost REAL NOT NULL DEFAULT 0,
			detail_json TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(user_id, year, month)
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_quotas (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			model_id TEXT NOT NULL,
			token_limit BIGINT NOT NULL DEFAULT 0,
			token_used BIGINT NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE(user_id, model_id)
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_balance_transactions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			amount REAL NOT NULL DEFAULT 0,
			balance_after REAL NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			operator_id TEXT NOT NULL DEFAULT '',
			reference_id TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_recharge_plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			amount REAL NOT NULL DEFAULT 0,
			bonus_amount REAL NOT NULL DEFAULT 0,
			credit_amount REAL NOT NULL DEFAULT 0,
			price REAL NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'CNY',
			status TEXT NOT NULL DEFAULT 'enabled',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_recharge_orders (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			plan_id TEXT NOT NULL DEFAULT '',
			plan_name TEXT NOT NULL DEFAULT '',
			amount REAL NOT NULL DEFAULT 0,
			bonus_amount REAL NOT NULL DEFAULT 0,
			credit_amount REAL NOT NULL DEFAULT 0,
			payable_amount REAL NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'CNY',
			status TEXT NOT NULL DEFAULT 'pending',
			payment_method TEXT NOT NULL DEFAULT '',
			callback_json TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			paid_at TIMESTAMPTZ
		)`,
		`CREATE TABLE IF NOT EXISTS marketplace_redeem_codes (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			credit_amount REAL NOT NULL DEFAULT 0,
			max_uses INTEGER NOT NULL DEFAULT 1,
			used_count INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'enabled',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			expires_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.pg.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	// Ensure new columns on existing tables (safe idempotent additions)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS group_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS rate_group_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS model_group_ids_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS balance REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS total_recharged REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_users ADD COLUMN IF NOT EXISTS total_spent REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS api_keys_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS api_key_mode TEXT NOT NULL DEFAULT 'random'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS status_code_mapping_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS param_override_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS header_override_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS tags_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS remark TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS model_mapping_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS model_options_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS consecutive_failures INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS circuit_open_until TIMESTAMPTZ`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_latency_ms BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS success_count BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS failure_count BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_balance REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_channels ADD COLUMN IF NOT EXISTS last_balance_checked_at TIMESTAMPTZ`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS rate_group_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS upstream_model_name TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS aliases_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS capability_tags_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS visibility_scope TEXT NOT NULL DEFAULT 'public'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS default_params_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS context_length INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS max_output_tokens INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_vision BOOLEAN NOT NULL DEFAULT FALSE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_function_call BOOLEAN NOT NULL DEFAULT FALSE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_json_mode BOOLEAN NOT NULL DEFAULT FALSE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS supports_stream BOOLEAN NOT NULL DEFAULT TRUE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS input_price_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_write_price_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_read_price_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS output_price_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS input_cost_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_write_cost_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS cache_read_cost_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS output_cost_per_1k REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS billing_unit TEXT NOT NULL DEFAULT 'token'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS unit_price REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS unit_cost REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_models ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`)
	s.pg.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS marketplace_abilities (id TEXT PRIMARY KEY,group_id TEXT NOT NULL DEFAULT '',model_name TEXT NOT NULL DEFAULT '',channel_id TEXT NOT NULL DEFAULT '',provider_type TEXT NOT NULL DEFAULT 'openai',tags_json TEXT NOT NULL DEFAULT '[]',priority INTEGER NOT NULL DEFAULT 0,weight INTEGER NOT NULL DEFAULT 1,enabled BOOLEAN NOT NULL DEFAULT TRUE,created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),UNIQUE(group_id,model_name,channel_id))`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_lookup ON marketplace_abilities (enabled,group_id,model_name,priority DESC,weight DESC)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_abilities_channel ON marketplace_abilities (channel_id)`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS model_allowlist_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS ip_allowlist_json TEXT NOT NULL DEFAULT '[]'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS token_quota BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS token_used BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS money_quota REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS money_used REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS rate_limit_per_min INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS tokens_per_min BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_keys ADD COLUMN IF NOT EXISTS last_used_ip TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_recharge_plans ADD COLUMN IF NOT EXISTS credit_amount REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_recharge_orders ADD COLUMN IF NOT EXISTS callback_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_recharge_orders ADD COLUMN IF NOT EXISTS paid_at TIMESTAMPTZ`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS provider_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS upstream_request_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS error_type TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS provider_name TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS channel_name TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS user_group_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS user_group_name TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS client_ip TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS stream BOOLEAN NOT NULL DEFAULT FALSE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS retry_count INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT 'final'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS attempt_index INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS route_reason TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS upstream_status_code INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS api_key_index INTEGER NOT NULL DEFAULT -1`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS precharge_status TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS settlement_status TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS first_token_ms BIGINT NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS request_path TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_request_logs ADD COLUMN IF NOT EXISTS billing_detail_json TEXT NOT NULL DEFAULT '{}'`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_created ON marketplace_request_logs (created_at DESC)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_request_id ON marketplace_request_logs (request_id)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_user ON marketplace_request_logs (user_id, created_at DESC)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_key ON marketplace_request_logs (key_id, created_at DESC)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_model ON marketplace_request_logs (model, created_at DESC)`)
	s.pg.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_marketplace_request_logs_channel ON marketplace_request_logs (channel_id, created_at DESC)`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS provider_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS channel_id TEXT NOT NULL DEFAULT ''`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS billing_unit TEXT NOT NULL DEFAULT 'token'`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS billable_units REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS unit_cost REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS unit_revenue REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS cached_tokens INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS cache_write_tokens INTEGER NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS input_cost REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS output_cost REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS total_cost REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS input_revenue REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS output_revenue REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS total_revenue REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS profit REAL NOT NULL DEFAULT 0`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_usage ADD COLUMN IF NOT EXISTS is_cached BOOLEAN NOT NULL DEFAULT FALSE`)
	s.pg.ExecContext(ctx, `ALTER TABLE marketplace_quotas ADD COLUMN IF NOT EXISTS token_used BIGINT NOT NULL DEFAULT 0`)
	if err := s.ensureRootOrganization(ctx); err != nil {
		return err
	}
	if err := s.backfillUserOrganizations(ctx); err != nil {
		return err
	}
	if err := s.backfillRootUserOrganization(ctx); err != nil {
		return err
	}
	if err := s.backfillProjectSpaceOrganizations(ctx); err != nil {
		return err
	}
	if err := s.cleanupOrphanedOrganizationUsers(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureRootOrganization(ctx context.Context) error {
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO organizations (id,name,kind,description,enabled,created_at,updated_at)
		VALUES ('org-root','根组织','root','根账号默认组织',TRUE,NOW(),NOW())
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			kind = EXCLUDED.kind,
			description = EXCLUDED.description,
			enabled = TRUE,
			updated_at = NOW()`)
	return err
}

func (s *Store) backfillRootUserOrganization(ctx context.Context) error {
	return s.EnsureRootUser(ctx, "admin")
}

func (s *Store) EnsureRootUser(ctx context.Context, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		username = "admin"
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, organization_id, display_name, disabled, created_at)
		VALUES ($1, $2, '', 'org-root', $2, FALSE, NOW())
		ON CONFLICT (username) DO UPDATE SET
			organization_id = CASE WHEN users.organization_id = '' OR users.username = $2 THEN 'org-root' ELSE users.organization_id END,
			display_name = CASE WHEN users.display_name = '' THEN $2 ELSE users.display_name END`,
		"user-"+randomToken()[:12], username)
	return err
}

func (s *Store) backfillUserOrganizations(ctx context.Context) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE users u
		SET organization_id = o.id
		FROM organizations o
		WHERE u.organization_id = ''
		  AND u.display_name = o.name
		  AND o.kind = 'level1'`)
	return err
}

func (s *Store) backfillProjectSpaceOrganizations(ctx context.Context) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE project_spaces ps
		SET organization_id = CASE WHEN ps.owner_user_id = 'admin' THEN 'org-root' ELSE u.organization_id END
		FROM users u
		WHERE ps.organization_id = ''
		  AND ps.owner_user_id = u.username
		  AND (u.organization_id <> '' OR ps.owner_user_id = 'admin')`)
	return err
}

func (s *Store) cleanupOrphanedOrganizationUsers(ctx context.Context) error {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM user_role_bindings
		WHERE user_id IN (
			SELECT username FROM users u LEFT JOIN organizations o ON o.id = u.organization_id
			WHERE u.username <> 'admin' AND u.organization_id <> '' AND o.id IS NULL
			UNION
			SELECT u.id FROM users u LEFT JOIN organizations o ON o.id = u.organization_id
			WHERE u.username <> 'admin' AND u.organization_id <> '' AND o.id IS NULL
		)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM api_keys
		WHERE user_id IN (
			SELECT username FROM users u LEFT JOIN organizations o ON o.id = u.organization_id
			WHERE u.username <> 'admin' AND u.organization_id <> '' AND o.id IS NULL
			UNION
			SELECT u.id FROM users u LEFT JOIN organizations o ON o.id = u.organization_id
			WHERE u.username <> 'admin' AND u.organization_id <> '' AND o.id IS NULL
		)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM users
		WHERE username <> 'admin'
		  AND organization_id <> ''
		  AND NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = users.organization_id)`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) EnsureRuntimeSettings(ctx context.Context, defaults shared.ServerRuntimeSettings) (shared.ServerRuntimeSettings, error) {
	current, err := s.GetRuntimeSettings(ctx)
	if err != nil {
		return shared.ServerRuntimeSettings{}, err
	}
	if current.RetentionDays <= 0 {
		current.RetentionDays = maxInt(defaults.RetentionDays, 7)
		_ = s.setRuntimeValue(ctx, "retention_days", strconv.Itoa(current.RetentionDays))
	}
	if current.ScrapeIntervalSecs <= 0 {
		current.ScrapeIntervalSecs = maxInt(defaults.ScrapeIntervalSecs, 20)
		_ = s.setRuntimeValue(ctx, "scrape_interval_seconds", strconv.Itoa(current.ScrapeIntervalSecs))
	}
	if current.PoolScrapeIntervalSecs <= 0 {
		current.PoolScrapeIntervalSecs = maxInt(defaults.PoolScrapeIntervalSecs, 15)
		_ = s.setRuntimeValue(ctx, "pool_scrape_interval_seconds", strconv.Itoa(current.PoolScrapeIntervalSecs))
	}
	if strings.TrimSpace(current.MarketplaceEndpoint) == "" && strings.TrimSpace(defaults.MarketplaceEndpoint) != "" {
		current.MarketplaceEndpoint = strings.TrimRight(strings.TrimSpace(defaults.MarketplaceEndpoint), "/")
		_ = s.setRuntimeValue(ctx, "marketplace_endpoint", current.MarketplaceEndpoint)
	}
	if strings.TrimSpace(current.MarketplaceIntegrationToken) == "" && strings.TrimSpace(defaults.MarketplaceIntegrationToken) != "" {
		current.MarketplaceIntegrationToken = strings.TrimSpace(defaults.MarketplaceIntegrationToken)
		_ = s.setRuntimeValue(ctx, "marketplace_integration_token", current.MarketplaceIntegrationToken)
	}
	if strings.TrimSpace(current.CQYDGatewayEndpoint) == "" && strings.TrimSpace(defaults.CQYDGatewayEndpoint) != "" {
		current.CQYDGatewayEndpoint = strings.TrimRight(strings.TrimSpace(defaults.CQYDGatewayEndpoint), "/")
		_ = s.setRuntimeValue(ctx, "cqyd_gateway_endpoint", current.CQYDGatewayEndpoint)
	}
	if current.Profile.ID == "" {
		current.Profile = defaults.Profile
		raw, _ := json.Marshal(current.Profile)
		_ = s.setRuntimeValue(ctx, "collector_profile_json", string(raw))
	}
	return current, nil
}

func (s *Store) GetRuntimeSettings(ctx context.Context) (shared.ServerRuntimeSettings, error) {
	settings := shared.ServerRuntimeSettings{}
	rows, err := s.pg.QueryContext(ctx, `SELECT key, value FROM server_runtime`)
	if err != nil {
		return settings, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var value string
		if err := rows.Scan(&key, &value); err != nil {
			return settings, err
		}
		switch key {
		case "retention_days":
			settings.RetentionDays = atoiDefault(value, settings.RetentionDays)
		case "scrape_interval_seconds":
			settings.ScrapeIntervalSecs = atoiDefault(value, settings.ScrapeIntervalSecs)
		case "pool_scrape_interval_seconds":
			settings.PoolScrapeIntervalSecs = atoiDefault(value, settings.PoolScrapeIntervalSecs)
		case "control_callback_endpoint":
			settings.ControlCallbackEndpoint = strings.TrimRight(strings.TrimSpace(value), "/")
		case "marketplace_endpoint":
			settings.MarketplaceEndpoint = strings.TrimRight(strings.TrimSpace(value), "/")
		case "marketplace_integration_token":
			settings.MarketplaceIntegrationToken = strings.TrimSpace(value)
		case "cqyd_gateway_endpoint":
			settings.CQYDGatewayEndpoint = strings.TrimRight(strings.TrimSpace(value), "/")
		case "collector_profile_json":
			_ = json.Unmarshal([]byte(value), &settings.Profile)
		}
	}
	return settings, rows.Err()
}

func (s *Store) PutRuntimeSettings(ctx context.Context, settings shared.ServerRuntimeSettings) (shared.ServerRuntimeSettings, error) {
	settings.RetentionDays = maxInt(settings.RetentionDays, 1)
	settings.ScrapeIntervalSecs = maxInt(settings.ScrapeIntervalSecs, 5)
	settings.PoolScrapeIntervalSecs = maxInt(settings.PoolScrapeIntervalSecs, 5)
	settings.Profile = normalizeProfile(settings.Profile)
	raw, err := json.Marshal(settings.Profile)
	if err != nil {
		return shared.ServerRuntimeSettings{}, err
	}
	for key, value := range map[string]string{
		"retention_days":                strconv.Itoa(settings.RetentionDays),
		"scrape_interval_seconds":       strconv.Itoa(settings.ScrapeIntervalSecs),
		"pool_scrape_interval_seconds":  strconv.Itoa(settings.PoolScrapeIntervalSecs),
		"control_callback_endpoint":     strings.TrimRight(strings.TrimSpace(settings.ControlCallbackEndpoint), "/"),
		"marketplace_endpoint":          strings.TrimRight(strings.TrimSpace(settings.MarketplaceEndpoint), "/"),
		"marketplace_integration_token": strings.TrimSpace(settings.MarketplaceIntegrationToken),
		"cqyd_gateway_endpoint":         strings.TrimRight(strings.TrimSpace(settings.CQYDGatewayEndpoint), "/"),
		"collector_profile_json":        string(raw),
	} {
		if err := s.setRuntimeValue(ctx, key, value); err != nil {
			return shared.ServerRuntimeSettings{}, err
		}
	}
	return settings, nil
}

func (s *Store) EnsureManagedPools(ctx context.Context, pools []shared.ManagedPool) error {
	for _, pool := range pools {
		if err := s.UpsertManagedPool(ctx, pool); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertManagedPool(ctx context.Context, pool shared.ManagedPool) error {
	if pool.ID == "" {
		return nil
	}
	if pool.CreatedAt.IsZero() {
		pool.CreatedAt = time.Now().UTC()
	}
	pool.UpdatedAt = time.Now().UTC()
	if pool.Token == "" {
		existing, err := s.lookupPoolToken(ctx, pool.ID)
		if err != nil {
			return err
		}
		if existing != "" {
			pool.Token = existing
		} else {
			pool.Token = pool.ID + "-secret"
		}
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO managed_pools (id, name, endpoint, token, controller_id, enabled, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			endpoint = EXCLUDED.endpoint,
			token = EXCLUDED.token,
			controller_id = EXCLUDED.controller_id,
			enabled = EXCLUDED.enabled,
			updated_at = EXCLUDED.updated_at`,
		pool.ID, pool.Name, pool.Endpoint, pool.Token, pool.ControllerID, pool.Enabled, pool.CreatedAt, pool.UpdatedAt,
	)
	return err
}

func (s *Store) DeleteManagedPool(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, err := s.pg.ExecContext(ctx, `DELETE FROM managed_pools WHERE id = $1`, id)
	return err
}

func (s *Store) ListManagedPools(ctx context.Context) ([]shared.ManagedPool, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id, name, endpoint, token, controller_id, enabled, created_at, updated_at
		FROM managed_pools
		WHERE enabled = TRUE
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ManagedPool
	for rows.Next() {
		var pool shared.ManagedPool
		if err := rows.Scan(&pool.ID, &pool.Name, &pool.Endpoint, &pool.Token, &pool.ControllerID, &pool.Enabled, &pool.CreatedAt, &pool.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, pool)
	}
	return out, rows.Err()
}

func (s *Store) CreatePoolEnrollToken(ctx context.Context, req shared.PoolEnrollRequest) (shared.PoolEnrollResponse, error) {
	req.PoolName = strings.TrimSpace(req.PoolName)
	if req.PoolName == "" {
		return shared.PoolEnrollResponse{}, fmt.Errorf("pool_name is required")
	}
	if strings.TrimSpace(req.PoolID) == "" {
		req.PoolID = normalizeEnrollName(req.PoolName, "pool")
	}
	if strings.TrimSpace(req.ControllerID) == "" {
		req.ControllerID = req.PoolID
	}
	token := req.Token
	if token == "" {
		token = randomToken()
	}
	expiresAt := time.Now().UTC().Add(time.Duration(maxInt(req.ExpiresHours, 24)) * time.Hour)
	poolToken := req.PoolID + "-" + randomToken()
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO pool_enroll_tokens (token, pool_id, pool_name, endpoint, controller_id, pool_token, scrape_interval_seconds, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		token, req.PoolID, req.PoolName, req.Endpoint, req.ControllerID, poolToken, req.ScrapeIntervalSecs, expiresAt,
	)
	if err != nil {
		return shared.PoolEnrollResponse{}, err
	}
	return shared.PoolEnrollResponse{
		EnrollToken: token,
		EnrollURL:   "/api/enroll/pool?token=" + token,
		PoolID:      req.PoolID,
		PoolName:    req.PoolName,
	}, nil
}

func (s *Store) ConsumePoolEnrollToken(ctx context.Context, token string, boundEndpoint string, template configTemplateFunc) ([]byte, error) {
	var req shared.PoolEnrollRequest
	var poolToken string
	var expiresAt time.Time
	var usedAt sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT pool_id, pool_name, endpoint, controller_id, pool_token, scrape_interval_seconds, expires_at, used_at
		FROM pool_enroll_tokens
		WHERE token = $1`, token).
		Scan(&req.PoolID, &req.PoolName, &req.Endpoint, &req.ControllerID, &poolToken, &req.ScrapeIntervalSecs, &expiresAt, &usedAt)
	if err != nil {
		return nil, err
	}
	if usedAt.Valid || expiresAt.Before(time.Now().UTC()) {
		return nil, fmt.Errorf("enroll token expired or already used")
	}
	if strings.TrimSpace(boundEndpoint) == "" {
		return nil, fmt.Errorf("unable to infer pool endpoint from enroll request")
	}
	req.Endpoint = boundEndpoint
	payload, err := template(req, poolToken)
	if err != nil {
		return nil, err
	}
	_, err = s.pg.ExecContext(ctx, `UPDATE pool_enroll_tokens SET used_at = NOW() WHERE token = $1`, token)
	if err != nil {
		return nil, err
	}
	err = s.UpsertManagedPool(ctx, shared.ManagedPool{
		ID:           req.PoolID,
		Name:         req.PoolName,
		Endpoint:     req.Endpoint,
		Token:        poolToken,
		ControllerID: req.ControllerID,
		Enabled:      true,
	})
	return payload, err
}

func (s *Store) initClickHouse(ctx context.Context) error {
	if err := s.execClickHouse(ctx, fmt.Sprintf(`CREATE DATABASE IF NOT EXISTS %s`, s.chDB)); err != nil {
		return err
	}
	tableSQL := fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s.metric_samples (
			pool_id String,
			pool_name String,
			node_id String,
			node_name String,
			metric_key String,
			scope String,
			unit String,
			value Float64,
			labels_json String,
			collected_at DateTime('UTC')
		)
		ENGINE = MergeTree
		ORDER BY (pool_id, node_id, metric_key, scope, collected_at)
		TTL collected_at + INTERVAL %d DAY DELETE
	`, s.chDB, maxInt(s.retentionDays, 1))
	return s.execClickHouse(ctx, tableSQL)
}

func (s *Store) SavePoolSnapshot(ctx context.Context, snapshot shared.PoolScrapeResponse) error {
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO pool_snapshots (pool_id, pool_name, scraped_at, status, error_count, node_count, controller, payload)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (pool_id) DO UPDATE SET
			pool_name = EXCLUDED.pool_name,
			scraped_at = EXCLUDED.scraped_at,
			status = EXCLUDED.status,
			error_count = EXCLUDED.error_count,
			node_count = EXCLUDED.node_count,
			controller = EXCLUDED.controller,
			payload = EXCLUDED.payload`,
		snapshot.PoolID, snapshot.PoolName, snapshot.ScrapedAt, snapshot.Status, snapshot.ErrorCount, snapshot.NodeCount, snapshot.Controller, payload,
	)
	return err
}

func (s *Store) LoadPoolSnapshots(ctx context.Context) (map[string]shared.PoolScrapeResponse, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT payload FROM pool_snapshots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]shared.PoolScrapeResponse{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var snapshot shared.PoolScrapeResponse
		if err := json.Unmarshal(payload, &snapshot); err != nil {
			return nil, err
		}
		out[snapshot.PoolID] = snapshot
	}
	return out, rows.Err()
}

func (s *Store) InsertSamples(ctx context.Context, samples []shared.MetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	for _, sample := range samples {
		row := map[string]any{
			"pool_id":      sample.PoolID,
			"pool_name":    sample.PoolName,
			"node_id":      sample.NodeID,
			"node_name":    sample.NodeName,
			"metric_key":   sample.MetricKey,
			"scope":        sample.Scope,
			"unit":         sample.Unit,
			"value":        sample.Value,
			"labels_json":  mustJSON(sample.Labels),
			"collected_at": sample.CollectedAt.UTC().Format("2006-01-02 15:04:05"),
		}
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	query := fmt.Sprintf("INSERT INTO %s.metric_samples FORMAT JSONEachRow", s.chDB)
	return s.execClickHouseWithBody(ctx, query, &body)
}

func (s *Store) LoadRecentSamples(ctx context.Context, since time.Time) ([]shared.MetricSample, error) {
	query := fmt.Sprintf(`
		SELECT pool_id, pool_name, node_id, node_name, metric_key, scope, unit, value, labels_json, toString(collected_at) AS collected_at_text
		FROM %s.metric_samples
		WHERE collected_at >= toDateTime('%s', 'UTC')
		ORDER BY collected_at DESC
		FORMAT JSONEachRow`,
		s.chDB, since.UTC().Format("2006-01-02 15:04:05"))
	req, err := s.newClickHouseRequest(ctx, query, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("clickhouse select failed: %s", strings.TrimSpace(string(body)))
	}
	scanner := bufio.NewScanner(resp.Body)
	var out []shared.MetricSample
	for scanner.Scan() {
		var row struct {
			PoolID      string  `json:"pool_id"`
			PoolName    string  `json:"pool_name"`
			NodeID      string  `json:"node_id"`
			NodeName    string  `json:"node_name"`
			MetricKey   string  `json:"metric_key"`
			Scope       string  `json:"scope"`
			Unit        string  `json:"unit"`
			Value       float64 `json:"value"`
			LabelsJSON  string  `json:"labels_json"`
			CollectedAt string  `json:"collected_at_text"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return nil, err
		}
		collectedAt, _ := time.Parse("2006-01-02 15:04:05", row.CollectedAt)
		sample := shared.MetricSample{
			PoolID:      row.PoolID,
			PoolName:    row.PoolName,
			NodeID:      row.NodeID,
			NodeName:    row.NodeName,
			MetricKey:   row.MetricKey,
			Scope:       row.Scope,
			Unit:        row.Unit,
			Value:       row.Value,
			CollectedAt: collectedAt.UTC(),
			Labels:      map[string]string{},
		}
		_ = json.Unmarshal([]byte(row.LabelsJSON), &sample.Labels)
		out = append(out, sample)
	}
	return out, scanner.Err()
}

func (s *Store) Compact(ctx context.Context, retention time.Duration) error {
	cutoff := time.Now().UTC().Add(-retention).Format("2006-01-02 15:04:05.000")
	query := fmt.Sprintf(`ALTER TABLE %s.metric_samples DELETE WHERE collected_at < toDateTime('%s', 'UTC')`, s.chDB, cutoff[:19])
	return s.execClickHouse(ctx, query)
}

// --- Tenant CRUD (Stage 5.0a) ---

func (s *Store) CreateTenant(ctx context.Context, req shared.TenantCreateRequest) (shared.Tenant, error) {
	tenant := shared.Tenant{
		ID:          "tenant-" + randomToken()[:12],
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		Enabled:     true,
		CreatedAt:   time.Now().UTC(),
	}
	if tenant.Name == "" {
		return shared.Tenant{}, fmt.Errorf("tenant name is required")
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO tenants (id, name, description, enabled, created_at)
		VALUES ($1,$2,$3,$4,$5)`,
		tenant.ID, tenant.Name, tenant.Description, tenant.Enabled, tenant.CreatedAt,
	)
	return tenant, err
}

func (s *Store) GetTenant(ctx context.Context, id string) (shared.Tenant, error) {
	var t shared.Tenant
	err := s.pg.QueryRowContext(ctx, `
		SELECT id, name, description, enabled, created_at FROM tenants WHERE id = $1`, id,
	).Scan(&t.ID, &t.Name, &t.Description, &t.Enabled, &t.CreatedAt)
	if err == sql.ErrNoRows {
		return shared.Tenant{}, err
	}
	return t, err
}

func (s *Store) ListTenants(ctx context.Context) ([]shared.Tenant, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id, name, description, enabled, created_at FROM tenants ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Tenant
	for rows.Next() {
		var t shared.Tenant
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.Enabled, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTenant(ctx context.Context, id string, req shared.TenantUpdateRequest) (shared.Tenant, error) {
	t, err := s.GetTenant(ctx, id)
	if err != nil {
		return shared.Tenant{}, err
	}
	if v := strings.TrimSpace(req.Name); v != "" {
		t.Name = v
	}
	if req.Description != "" {
		t.Description = req.Description
	}
	if req.Enabled != nil {
		t.Enabled = *req.Enabled
	}
	_, err = s.pg.ExecContext(ctx, `
		UPDATE tenants SET name = $2, description = $3, enabled = $4 WHERE id = $1`,
		t.ID, t.Name, t.Description, t.Enabled,
	)
	return t, err
}

func (s *Store) DeleteTenant(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM tenants WHERE id = $1`, id)
	return err
}

// --- Project CRUD (Stage 5.0a) ---

func (s *Store) CreateProject(ctx context.Context, tenantID string, req shared.ProjectCreateRequest) (shared.Project, error) {
	if _, err := s.GetTenant(ctx, tenantID); err != nil {
		return shared.Project{}, fmt.Errorf("tenant not found: %s", tenantID)
	}
	project := shared.Project{
		ID:          "project-" + randomToken()[:12],
		TenantID:    tenantID,
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		Enabled:     true,
		CreatedAt:   time.Now().UTC(),
	}
	if project.Name == "" {
		return shared.Project{}, fmt.Errorf("project name is required")
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO projects (id, tenant_id, name, description, enabled, created_at)
		VALUES ($1,$2,$3,$4,$5,$6)`,
		project.ID, project.TenantID, project.Name, project.Description, project.Enabled, project.CreatedAt,
	)
	return project, err
}

func (s *Store) GetProject(ctx context.Context, id string) (shared.Project, error) {
	var p shared.Project
	err := s.pg.QueryRowContext(ctx, `
		SELECT id, tenant_id, name, description, enabled, created_at FROM projects WHERE id = $1`, id,
	).Scan(&p.ID, &p.TenantID, &p.Name, &p.Description, &p.Enabled, &p.CreatedAt)
	return p, err
}

func (s *Store) ListProjectsByTenant(ctx context.Context, tenantID string) ([]shared.Project, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id, tenant_id, name, description, enabled, created_at FROM projects WHERE tenant_id = $1 ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Project
	for rows.Next() {
		var p shared.Project
		if err := rows.Scan(&p.ID, &p.TenantID, &p.Name, &p.Description, &p.Enabled, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListAllProjects(ctx context.Context) ([]shared.Project, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id, tenant_id, name, description, enabled, created_at FROM projects ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Project
	for rows.Next() {
		var p shared.Project
		if err := rows.Scan(&p.ID, &p.TenantID, &p.Name, &p.Description, &p.Enabled, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProject(ctx context.Context, id string, req shared.ProjectUpdateRequest) (shared.Project, error) {
	p, err := s.GetProject(ctx, id)
	if err != nil {
		return shared.Project{}, err
	}
	if v := strings.TrimSpace(req.Name); v != "" {
		p.Name = v
	}
	if req.Description != "" {
		p.Description = req.Description
	}
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	}
	_, err = s.pg.ExecContext(ctx, `
		UPDATE projects SET name = $2, description = $3, enabled = $4 WHERE id = $1`,
		p.ID, p.Name, p.Description, p.Enabled,
	)
	return p, err
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM projects WHERE id = $1`, id)
	return err
}

// --- User CRUD (Stage 5.1a) ---

func (s *Store) CreateUser(ctx context.Context, req shared.UserCreateRequest) (shared.User, error) {
	user := shared.User{
		ID:             "user-" + randomToken()[:12],
		Username:       strings.TrimSpace(req.Username),
		OrganizationID: strings.TrimSpace(req.OrganizationID),
		DisplayName:    strings.TrimSpace(req.DisplayName),
		Disabled:       false,
		CreatedAt:      time.Now().UTC(),
	}
	if user.Username == "" {
		return shared.User{}, fmt.Errorf("username is required")
	}
	if pwd := strings.TrimSpace(req.Password); pwd != "" {
		hash, err := hashPassword(pwd)
		if err != nil {
			return shared.User{}, err
		}
		user.PasswordHash = hash
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, organization_id, display_name, disabled, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		user.ID, user.Username, user.PasswordHash, user.OrganizationID, user.DisplayName, user.Disabled, user.CreatedAt,
	)
	return user, err
}

func (s *Store) GetUser(ctx context.Context, id string) (shared.User, error) {
	var u shared.User
	err := s.pg.QueryRowContext(ctx, `
		SELECT id, username, password_hash, oidc_sub, organization_id, display_name, disabled, created_at FROM users WHERE id = $1`, id,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.OIDCSub, &u.OrganizationID, &u.DisplayName, &u.Disabled, &u.CreatedAt)
	return u, err
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (shared.User, error) {
	var u shared.User
	err := s.pg.QueryRowContext(ctx, `
		SELECT id, username, password_hash, oidc_sub, organization_id, display_name, disabled, created_at FROM users WHERE username = $1`, username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.OIDCSub, &u.OrganizationID, &u.DisplayName, &u.Disabled, &u.CreatedAt)
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]shared.User, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id, username, password_hash, oidc_sub, organization_id, display_name, disabled, created_at FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.User
	for rows.Next() {
		var u shared.User
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.OIDCSub, &u.OrganizationID, &u.DisplayName, &u.Disabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(ctx context.Context, id string, req shared.UserUpdateRequest) (shared.User, error) {
	u, err := s.GetUser(ctx, id)
	if err != nil {
		return shared.User{}, err
	}
	if v := strings.TrimSpace(req.DisplayName); v != "" {
		u.DisplayName = v
	}
	if req.Disabled != nil {
		u.Disabled = *req.Disabled
	}
	_, err = s.pg.ExecContext(ctx, `
		UPDATE users SET display_name = $2, disabled = $3 WHERE id = $1`,
		u.ID, u.DisplayName, u.Disabled,
	)
	return u, err
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, id)
	return err
}

// --- Role CRUD (Stage 5.1a) ---

func (s *Store) CreateRole(ctx context.Context, req shared.RoleCreateRequest) (shared.Role, error) {
	role := shared.Role{
		ID:          "role-" + randomToken()[:12],
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
	}
	if role.Name == "" {
		return shared.Role{}, fmt.Errorf("role name is required")
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO roles (id, name, description) VALUES ($1,$2,$3)`,
		role.ID, role.Name, role.Description,
	)
	return role, err
}

func (s *Store) GetRole(ctx context.Context, id string) (shared.Role, error) {
	var r shared.Role
	err := s.pg.QueryRowContext(ctx, `SELECT id, name, description FROM roles WHERE id = $1`, id).Scan(&r.ID, &r.Name, &r.Description)
	return r, err
}

func (s *Store) ListRoles(ctx context.Context) ([]shared.Role, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id, name, description FROM roles ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Role
	for rows.Next() {
		var r shared.Role
		if err := rows.Scan(&r.ID, &r.Name, &r.Description); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRole(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM roles WHERE id = $1`, id)
	return err
}

// --- UserRoleBinding (Stage 5.1a) ---

func (s *Store) SetUserRoleBinding(ctx context.Context, binding shared.UserRoleBindingRequest) error {
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO user_role_bindings (user_id, role_id, scope_type, scope_id)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (user_id, role_id, scope_type, scope_id) DO NOTHING`,
		binding.UserID, binding.RoleID, binding.ScopeType, binding.ScopeID,
	)
	return err
}

func (s *Store) RemoveUserRoleBinding(ctx context.Context, binding shared.UserRoleBindingRequest) error {
	_, err := s.pg.ExecContext(ctx, `
		DELETE FROM user_role_bindings WHERE user_id = $1 AND role_id = $2 AND scope_type = $3 AND scope_id = $4`,
		binding.UserID, binding.RoleID, binding.ScopeType, binding.ScopeID,
	)
	return err
}

func (s *Store) ListUserRoleBindings(ctx context.Context, userID string) ([]shared.UserRoleBinding, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT user_id, role_id, scope_type, scope_id FROM user_role_bindings WHERE user_id = $1 ORDER BY role_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.UserRoleBinding
	for rows.Next() {
		var b shared.UserRoleBinding
		if err := rows.Scan(&b.UserID, &b.RoleID, &b.ScopeType, &b.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- TenantQuota + Workload cache (Stage 5.4) ---

func (s *Store) GetTenantQuota(ctx context.Context, id string) (shared.TenantQuota, error) {
	var q shared.TenantQuota
	var syncedAt sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT q.id, q.project_id, COALESCE(p.name, ''), COALESCE(t.id, ''), COALESCE(t.name, ''),
		       q.max_gpu, q.max_cpu, q.max_memory_gib, q.sync_status, q.sync_message, q.synced_at, q.created_at, q.updated_at
		FROM tenant_quotas q
		LEFT JOIN projects p ON p.id = q.project_id
		LEFT JOIN tenants t ON t.id = p.tenant_id
		WHERE q.id = $1`, id,
	).Scan(
		&q.ID, &q.ProjectID, &q.ProjectName, &q.TenantID, &q.TenantName,
		&q.MaxGPU, &q.MaxCPU, &q.MaxMemoryGiB, &q.SyncStatus, &q.SyncMessage, &syncedAt, &q.CreatedAt, &q.UpdatedAt,
	)
	if syncedAt.Valid {
		t := syncedAt.Time.UTC()
		q.SyncedAt = &t
	}
	return q, err
}

func (s *Store) PutTenantQuota(ctx context.Context, req shared.TenantQuotaRequest) (shared.TenantQuota, error) {
	project, err := s.GetProject(ctx, strings.TrimSpace(req.ProjectID))
	if err != nil {
		return shared.TenantQuota{}, fmt.Errorf("project not found: %s", req.ProjectID)
	}
	maxGPU := maxInt(req.MaxGPU, 0)
	maxCPU := maxInt(req.MaxCPU, 0)
	maxMemoryGiB := maxInt(req.MaxMemoryGiB, 0)
	var existingID string
	err = s.pg.QueryRowContext(ctx, `SELECT id FROM tenant_quotas WHERE project_id = $1`, project.ID).Scan(&existingID)
	switch {
	case err == sql.ErrNoRows:
		q := shared.TenantQuota{
			ID:           "quota-" + randomToken()[:12],
			ProjectID:    project.ID,
			ProjectName:  project.Name,
			MaxGPU:       maxGPU,
			MaxCPU:       maxCPU,
			MaxMemoryGiB: maxMemoryGiB,
			SyncStatus:   "pending",
			CreatedAt:    time.Now().UTC(),
			UpdatedAt:    time.Now().UTC(),
		}
		_, err = s.pg.ExecContext(ctx, `
			INSERT INTO tenant_quotas (id, project_id, max_gpu, max_cpu, max_memory_gib, sync_status, sync_message, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			q.ID, q.ProjectID, q.MaxGPU, q.MaxCPU, q.MaxMemoryGiB, q.SyncStatus, "", q.CreatedAt, q.UpdatedAt,
		)
		if err != nil {
			return shared.TenantQuota{}, err
		}
		return s.GetTenantQuota(ctx, q.ID)
	case err != nil:
		return shared.TenantQuota{}, err
	default:
		_, err = s.pg.ExecContext(ctx, `
			UPDATE tenant_quotas
			SET max_gpu = $2, max_cpu = $3, max_memory_gib = $4, sync_status = 'pending', sync_message = '', updated_at = NOW()
			WHERE id = $1`,
			existingID, maxGPU, maxCPU, maxMemoryGiB,
		)
		if err != nil {
			return shared.TenantQuota{}, err
		}
		return s.GetTenantQuota(ctx, existingID)
	}
}

func (s *Store) UpdateTenantQuotaSync(ctx context.Context, id, status, message string, syncedAt *time.Time) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE tenant_quotas
		SET sync_status = $2, sync_message = $3, synced_at = $4, updated_at = NOW()
		WHERE id = $1`,
		id, strings.TrimSpace(status), strings.TrimSpace(message), syncedAt,
	)
	return err
}

func (s *Store) ListTenantQuotas(ctx context.Context) ([]shared.TenantQuota, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT q.id, q.project_id, COALESCE(p.name, ''), COALESCE(t.id, ''), COALESCE(t.name, ''),
		       q.max_gpu, q.max_cpu, q.max_memory_gib, q.sync_status, q.sync_message, q.synced_at, q.created_at, q.updated_at
		FROM tenant_quotas q
		LEFT JOIN projects p ON p.id = q.project_id
		LEFT JOIN tenants t ON t.id = p.tenant_id
		ORDER BY t.name, p.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.TenantQuota
	for rows.Next() {
		var q shared.TenantQuota
		var syncedAt sql.NullTime
		if err := rows.Scan(
			&q.ID, &q.ProjectID, &q.ProjectName, &q.TenantID, &q.TenantName,
			&q.MaxGPU, &q.MaxCPU, &q.MaxMemoryGiB, &q.SyncStatus, &q.SyncMessage, &syncedAt, &q.CreatedAt, &q.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if syncedAt.Valid {
			t := syncedAt.Time.UTC()
			q.SyncedAt = &t
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) DeleteTenantQuota(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM tenant_quotas WHERE id = $1`, id)
	return err
}

func (s *Store) ReplaceWorkloads(ctx context.Context, workloads []shared.Workload) error {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM workloads`); err != nil {
		return err
	}
	for _, workload := range workloads {
		if strings.TrimSpace(workload.ID) == "" {
			workload.ID = "workload-" + randomToken()[:12]
		}
		if workload.CreatedAt.IsZero() {
			workload.CreatedAt = time.Now().UTC()
		}
		if workload.UpdatedAt.IsZero() {
			workload.UpdatedAt = time.Now().UTC()
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO workloads (
				id, k8s_uid, project_id, pool_id, name, namespace, workload_type, node_id, gpu_count,
				cpu_request_milli, memory_request_mib, status, source, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
			workload.ID, workload.K8sUID, workload.ProjectID, workload.PoolID, workload.Name, workload.Namespace, workload.Type,
			workload.NodeID, workload.GPUCount, workload.CPURequestMilli, workload.MemoryRequestMiB,
			workload.Status, workload.Source, workload.CreatedAt, workload.UpdatedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListWorkloads(ctx context.Context) ([]shared.Workload, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT w.id, w.k8s_uid, w.project_id, COALESCE(p.name, ''), w.pool_id, w.name, w.namespace, w.workload_type,
		       w.node_id, w.gpu_count, w.cpu_request_milli, w.memory_request_mib, w.status, w.source, w.created_at, w.updated_at
		FROM workloads w
		LEFT JOIN projects p ON p.id = w.project_id
		ORDER BY w.updated_at DESC, w.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Workload
	for rows.Next() {
		var w shared.Workload
		if err := rows.Scan(
			&w.ID, &w.K8sUID, &w.ProjectID, &w.ProjectName, &w.PoolID, &w.Name, &w.Namespace, &w.Type,
			&w.NodeID, &w.GPUCount, &w.CPURequestMilli, &w.MemoryRequestMiB, &w.Status, &w.Source, &w.CreatedAt, &w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) UpsertWorkload(ctx context.Context, wl shared.Workload) error {
	if wl.Name == "" {
		return nil
	}
	if wl.ID == "" {
		wl.ID = wl.Name + "-" + wl.Namespace
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO workloads (id, k8s_uid, project_id, pool_id, name, namespace, workload_type, node_id, gpu_count, cpu_request_milli, memory_request_mib, status, source, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NOW(),NOW())
		ON CONFLICT (k8s_uid) DO UPDATE SET
			project_id = EXCLUDED.project_id, pool_id = EXCLUDED.pool_id,
			name = EXCLUDED.name, namespace = EXCLUDED.namespace, workload_type = EXCLUDED.workload_type,
			node_id = EXCLUDED.node_id, gpu_count = EXCLUDED.gpu_count, cpu_request_milli = EXCLUDED.cpu_request_milli,
			memory_request_mib = EXCLUDED.memory_request_mib, status = EXCLUDED.status, updated_at = NOW()`,
		wl.ID, wl.K8sUID, wl.ProjectID, wl.PoolID, wl.Name, wl.Namespace, wl.Type, wl.NodeID,
		wl.GPUCount, wl.CPURequestMilli, wl.MemoryRequestMiB, wl.Status, wl.Source,
	)
	return err
}

func (s *Store) ReplacePoolWorkloads(ctx context.Context, poolID string, workloads []shared.Workload) error {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var managedPoolCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM managed_pools WHERE enabled = TRUE`).Scan(&managedPoolCount); err != nil {
		return err
	}
	if strings.TrimSpace(poolID) != "" && managedPoolCount <= 1 {
		// Legacy rows were written before workloads had pool ownership. In a single-pool
		// deployment we can safely attach them to the only pool so the replace step fully
		// cleans stale launcher/VM rows on the first sync after upgrade.
		if _, err := tx.ExecContext(ctx, `UPDATE workloads SET pool_id = $1 WHERE pool_id = '' AND source = 'k3s'`, poolID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM workloads WHERE pool_id = $1`, poolID); err != nil {
		return err
	}
	for _, workload := range workloads {
		if strings.TrimSpace(workload.PoolID) == "" {
			workload.PoolID = poolID
		}
		if strings.TrimSpace(workload.ID) == "" {
			workload.ID = "workload-" + randomToken()[:12]
		}
		if workload.CreatedAt.IsZero() {
			workload.CreatedAt = time.Now().UTC()
		}
		if workload.UpdatedAt.IsZero() {
			workload.UpdatedAt = time.Now().UTC()
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO workloads (
				id, k8s_uid, project_id, pool_id, name, namespace, workload_type, node_id, gpu_count,
				cpu_request_milli, memory_request_mib, status, source, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (k8s_uid) DO UPDATE SET
				project_id = EXCLUDED.project_id,
				pool_id = EXCLUDED.pool_id,
				name = EXCLUDED.name,
				namespace = EXCLUDED.namespace,
				workload_type = EXCLUDED.workload_type,
				node_id = EXCLUDED.node_id,
				gpu_count = EXCLUDED.gpu_count,
				cpu_request_milli = EXCLUDED.cpu_request_milli,
				memory_request_mib = EXCLUDED.memory_request_mib,
				status = EXCLUDED.status,
				source = EXCLUDED.source,
				created_at = EXCLUDED.created_at,
				updated_at = EXCLUDED.updated_at`,
			workload.ID, workload.K8sUID, workload.ProjectID, workload.PoolID, workload.Name, workload.Namespace, workload.Type,
			workload.NodeID, workload.GPUCount, workload.CPURequestMilli, workload.MemoryRequestMiB,
			workload.Status, workload.Source, workload.CreatedAt, workload.UpdatedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- Control Tasks (server↔poold dispatch) ---

func (s *Store) CreateControlTask(ctx context.Context, req shared.ControlTaskRequest) (shared.ControlTask, error) {
	task := shared.ControlTask{
		ID:             "task-" + randomToken()[:12],
		PoolID:         req.PoolID,
		TaskType:       req.TaskType,
		ResourceType:   req.ResourceType,
		ResourceID:     req.ResourceID,
		PayloadJSON:    req.PayloadJSON,
		Status:         "pending",
		IdempotencyKey: req.IdempotencyKey,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	if task.PayloadJSON == "" {
		task.PayloadJSON = "{}"
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO control_tasks (id,pool_id,task_type,resource_type,resource_id,payload_json,status,idempotency_key,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		task.ID, task.PoolID, task.TaskType, task.ResourceType, task.ResourceID, task.PayloadJSON, task.Status, task.IdempotencyKey, task.CreatedAt, task.UpdatedAt)
	return task, err
}

func (s *Store) GetControlTask(ctx context.Context, id string) (shared.ControlTask, error) {
	var t shared.ControlTask
	err := s.pg.QueryRowContext(ctx, `SELECT id,pool_id,task_type,resource_type,resource_id,payload_json,status,dispatch_count,last_dispatch_at,accepted_at,started_at,finished_at,result_json,error_message,idempotency_key,operator_user_id,created_at,updated_at FROM control_tasks WHERE id=$1`, id).
		Scan(&t.ID, &t.PoolID, &t.TaskType, &t.ResourceType, &t.ResourceID, &t.PayloadJSON, &t.Status, &t.DispatchCount, &t.LastDispatchAt, &t.AcceptedAt, &t.StartedAt, &t.FinishedAt, &t.ResultJSON, &t.ErrorMessage, &t.IdempotencyKey, &t.OperatorUserID, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) DeleteControlTask(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM control_tasks WHERE id=$1`, id)
	return err
}

func (s *Store) ListControlTasks(ctx context.Context) ([]shared.ControlTask, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id,pool_id,task_type,resource_type,resource_id,payload_json,status,dispatch_count,last_dispatch_at,accepted_at,started_at,finished_at,result_json,error_message,idempotency_key,operator_user_id,created_at,updated_at FROM control_tasks ORDER BY created_at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ControlTask
	for rows.Next() {
		var t shared.ControlTask
		if err := rows.Scan(&t.ID, &t.PoolID, &t.TaskType, &t.ResourceType, &t.ResourceID, &t.PayloadJSON, &t.Status, &t.DispatchCount, &t.LastDispatchAt, &t.AcceptedAt, &t.StartedAt, &t.FinishedAt, &t.ResultJSON, &t.ErrorMessage, &t.IdempotencyKey, &t.OperatorUserID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetLatestControlTaskForService(ctx context.Context, serviceID string) (shared.ControlTask, error) {
	var t shared.ControlTask
	var dispatchAt, acceptedAt, startedAt, finishedAt sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT id, pool_id, task_type, resource_type, resource_id, payload_json::text,
		       status, dispatch_count, last_dispatch_at, accepted_at, started_at, finished_at,
		       result_json::text, error_message, idempotency_key, operator_user_id, created_at, updated_at
		FROM control_tasks WHERE resource_id = $1 AND task_type = 'ai_service_apply'
		ORDER BY created_at DESC LIMIT 1`, serviceID).
		Scan(&t.ID, &t.PoolID, &t.TaskType, &t.ResourceType, &t.ResourceID, &t.PayloadJSON,
			&t.Status, &t.DispatchCount, &dispatchAt, &acceptedAt, &startedAt, &finishedAt,
			&t.ResultJSON, &t.ErrorMessage, &t.IdempotencyKey, &t.OperatorUserID, &t.CreatedAt, &t.UpdatedAt)
	if dispatchAt.Valid {
		t.LastDispatchAt = &dispatchAt.Time
	}
	if acceptedAt.Valid {
		t.AcceptedAt = &acceptedAt.Time
	}
	if startedAt.Valid {
		t.StartedAt = &startedAt.Time
	}
	if finishedAt.Valid {
		t.FinishedAt = &finishedAt.Time
	}
	return t, err
}

func (s *Store) UpdateControlTaskStatus(ctx context.Context, id, status, errMsg string) error {
	now := time.Now().UTC()
	switch status {
	case "dispatching":
		_, err := s.pg.ExecContext(ctx, `
			UPDATE control_tasks
			SET status = $2,
				error_message = '',
				updated_at = $3,
				last_dispatch_at = $3,
				dispatch_count = dispatch_count + 1
			WHERE id = $1`, id, status, now)
		return err
	case "completed":
		_, err := s.pg.ExecContext(ctx, `
			UPDATE control_tasks
			SET status = $2,
				result_json = $3::jsonb,
				error_message = '',
				updated_at = $4,
				finished_at = $4
			WHERE id = $1`, id, status, errMsg, now)
		return err
	case "failed":
		_, err := s.pg.ExecContext(ctx, `
			UPDATE control_tasks
			SET status = $2,
				error_message = $3,
				updated_at = $4,
				finished_at = $4
			WHERE id = $1`, id, status, errMsg, now)
		return err
	default:
		_, err := s.pg.ExecContext(ctx, `
			UPDATE control_tasks
			SET status = $2,
				error_message = $3,
				updated_at = $4
			WHERE id = $1`, id, status, errMsg, now)
		return err
	}
}

func (s *Store) GetManagedPool(ctx context.Context, id string) (shared.ManagedPool, error) {
	var p shared.ManagedPool
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,endpoint,token,controller_id,enabled,created_at,updated_at FROM managed_pools WHERE id=$1`, id).
		Scan(&p.ID, &p.Name, &p.Endpoint, &p.Token, &p.ControllerID, &p.Enabled, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// --- API Keys ---

func (s *Store) StoreAPIKey(ctx context.Context, userID, token, name string) error {
	h := sha256.Sum256([]byte(token))
	id := "apikey-" + hex.EncodeToString(randomBytes(8))
	_, err := s.pg.ExecContext(ctx, `INSERT INTO api_keys (id,user_id,key_hash,name,created_at) VALUES ($1,$2,$3,$4,NOW())`, id, userID, fmt.Sprintf("%x", h[:]), name)
	return err
}

func (s *Store) ListAPIKeys(ctx context.Context, userID string) ([]shared.APIKey, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id,user_id,name,expires_at,last_used_at,created_at FROM api_keys WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.APIKey
	for rows.Next() {
		var k shared.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.ExpiresAt, &k.LastUsedAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAPIKey(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM api_keys WHERE id=$1`, id)
	return err
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// --- AI platform formal objects (phase A1/A2) ---

func (s *Store) CreateOrganizationWithUser(ctx context.Context, req shared.OrganizationRequest, userReq shared.UserCreateRequest) (shared.Organization, shared.User, error) {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.Organization{}, shared.User{}, err
	}
	defer tx.Rollback()

	org := shared.Organization{
		ID:          "org-" + randomToken()[:12],
		Name:        strings.TrimSpace(req.Name),
		Kind:        strings.TrimSpace(req.Kind),
		Description: strings.TrimSpace(req.Description),
		Enabled:     true,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}
	if org.Name == "" {
		return shared.Organization{}, shared.User{}, fmt.Errorf("organization name is required")
	}
	if org.Kind == "" {
		org.Kind = "level1"
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO organizations (id,name,kind,description,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		org.ID, org.Name, org.Kind, org.Description, org.Enabled, org.CreatedAt, org.UpdatedAt,
	); err != nil {
		return shared.Organization{}, shared.User{}, err
	}

	user := shared.User{
		ID:             "user-" + randomToken()[:12],
		Username:       strings.TrimSpace(userReq.Username),
		OrganizationID: org.ID,
		DisplayName:    strings.TrimSpace(userReq.DisplayName),
		Disabled:       false,
		CreatedAt:      time.Now().UTC(),
	}
	if user.Username == "" {
		return shared.Organization{}, shared.User{}, fmt.Errorf("username is required")
	}
	if pwd := strings.TrimSpace(userReq.Password); pwd != "" {
		hash, err := hashPassword(pwd)
		if err != nil {
			return shared.Organization{}, shared.User{}, err
		}
		user.PasswordHash = hash
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, organization_id, display_name, disabled, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		user.ID, user.Username, user.PasswordHash, user.OrganizationID, user.DisplayName, user.Disabled, user.CreatedAt,
	); err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return shared.Organization{}, shared.User{}, fmt.Errorf("用户名已被注册: %s", user.Username)
		}
		return shared.Organization{}, shared.User{}, fmt.Errorf("user: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return shared.Organization{}, shared.User{}, err
	}
	return org, user, nil
}

func (s *Store) CreateOrganization(ctx context.Context, req shared.OrganizationRequest) (shared.Organization, error) {
	org := shared.Organization{
		ID:          "org-" + randomToken()[:12],
		Name:        strings.TrimSpace(req.Name),
		Kind:        strings.TrimSpace(req.Kind),
		Description: strings.TrimSpace(req.Description),
		Enabled:     true,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}
	if org.Name == "" {
		return shared.Organization{}, fmt.Errorf("organization name is required")
	}
	if org.Kind == "" {
		org.Kind = "level1"
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO organizations (id,name,kind,description,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		org.ID, org.Name, org.Kind, org.Description, org.Enabled, org.CreatedAt, org.UpdatedAt,
	)
	return org, err
}

func (s *Store) DeleteOrganization(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("organization id is required")
	}
	if id == "org-root" {
		return fmt.Errorf("root organization cannot be deleted")
	}
	var orgName string
	if err := s.pg.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id = $1`, id).Scan(&orgName); err != nil {
		return err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_service_keys WHERE service_instance_id IN (SELECT id FROM ai_service_instances WHERE organization_id = $1)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_service_revisions WHERE service_instance_id IN (SELECT id FROM ai_service_instances WHERE organization_id = $1)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_service_instances WHERE organization_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_usage_ledger WHERE organization_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM ai_model_releases
		WHERE project_space_id IN (
			SELECT ps.id FROM project_spaces ps
			WHERE ps.organization_id = $1
			   OR ps.owner_user_id IN (SELECT username FROM users WHERE organization_id = $1 OR display_name = $2)
		)`, id, orgName); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM project_spaces
		WHERE organization_id = $1
		   OR owner_user_id IN (SELECT username FROM users WHERE organization_id = $1 OR display_name = $2)`, id, orgName); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pool_grants WHERE organization_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM user_role_bindings
		WHERE user_id IN (
			SELECT username FROM users WHERE organization_id = $1 OR display_name = $2
			UNION
			SELECT id FROM users WHERE organization_id = $1 OR display_name = $2
		)
		OR scope_id = $1`, id, orgName); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM api_keys
		WHERE user_id IN (
			SELECT username FROM users WHERE organization_id = $1 OR display_name = $2
			UNION
			SELECT id FROM users WHERE organization_id = $1 OR display_name = $2
		)`, id, orgName); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE organization_id = $1 OR display_name = $2`, id, orgName); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *Store) ListOrganizations(ctx context.Context) ([]shared.Organization, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id,name,kind,description,enabled,created_at,updated_at FROM organizations ORDER BY kind, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.Organization
	for rows.Next() {
		var org shared.Organization
		if err := rows.Scan(&org.ID, &org.Name, &org.Kind, &org.Description, &org.Enabled, &org.CreatedAt, &org.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, org)
	}
	return out, rows.Err()
}

func (s *Store) GetOrganization(ctx context.Context, id string) (shared.Organization, error) {
	var org shared.Organization
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,name,kind,description,enabled,created_at,updated_at
		FROM organizations
		WHERE id = $1`, strings.TrimSpace(id)).
		Scan(&org.ID, &org.Name, &org.Kind, &org.Description, &org.Enabled, &org.CreatedAt, &org.UpdatedAt)
	return org, err
}

func (s *Store) CreateProjectSpace(ctx context.Context, userID string, req shared.ProjectSpaceRequest) (shared.ProjectSpace, error) {
	owner := strings.TrimSpace(userID)
	organizationID := strings.TrimSpace(req.OrganizationID)
	if organizationID == "" && owner != "" {
		if user, err := s.GetUserByUsername(ctx, owner); err == nil {
			organizationID = strings.TrimSpace(user.OrganizationID)
		}
	}
	if organizationID == "" && owner == "admin" {
		organizationID = "org-root"
	}
	ps := shared.ProjectSpace{
		ID:                "ps-" + randomToken()[:12],
		Name:              strings.TrimSpace(req.Name),
		OrganizationID:    organizationID,
		PoolID:            strings.TrimSpace(req.PoolID),
		OwnerUserID:       owner,
		StorageQuotaBytes: req.StorageQuotaBytes,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}
	ps.RegistryNamespace = ps.ID
	if ps.Name == "" {
		return shared.ProjectSpace{}, fmt.Errorf("project space name is required")
	}
	if ps.PoolID == "" {
		return shared.ProjectSpace{}, fmt.Errorf("pool_id is required")
	}
	if ps.OrganizationID == "" {
		return shared.ProjectSpace{}, fmt.Errorf("organization_id is required")
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO project_spaces (id,name,organization_id,pool_id,owner_user_id,storage_quota_bytes,registry_namespace,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		ps.ID, ps.Name, ps.OrganizationID, ps.PoolID, ps.OwnerUserID, ps.StorageQuotaBytes, ps.RegistryNamespace, ps.CreatedAt, ps.UpdatedAt)
	return ps, err
}

func (s *Store) ListProjectSpaces(ctx context.Context, userID string) ([]shared.ProjectSpace, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT ps.id, ps.name, COALESCE(NULLIF(ps.organization_id, ''), u.organization_id, ''), COALESCE(o.name, ''), ps.pool_id, ps.owner_user_id,
		       ps.storage_quota_bytes, COALESCE(NULLIF(ps.registry_namespace, ''), ps.id), (ps.resource_password_hash <> ''), ps.created_at, ps.updated_at
		FROM project_spaces ps
		LEFT JOIN users u ON u.username = ps.owner_user_id
		LEFT JOIN organizations o ON o.id = COALESCE(NULLIF(ps.organization_id, ''), u.organization_id, '')
		WHERE ($1 = '' OR ps.owner_user_id = $1)
		ORDER BY ps.owner_user_id, ps.name`, strings.TrimSpace(userID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ProjectSpace
	for rows.Next() {
		var ps shared.ProjectSpace
		if err := rows.Scan(&ps.ID, &ps.Name, &ps.OrganizationID, &ps.OrganizationName, &ps.PoolID, &ps.OwnerUserID, &ps.StorageQuotaBytes, &ps.RegistryNamespace, &ps.ResourcePasswordConfigured, &ps.CreatedAt, &ps.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ps)
	}
	return out, rows.Err()
}

func (s *Store) GetProjectSpace(ctx context.Context, id string) (shared.ProjectSpace, error) {
	var ps shared.ProjectSpace
	err := s.pg.QueryRowContext(ctx, `
		SELECT ps.id, ps.name, COALESCE(NULLIF(ps.organization_id, ''), u.organization_id, ''), COALESCE(o.name, ''), ps.pool_id, ps.owner_user_id,
		       ps.storage_quota_bytes, COALESCE(NULLIF(ps.registry_namespace, ''), ps.id), (ps.resource_password_hash <> ''), ps.created_at, ps.updated_at
		FROM project_spaces ps
		LEFT JOIN users u ON u.username = ps.owner_user_id
		LEFT JOIN organizations o ON o.id = COALESCE(NULLIF(ps.organization_id, ''), u.organization_id, '')
		WHERE ps.id = $1`, id).
		Scan(&ps.ID, &ps.Name, &ps.OrganizationID, &ps.OrganizationName, &ps.PoolID, &ps.OwnerUserID, &ps.StorageQuotaBytes, &ps.RegistryNamespace, &ps.ResourcePasswordConfigured, &ps.CreatedAt, &ps.UpdatedAt)
	return ps, err
}

func (s *Store) SetProjectSpaceResourcePassword(ctx context.Context, id, password string) error {
	password = strings.TrimSpace(password)
	if password == "" {
		return fmt.Errorf("resource password is required")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE project_spaces SET resource_password_hash = $2, updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id), hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) UpdateProjectSpaceStorageQuota(ctx context.Context, id string, quotaBytes int64) (shared.ProjectSpace, error) {
	if quotaBytes < 0 {
		quotaBytes = 0
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE project_spaces SET storage_quota_bytes = $2, updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id), quotaBytes)
	if err != nil {
		return shared.ProjectSpace{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return shared.ProjectSpace{}, sql.ErrNoRows
	}
	return s.GetProjectSpace(ctx, id)
}

func (s *Store) DeleteProjectSpace(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM project_spaces WHERE id = $1`, id)
	return err
}

func (s *Store) CreatePoolGrant(ctx context.Context, req shared.PoolGrantRequest) (shared.PoolGrant, error) {
	grant := shared.PoolGrant{
		ID:             "grant-" + randomToken()[:12],
		OrganizationID: strings.TrimSpace(req.OrganizationID),
		PoolID:         strings.TrimSpace(req.PoolID),
		CreatedAt:      time.Now().UTC(),
	}
	if grant.OrganizationID == "" || grant.PoolID == "" {
		return shared.PoolGrant{}, fmt.Errorf("organization_id and pool_id are required")
	}
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO pool_grants (id,organization_id,pool_id,created_at)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (organization_id, pool_id) DO UPDATE SET pool_id = EXCLUDED.pool_id
		RETURNING id,organization_id,pool_id,created_at`,
		grant.ID, grant.OrganizationID, grant.PoolID, grant.CreatedAt).
		Scan(&grant.ID, &grant.OrganizationID, &grant.PoolID, &grant.CreatedAt)
	return grant, err
}

func (s *Store) ListPoolGrants(ctx context.Context, organizationID string) ([]shared.PoolGrant, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,organization_id,pool_id,created_at
		FROM pool_grants
		WHERE ($1 = '' OR organization_id = $1)
		ORDER BY created_at DESC`, strings.TrimSpace(organizationID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.PoolGrant
	for rows.Next() {
		var grant shared.PoolGrant
		if err := rows.Scan(&grant.ID, &grant.OrganizationID, &grant.PoolID, &grant.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, grant)
	}
	return out, rows.Err()
}

func (s *Store) CreateComputeClass(ctx context.Context, req shared.ComputeClassRequest) (shared.ComputeClass, error) {
	item := shared.ComputeClass{
		ID:        "cc-" + randomToken()[:12],
		Name:      strings.TrimSpace(req.Name),
		PoolID:    strings.TrimSpace(req.PoolID),
		GPUVendor: strings.TrimSpace(req.GPUVendor),
		GPUModel:  strings.TrimSpace(req.GPUModel),
		Labels:    req.Labels,
		Enabled:   true,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if item.Name == "" || item.PoolID == "" {
		return shared.ComputeClass{}, fmt.Errorf("compute class name and pool_id are required")
	}
	if item.Labels == nil {
		item.Labels = map[string]string{}
	}
	labelsJSON, err := json.Marshal(item.Labels)
	if err != nil {
		return shared.ComputeClass{}, err
	}
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO compute_classes (id,name,pool_id,gpu_vendor,gpu_model,labels_json,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		item.ID, item.Name, item.PoolID, item.GPUVendor, item.GPUModel, labelsJSON, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListComputeClasses(ctx context.Context, poolID string) ([]shared.ComputeClass, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,name,pool_id,gpu_vendor,gpu_model,labels_json,enabled,created_at,updated_at
		FROM compute_classes
		WHERE ($1 = '' OR pool_id = $1)
		ORDER BY pool_id, name`, strings.TrimSpace(poolID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ComputeClass
	for rows.Next() {
		var item shared.ComputeClass
		var labelsRaw []byte
		if err := rows.Scan(&item.ID, &item.Name, &item.PoolID, &item.GPUVendor, &item.GPUModel, &labelsRaw, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Labels = map[string]string{}
		_ = json.Unmarshal(labelsRaw, &item.Labels)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) DeleteComputeClass(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM compute_classes WHERE id = $1`, id)
	return err
}

func (s *Store) CreateAIModelRelease(ctx context.Context, req shared.AIModelRelease) (shared.AIModelRelease, error) {
	item, err := ai.NormalizeModelRelease(req)
	if err != nil {
		return shared.AIModelRelease{}, err
	}
	item.ID = "model-" + randomToken()[:12]
	item.Enabled = true
	item.CreatedAt = time.Now().UTC()
	item.UpdatedAt = item.CreatedAt
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO ai_model_releases (id,name,version,source_uri,download_mode,transport_type,pool_id,project_space_id,status,last_error,download_progress,download_message,download_size_bytes,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		item.ID, item.Name, item.Version, item.SourceURI, item.DownloadMode, item.TransportType, item.PoolID, item.ProjectSpaceID, item.Status, item.LastError, item.DownloadProgress, item.DownloadMessage, item.DownloadSize, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListAIModelReleases(ctx context.Context) ([]shared.AIModelRelease, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,name,version,source_uri,download_mode,transport_type,pool_id,project_space_id,status,last_error,download_progress,download_message,download_size_bytes,download_total_bytes,download_speed_bytes,enabled,created_at,updated_at
		FROM ai_model_releases
		ORDER BY updated_at DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIModelRelease
	for rows.Next() {
		var item shared.AIModelRelease
		if err := rows.Scan(&item.ID, &item.Name, &item.Version, &item.SourceURI, &item.DownloadMode, &item.TransportType, &item.PoolID, &item.ProjectSpaceID, &item.Status, &item.LastError, &item.DownloadProgress, &item.DownloadMessage, &item.DownloadSize, &item.DownloadTotal, &item.DownloadSpeed, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIModelRelease(ctx context.Context, id string) (shared.AIModelRelease, error) {
	var item shared.AIModelRelease
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,name,version,source_uri,download_mode,transport_type,pool_id,project_space_id,status,last_error,enabled,created_at,updated_at
		FROM ai_model_releases WHERE id = $1`, strings.TrimSpace(id)).
		Scan(&item.ID, &item.Name, &item.Version, &item.SourceURI, &item.DownloadMode, &item.TransportType, &item.PoolID, &item.ProjectSpaceID, &item.Status, &item.LastError, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) UpdateAIModelReleaseLocation(ctx context.Context, id, sourceURI, status string) (shared.AIModelRelease, error) {
	sourceURI = strings.TrimSpace(sourceURI)
	status = strings.TrimSpace(status)
	if status == "" {
		status = "ready"
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE ai_model_releases SET source_uri = $2, status = $3, last_error = '', updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id), sourceURI, status)
	if err != nil {
		return shared.AIModelRelease{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return shared.AIModelRelease{}, sql.ErrNoRows
	}
	return s.GetAIModelRelease(ctx, id)
}

func (s *Store) UpdateAIModelReleaseStatus(ctx context.Context, id, status string) error {
	return s.UpdateAIModelReleaseStatusError(ctx, id, status, "")
}

func (s *Store) UpdateAIModelReleaseStatusError(ctx context.Context, id, status, lastError string) error {
	res, err := s.pg.ExecContext(ctx, `UPDATE ai_model_releases SET status = $2, last_error = $3, updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id), strings.TrimSpace(status), strings.TrimSpace(lastError))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) UpdateAIModelReleaseDownloadMessage(ctx context.Context, id, progress, message string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE ai_model_releases SET download_progress=$2, download_message=$3, status=CASE WHEN $2='completed' THEN 'ready' WHEN $2='failed' THEN 'failed' ELSE 'downloading' END, updated_at=NOW() WHERE id=$1`, strings.TrimSpace(id), strings.TrimSpace(progress), strings.TrimSpace(message))
	return err
}

func (s *Store) UpdateAIModelReleaseDownloadBytes(ctx context.Context, id string, bytes int64) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE ai_model_releases SET download_size_bytes=$2, updated_at=NOW() WHERE id=$1`, strings.TrimSpace(id), bytes)
	return err
}

func (s *Store) UpdateAIModelReleaseDownloadTotalSpeed(ctx context.Context, id string, total, speed int64) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE ai_model_releases SET download_total_bytes=$2, download_speed_bytes=$3, updated_at=NOW() WHERE id=$1`, strings.TrimSpace(id), total, speed)
	return err
}

func (s *Store) DeleteAIModelRelease(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM ai_model_releases WHERE id = $1`, id)
	return err
}

func (s *Store) DeleteAIServiceTemplate(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM ai_service_templates WHERE id = $1`, id)
	return err
}

func (s *Store) UpdateAIServiceTemplatePullStatus(ctx context.Context, name, status string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE ai_service_templates SET pull_status=$2, updated_at=NOW() WHERE name=$1`, name, status)
	return err
}

func (s *Store) BackfillAIServiceTemplateImageReleaseIDs(ctx context.Context) error {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,name,service_type,image,image_release_id,image_digest,pool_id,project_space_id,command_json,args_json,env_json,default_port,health_path,metering_mode,model_source_env,model_alias_env,enabled
		FROM ai_service_templates
		WHERE COALESCE(image_release_id, '') = '' AND COALESCE(image, '') <> ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type patch struct {
		id             string
		imageReleaseID string
		imageDigest    string
	}
	var patches []patch
	for rows.Next() {
		var item shared.AIServiceTemplate
		var commandJSON, argsJSON, envJSON []byte
		if err := rows.Scan(&item.ID, &item.Name, &item.ServiceType, &item.Image, &item.ImageReleaseID, &item.ImageDigest, &item.PoolID, &item.ProjectSpaceID, &commandJSON, &argsJSON, &envJSON, &item.DefaultPort, &item.HealthPath, &item.MeteringMode, &item.ModelSourceEnv, &item.ModelAliasEnv, &item.Enabled); err != nil {
			return err
		}
		_ = json.Unmarshal(commandJSON, &item.Command)
		_ = json.Unmarshal(argsJSON, &item.Args)
		item.Env = map[string]string{}
		_ = json.Unmarshal(envJSON, &item.Env)
		normalized, err := ai.NormalizeServiceTemplate(item)
		if err != nil || strings.TrimSpace(normalized.ImageReleaseID) == "" {
			continue
		}
		patches = append(patches, patch{id: item.ID, imageReleaseID: normalized.ImageReleaseID, imageDigest: normalized.ImageDigest})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range patches {
		if _, err := s.pg.ExecContext(ctx, `
			UPDATE ai_service_templates
			SET image_release_id=$2, image_digest=$3, updated_at=NOW()
			WHERE id=$1 AND COALESCE(image_release_id, '') = ''`,
			p.id, p.imageReleaseID, p.imageDigest); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateAIServiceTemplate(ctx context.Context, req shared.AIServiceTemplate) (shared.AIServiceTemplate, error) {
	item, err := ai.NormalizeServiceTemplate(req)
	if err != nil {
		return shared.AIServiceTemplate{}, err
	}
	item.ID = "aitpl-" + randomToken()[:12]
	item.Enabled = true
	item.CreatedAt = time.Now().UTC()
	item.UpdatedAt = item.CreatedAt
	commandJSON, _ := json.Marshal(item.Command)
	argsJSON, _ := json.Marshal(item.Args)
	envJSON, _ := json.Marshal(item.Env)
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO ai_service_templates (
			id,name,service_type,image,image_release_id,image_digest,pool_id,project_space_id,command_json,args_json,env_json,default_port,health_path,metering_mode,
			model_source_env,model_alias_env,enabled,created_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		item.ID, item.Name, item.ServiceType, item.Image, item.ImageReleaseID, item.ImageDigest, item.PoolID, item.ProjectSpaceID, commandJSON, argsJSON, envJSON, item.DefaultPort, item.HealthPath, item.MeteringMode,
		item.ModelSourceEnv, item.ModelAliasEnv, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListAIServiceTemplates(ctx context.Context) ([]shared.AIServiceTemplate, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,name,service_type,image,image_release_id,image_digest,pool_id,project_space_id,command_json,args_json,env_json,default_port,health_path,metering_mode,model_source_env,model_alias_env,pull_status,enabled,created_at,updated_at
		FROM ai_service_templates
		ORDER BY updated_at DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIServiceTemplate
	for rows.Next() {
		var item shared.AIServiceTemplate
		var commandJSON, argsJSON, envJSON []byte
		if err := rows.Scan(&item.ID, &item.Name, &item.ServiceType, &item.Image, &item.ImageReleaseID, &item.ImageDigest, &item.PoolID, &item.ProjectSpaceID, &commandJSON, &argsJSON, &envJSON, &item.DefaultPort, &item.HealthPath, &item.MeteringMode, &item.ModelSourceEnv, &item.ModelAliasEnv, &item.PullStatus, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(commandJSON, &item.Command)
		_ = json.Unmarshal(argsJSON, &item.Args)
		item.Env = map[string]string{}
		_ = json.Unmarshal(envJSON, &item.Env)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIServiceTemplate(ctx context.Context, id string) (shared.AIServiceTemplate, error) {
	var item shared.AIServiceTemplate
	var commandJSON, argsJSON, envJSON []byte
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,name,service_type,image,image_release_id,image_digest,pool_id,project_space_id,command_json,args_json,env_json,default_port,health_path,metering_mode,model_source_env,model_alias_env,enabled,created_at,updated_at
		FROM ai_service_templates WHERE id = $1`, strings.TrimSpace(id)).
		Scan(&item.ID, &item.Name, &item.ServiceType, &item.Image, &item.ImageReleaseID, &item.ImageDigest, &item.PoolID, &item.ProjectSpaceID, &commandJSON, &argsJSON, &envJSON, &item.DefaultPort, &item.HealthPath, &item.MeteringMode, &item.ModelSourceEnv, &item.ModelAliasEnv, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return shared.AIServiceTemplate{}, err
	}
	_ = json.Unmarshal(commandJSON, &item.Command)
	_ = json.Unmarshal(argsJSON, &item.Args)
	item.Env = map[string]string{}
	_ = json.Unmarshal(envJSON, &item.Env)
	return item, nil
}

func (s *Store) CreateWorkspaceStartupScript(ctx context.Context, req shared.WorkspaceStartupScript) (shared.WorkspaceStartupScript, error) {
	item := req
	item.ID = "wss-" + randomToken()[:12]
	item.ProjectSpaceID = strings.TrimSpace(item.ProjectSpaceID)
	item.PoolID = strings.TrimSpace(item.PoolID)
	item.Name = strings.TrimSpace(item.Name)
	item.Mode = strings.TrimSpace(item.Mode)
	if item.Name == "" {
		return shared.WorkspaceStartupScript{}, fmt.Errorf("name is required")
	}
	if item.ProjectSpaceID == "" || item.PoolID == "" {
		return shared.WorkspaceStartupScript{}, fmt.Errorf("project_space_id and pool_id are required")
	}
	if item.Mode == "" {
		item.Mode = "command"
	}
	if item.StartupScriptPath == "" && strings.EqualFold(item.Mode, "script") {
		item.StartupScriptPath = "/cqyd/startup/run.sh"
	}
	if item.Env == nil {
		item.Env = map[string]string{}
	}
	item.Enabled = true
	item.CreatedAt = time.Now().UTC()
	item.UpdatedAt = item.CreatedAt
	commandJSON, _ := json.Marshal(item.Command)
	argsJSON, _ := json.Marshal(item.Args)
	envJSON, _ := json.Marshal(item.Env)
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO workspace_startup_scripts (
			id,project_space_id,pool_id,name,description,mode,command_json,args_json,startup_script,startup_script_path,env_json,working_dir,enabled,created_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		item.ID, item.ProjectSpaceID, item.PoolID, item.Name, item.Description, item.Mode, commandJSON, argsJSON, item.StartupScript, item.StartupScriptPath, envJSON, item.WorkingDir, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListWorkspaceStartupScripts(ctx context.Context, projectSpaceID, poolID string) ([]shared.WorkspaceStartupScript, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,project_space_id,pool_id,name,description,mode,command_json,args_json,startup_script,startup_script_path,env_json,working_dir,enabled,created_at,updated_at
		FROM workspace_startup_scripts
		WHERE enabled = TRUE
		  AND ($1 = '' OR project_space_id = $1)
		  AND ($2 = '' OR pool_id = $2)
		ORDER BY updated_at DESC, name`, strings.TrimSpace(projectSpaceID), strings.TrimSpace(poolID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.WorkspaceStartupScript
	for rows.Next() {
		var item shared.WorkspaceStartupScript
		var commandJSON, argsJSON, envJSON []byte
		if err := rows.Scan(&item.ID, &item.ProjectSpaceID, &item.PoolID, &item.Name, &item.Description, &item.Mode, &commandJSON, &argsJSON, &item.StartupScript, &item.StartupScriptPath, &envJSON, &item.WorkingDir, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(commandJSON, &item.Command)
		_ = json.Unmarshal(argsJSON, &item.Args)
		item.Env = map[string]string{}
		_ = json.Unmarshal(envJSON, &item.Env)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) DisableWorkspaceStartupScript(ctx context.Context, id, projectSpaceID string) error {
	res, err := s.pg.ExecContext(ctx, `
		UPDATE workspace_startup_scripts
		SET enabled = FALSE, updated_at = NOW()
		WHERE id = $1 AND project_space_id = $2`, strings.TrimSpace(id), strings.TrimSpace(projectSpaceID))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) CreateWorkspaceModelSquareItem(ctx context.Context, req shared.WorkspaceModelSquareItem) (shared.WorkspaceModelSquareItem, error) {
	item := req
	item.ID = "wms-" + randomToken()[:12]
	item.PoolID = strings.TrimSpace(item.PoolID)
	item.ProjectSpaceID = strings.TrimSpace(item.ProjectSpaceID)
	item.SourceServiceInstanceID = strings.TrimSpace(item.SourceServiceInstanceID)
	item.SourceRevisionID = strings.TrimSpace(item.SourceRevisionID)
	item.Name = strings.TrimSpace(item.Name)
	if item.Name == "" {
		item.Name = strings.TrimSpace(item.ModelAlias)
	}
	if item.PoolID == "" || item.ProjectSpaceID == "" || item.SourceServiceInstanceID == "" || item.SourceRevisionID == "" {
		return shared.WorkspaceModelSquareItem{}, fmt.Errorf("pool, project space, service and revision are required")
	}
	if item.Name == "" {
		return shared.WorkspaceModelSquareItem{}, fmt.Errorf("name is required")
	}
	item.Enabled = true
	item.CreatedAt = time.Now().UTC()
	item.UpdatedAt = item.CreatedAt
	compileJSON, _ := json.Marshal(item.CompileRequest)
	deployJSON, _ := json.Marshal(item.DeploySpec)
	row := s.pg.QueryRowContext(ctx, `
		INSERT INTO workspace_model_square_items (
			id,pool_id,project_space_id,source_service_instance_id,source_revision_id,name,description,model_alias,model_release_id,model_name,model_version,
			template_id,image_name,image,image_release_id,compile_request_json,deploy_spec_json,enabled,created_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
		ON CONFLICT (project_space_id, source_service_instance_id, source_revision_id) WHERE enabled = TRUE
		DO UPDATE SET
			pool_id = EXCLUDED.pool_id,
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			model_alias = EXCLUDED.model_alias,
			model_release_id = EXCLUDED.model_release_id,
			model_name = EXCLUDED.model_name,
			model_version = EXCLUDED.model_version,
			template_id = EXCLUDED.template_id,
			image_name = EXCLUDED.image_name,
			image = EXCLUDED.image,
			image_release_id = EXCLUDED.image_release_id,
			compile_request_json = EXCLUDED.compile_request_json,
			deploy_spec_json = EXCLUDED.deploy_spec_json,
			updated_at = EXCLUDED.updated_at
		RETURNING id,created_at,updated_at`,
		item.ID, item.PoolID, item.ProjectSpaceID, item.SourceServiceInstanceID, item.SourceRevisionID, item.Name, item.Description, item.ModelAlias, item.ModelReleaseID, item.ModelName, item.ModelVersion,
		item.TemplateID, item.ImageName, item.Image, item.ImageReleaseID, compileJSON, deployJSON, item.Enabled, item.CreatedAt, item.UpdatedAt)
	if err := row.Scan(&item.ID, &item.CreatedAt, &item.UpdatedAt); err != nil {
		return shared.WorkspaceModelSquareItem{}, err
	}
	return item, nil
}

func (s *Store) ListWorkspaceModelSquareItems(ctx context.Context, poolID string) ([]shared.WorkspaceModelSquareItem, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,pool_id,project_space_id,source_service_instance_id,source_revision_id,name,description,model_alias,model_release_id,model_name,model_version,
		       template_id,image_name,image,image_release_id,compile_request_json,deploy_spec_json,enabled,created_at,updated_at
		FROM workspace_model_square_items
		WHERE enabled = TRUE AND ($1 = '' OR pool_id = $1)
		ORDER BY updated_at DESC, name`, strings.TrimSpace(poolID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.WorkspaceModelSquareItem
	for rows.Next() {
		var item shared.WorkspaceModelSquareItem
		var compileJSON, deployJSON []byte
		if err := rows.Scan(&item.ID, &item.PoolID, &item.ProjectSpaceID, &item.SourceServiceInstanceID, &item.SourceRevisionID, &item.Name, &item.Description, &item.ModelAlias, &item.ModelReleaseID, &item.ModelName, &item.ModelVersion,
			&item.TemplateID, &item.ImageName, &item.Image, &item.ImageReleaseID, &compileJSON, &deployJSON, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(compileJSON, &item.CompileRequest)
		_ = json.Unmarshal(deployJSON, &item.DeploySpec)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) DisableWorkspaceModelSquareItem(ctx context.Context, id, projectSpaceID string) error {
	res, err := s.pg.ExecContext(ctx, `
		UPDATE workspace_model_square_items
		SET enabled = FALSE, updated_at = NOW()
		WHERE id = $1 AND project_space_id = $2`, strings.TrimSpace(id), strings.TrimSpace(projectSpaceID))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) CreateAIServiceInstance(ctx context.Context, req shared.AIServiceInstanceRequest) (shared.AIServiceInstance, error) {
	item, err := ai.NormalizeServiceInstance(shared.AIServiceInstance{
		Name:           req.Name,
		OrganizationID: req.OrganizationID,
		PoolID:         req.PoolID,
		ComputeClassID: req.ComputeClassID,
		ModelAlias:     req.ModelAlias,
		DesiredState:   req.DesiredState,
		Replicas:       req.Replicas,
	})
	if err != nil {
		return shared.AIServiceInstance{}, err
	}
	item.ID = "svc-" + randomToken()[:12]
	item.Enabled = true
	item.CreatedAt = time.Now().UTC()
	item.UpdatedAt = item.CreatedAt
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO ai_service_instances (id,name,organization_id,pool_id,compute_class_id,model_alias,current_revision_id,desired_state,replicas,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,'',$7,$8,$9,$10,$11)`,
		item.ID, item.Name, item.OrganizationID, item.PoolID, item.ComputeClassID, item.ModelAlias, item.DesiredState, item.Replicas, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListAIServiceInstances(ctx context.Context, organizationID string) ([]shared.AIServiceInstance, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,name,organization_id,pool_id,compute_class_id,model_alias,current_revision_id,desired_state,replicas,enabled,created_at,updated_at
		FROM ai_service_instances
		WHERE ($1 = '' OR organization_id = $1)
		ORDER BY updated_at DESC, name`, strings.TrimSpace(organizationID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIServiceInstance
	for rows.Next() {
		var item shared.AIServiceInstance
		if err := rows.Scan(&item.ID, &item.Name, &item.OrganizationID, &item.PoolID, &item.ComputeClassID, &item.ModelAlias, &item.CurrentRevisionID, &item.DesiredState, &item.Replicas, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIServiceInstance(ctx context.Context, id string) (shared.AIServiceInstance, error) {
	var item shared.AIServiceInstance
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,name,organization_id,pool_id,compute_class_id,model_alias,current_revision_id,desired_state,replicas,enabled,created_at,updated_at
		FROM ai_service_instances WHERE id = $1`, strings.TrimSpace(id)).
		Scan(&item.ID, &item.Name, &item.OrganizationID, &item.PoolID, &item.ComputeClassID, &item.ModelAlias, &item.CurrentRevisionID, &item.DesiredState, &item.Replicas, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) CreateAIServiceRevision(ctx context.Context, req shared.AIServiceRevisionRequest) (shared.AIServiceRevision, error) {
	serviceID := strings.TrimSpace(req.ServiceInstanceID)
	if serviceID == "" {
		return shared.AIServiceRevision{}, fmt.Errorf("service_instance_id is required")
	}
	var nextNumber int
	if err := s.pg.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision_number), 0) + 1 FROM ai_service_revisions WHERE service_instance_id = $1`, serviceID).Scan(&nextNumber); err != nil {
		return shared.AIServiceRevision{}, err
	}
	compileJSON, _ := json.Marshal(req.CompileRequest)
	deployJSON, _ := json.Marshal(req.DeploySpec)
	item := shared.AIServiceRevision{
		ID:                 "rev-" + randomToken()[:12],
		ServiceInstanceID:  serviceID,
		TemplateID:         strings.TrimSpace(req.TemplateID),
		ModelReleaseID:     strings.TrimSpace(req.ModelReleaseID),
		RevisionNumber:     nextNumber,
		Status:             strings.TrimSpace(req.Status),
		CompileRequestJSON: string(compileJSON),
		DeploySpecJSON:     string(deployJSON),
		CreatedAt:          time.Now().UTC(),
	}
	if item.Status == "" {
		item.Status = "accepted"
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO ai_service_revisions (id,service_instance_id,template_id,model_release_id,revision_number,status,compile_request_json,deploy_spec_json,created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		item.ID, item.ServiceInstanceID, item.TemplateID, item.ModelReleaseID, item.RevisionNumber, item.Status, item.CompileRequestJSON, item.DeploySpecJSON, item.CreatedAt)
	return item, err
}

func (s *Store) ListAIServiceRevisions(ctx context.Context, serviceInstanceID string) ([]shared.AIServiceRevision, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,service_instance_id,template_id,model_release_id,revision_number,status,compile_request_json,deploy_spec_json,created_at
		FROM ai_service_revisions
		WHERE service_instance_id = $1
		ORDER BY revision_number DESC`, strings.TrimSpace(serviceInstanceID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIServiceRevision
	for rows.Next() {
		var item shared.AIServiceRevision
		if err := rows.Scan(&item.ID, &item.ServiceInstanceID, &item.TemplateID, &item.ModelReleaseID, &item.RevisionNumber, &item.Status, &item.CompileRequestJSON, &item.DeploySpecJSON, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIServiceRevision(ctx context.Context, id string) (shared.AIServiceRevision, error) {
	var item shared.AIServiceRevision
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,service_instance_id,template_id,model_release_id,revision_number,status,compile_request_json,deploy_spec_json,created_at
		FROM ai_service_revisions WHERE id = $1`, strings.TrimSpace(id)).
		Scan(&item.ID, &item.ServiceInstanceID, &item.TemplateID, &item.ModelReleaseID, &item.RevisionNumber, &item.Status, &item.CompileRequestJSON, &item.DeploySpecJSON, &item.CreatedAt)
	return item, err
}

func (s *Store) UpdateAIServiceRevisionPayload(ctx context.Context, revisionID, status string, compileReq shared.AIServiceCompileRequest, deploySpec shared.AIServiceDeploySpec) error {
	compileJSON, _ := json.Marshal(compileReq)
	deployJSON, _ := json.Marshal(deploySpec)
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_revisions
		SET status = $2, compile_request_json = $3::jsonb, deploy_spec_json = $4::jsonb
		WHERE id = $1`, revisionID, strings.TrimSpace(status), string(compileJSON), string(deployJSON))
	return err
}

func (s *Store) UpdateAIServiceRevisionStatus(ctx context.Context, revisionID, status string) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_revisions
		SET status = $2
		WHERE id = $1`, strings.TrimSpace(revisionID), strings.TrimSpace(status))
	return err
}

func (s *Store) SetAIServiceCurrentRevision(ctx context.Context, serviceInstanceID, revisionID string) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_instances
		SET current_revision_id = $2, updated_at = NOW()
		WHERE id = $1`, strings.TrimSpace(serviceInstanceID), strings.TrimSpace(revisionID))
	return err
}

func (s *Store) UpdateAIServiceInstanceLifecycle(ctx context.Context, serviceInstanceID, desiredState string, enabled bool) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_instances
		SET desired_state = $2,
			enabled = $3,
			updated_at = NOW()
		WHERE id = $1`, strings.TrimSpace(serviceInstanceID), strings.TrimSpace(desiredState), enabled)
	return err
}

func (s *Store) DisableAIServiceKeys(ctx context.Context, serviceInstanceID string) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_keys
		SET enabled = FALSE,
			updated_at = NOW()
		WHERE service_instance_id = $1`, strings.TrimSpace(serviceInstanceID))
	return err
}

func (s *Store) CreateAIServiceKey(ctx context.Context, req shared.AIServiceKeyRequest) (shared.AIServiceKey, error) {
	serviceID := strings.TrimSpace(req.ServiceInstanceID)
	name := strings.TrimSpace(req.Name)
	if serviceID == "" {
		return shared.AIServiceKey{}, fmt.Errorf("service_instance_id is required")
	}
	if name == "" {
		name = "default"
	}
	now := time.Now().UTC()
	item := shared.AIServiceKey{
		ID:                "svc-key-" + randomToken()[:12],
		ServiceInstanceID: serviceID,
		Name:              name,
		KeyValue:          "cqy_svc_" + randomToken(),
		Enabled:           true,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO ai_service_keys (id,service_instance_id,name,key_value,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		item.ID, item.ServiceInstanceID, item.Name, item.KeyValue, item.Enabled, item.CreatedAt, item.UpdatedAt)
	return item, err
}

func (s *Store) ListAIServiceKeys(ctx context.Context, serviceInstanceID string) ([]shared.AIServiceKey, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,service_instance_id,name,key_value,enabled,last_used_at,created_at,updated_at
		FROM ai_service_keys
		WHERE ($1 = '' OR service_instance_id = $1)
		ORDER BY updated_at DESC`, strings.TrimSpace(serviceInstanceID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIServiceKey
	for rows.Next() {
		var item shared.AIServiceKey
		var lastUsed sql.NullTime
		if err := rows.Scan(&item.ID, &item.ServiceInstanceID, &item.Name, &item.KeyValue, &item.Enabled, &lastUsed, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			t := lastUsed.Time.UTC()
			item.LastUsedAt = &t
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIServiceKeyByValue(ctx context.Context, keyValue string) (shared.AIServiceKey, error) {
	var item shared.AIServiceKey
	var lastUsed sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,service_instance_id,name,key_value,enabled,last_used_at,created_at,updated_at
		FROM ai_service_keys
		WHERE key_value = $1`,
		strings.TrimSpace(keyValue),
	).Scan(&item.ID, &item.ServiceInstanceID, &item.Name, &item.KeyValue, &item.Enabled, &lastUsed, &item.CreatedAt, &item.UpdatedAt)
	if lastUsed.Valid {
		t := lastUsed.Time.UTC()
		item.LastUsedAt = &t
	}
	return item, err
}

func (s *Store) GetAIServiceKey(ctx context.Context, id string) (shared.AIServiceKey, error) {
	var item shared.AIServiceKey
	var lastUsed sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,service_instance_id,name,key_value,enabled,last_used_at,created_at,updated_at
		FROM ai_service_keys
		WHERE id = $1`,
		strings.TrimSpace(id),
	).Scan(&item.ID, &item.ServiceInstanceID, &item.Name, &item.KeyValue, &item.Enabled, &lastUsed, &item.CreatedAt, &item.UpdatedAt)
	if lastUsed.Valid {
		t := lastUsed.Time.UTC()
		item.LastUsedAt = &t
	}
	return item, err
}

func (s *Store) DisableAIServiceKey(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_keys
		SET enabled = FALSE,
			updated_at = NOW()
		WHERE id = $1`,
		strings.TrimSpace(id),
	)
	return err
}

func (s *Store) TouchAIServiceKeyLastUsed(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `
		UPDATE ai_service_keys
		SET last_used_at = NOW(), updated_at = NOW()
		WHERE id = $1`,
		strings.TrimSpace(id),
	)
	return err
}

func (s *Store) CreateGatewayToken(ctx context.Context, req shared.GatewayTokenRequest) (shared.GatewayToken, error) {
	userID := strings.TrimSpace(req.UserID)
	orgID := strings.TrimSpace(req.OrganizationID)
	if userID == "" {
		return shared.GatewayToken{}, fmt.Errorf("user_id is required")
	}
	if user, err := s.GetUser(ctx, userID); err != nil {
		return shared.GatewayToken{}, fmt.Errorf("user not found: %s", userID)
	} else if orgID == "" {
		orgID = strings.TrimSpace(user.OrganizationID)
	}
	if orgID == "" {
		return shared.GatewayToken{}, fmt.Errorf("organization_id is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "default"
	}
	now := time.Now().UTC()
	item := shared.GatewayToken{
		ID:                "gw-token-" + randomToken()[:12],
		UserID:            userID,
		OrganizationID:    orgID,
		Name:              name,
		KeyValue:          "cqy_gw_" + randomToken(),
		Enabled:           true,
		MonthlyTokenQuota: req.MonthlyTokenQuota,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO gateway_tokens (id,user_id,organization_id,name,key_value,enabled,monthly_token_quota,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id,user_id,organization_id,name,key_value,enabled,monthly_token_quota,last_used_at,created_at,updated_at`,
		item.ID, item.UserID, item.OrganizationID, item.Name, item.KeyValue, item.Enabled, item.MonthlyTokenQuota, item.CreatedAt, item.UpdatedAt,
	).Scan(&item.ID, &item.UserID, &item.OrganizationID, &item.Name, &item.KeyValue, &item.Enabled, &item.MonthlyTokenQuota, newNullTimePtr(&item.LastUsedAt), &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return shared.GatewayToken{}, err
	}
	item.UsedTokens, _ = s.SumGatewayTokenUsageTokensSince(ctx, item.ID, monthStart(time.Now().UTC()))
	return item, nil
}

func (s *Store) ListGatewayTokens(ctx context.Context, organizationID string) ([]shared.GatewayToken, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,user_id,organization_id,name,key_value,enabled,monthly_token_quota,last_used_at,created_at,updated_at
		FROM gateway_tokens
		WHERE ($1 = '' OR organization_id = $1)
		ORDER BY updated_at DESC`, strings.TrimSpace(organizationID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.GatewayToken
	since := monthStart(time.Now().UTC())
	for rows.Next() {
		var item shared.GatewayToken
		var lastUsed sql.NullTime
		if err := rows.Scan(&item.ID, &item.UserID, &item.OrganizationID, &item.Name, &item.KeyValue, &item.Enabled, &item.MonthlyTokenQuota, &lastUsed, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			t := lastUsed.Time.UTC()
			item.LastUsedAt = &t
		}
		item.UsedTokens, _ = s.SumGatewayTokenUsageTokensSince(ctx, item.ID, since)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetGatewayTokenByValue(ctx context.Context, keyValue string) (shared.GatewayToken, error) {
	var item shared.GatewayToken
	var lastUsed sql.NullTime
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,user_id,organization_id,name,key_value,enabled,monthly_token_quota,last_used_at,created_at,updated_at
		FROM gateway_tokens
		WHERE key_value = $1`, strings.TrimSpace(keyValue)).Scan(&item.ID, &item.UserID, &item.OrganizationID, &item.Name, &item.KeyValue, &item.Enabled, &item.MonthlyTokenQuota, &lastUsed, &item.CreatedAt, &item.UpdatedAt)
	if lastUsed.Valid {
		t := lastUsed.Time.UTC()
		item.LastUsedAt = &t
	}
	if err == nil {
		item.UsedTokens, _ = s.SumGatewayTokenUsageTokensSince(ctx, item.ID, monthStart(time.Now().UTC()))
	}
	return item, err
}

func (s *Store) DisableGatewayToken(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE gateway_tokens SET enabled = FALSE, updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id))
	return err
}

func (s *Store) TouchGatewayTokenLastUsed(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE gateway_tokens SET last_used_at = NOW(), updated_at = NOW() WHERE id = $1`, strings.TrimSpace(id))
	return err
}

func (s *Store) CreateGatewayUpstream(ctx context.Context, req shared.GatewayUpstreamRequest) (shared.GatewayUpstream, error) {
	name := strings.TrimSpace(req.Name)
	baseURL := strings.TrimSpace(req.BaseURL)
	if name == "" || baseURL == "" {
		return shared.GatewayUpstream{}, fmt.Errorf("name and base_url are required")
	}
	provider := strings.TrimSpace(req.ProviderType)
	if provider == "" {
		provider = "openai_compatible"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	modelsJSON, _ := json.Marshal(req.Models)
	now := time.Now().UTC()
	item := shared.GatewayUpstream{ID: "gw-up-" + randomToken()[:12], Name: name, ProviderType: provider, BaseURL: baseURL, APIKey: strings.TrimSpace(req.APIKey), Models: req.Models, Enabled: enabled, Priority: req.Priority, CreatedAt: now, UpdatedAt: now}
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO gateway_upstreams (id,name,provider_type,base_url,api_key,models_json,enabled,priority,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING id,name,provider_type,base_url,api_key,models_json,enabled,priority,created_at,updated_at`,
		item.ID, item.Name, item.ProviderType, item.BaseURL, item.APIKey, string(modelsJSON), item.Enabled, item.Priority, item.CreatedAt, item.UpdatedAt,
	).Scan(&item.ID, &item.Name, &item.ProviderType, &item.BaseURL, &item.APIKey, scanModels(&item.Models), &item.Enabled, &item.Priority, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) ListGatewayUpstreams(ctx context.Context) ([]shared.GatewayUpstream, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id,name,provider_type,base_url,api_key,models_json,enabled,priority,created_at,updated_at FROM gateway_upstreams ORDER BY priority ASC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.GatewayUpstream
	for rows.Next() {
		var item shared.GatewayUpstream
		if err := rows.Scan(&item.ID, &item.Name, &item.ProviderType, &item.BaseURL, &item.APIKey, scanModels(&item.Models), &item.Enabled, &item.Priority, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetGatewayUpstream(ctx context.Context, id string) (shared.GatewayUpstream, error) {
	var item shared.GatewayUpstream
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,provider_type,base_url,api_key,models_json,enabled,priority,created_at,updated_at FROM gateway_upstreams WHERE id=$1`, strings.TrimSpace(id)).Scan(&item.ID, &item.Name, &item.ProviderType, &item.BaseURL, &item.APIKey, scanModels(&item.Models), &item.Enabled, &item.Priority, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) DisableGatewayUpstream(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE gateway_upstreams SET enabled=FALSE, updated_at=NOW() WHERE id=$1`, strings.TrimSpace(id))
	return err
}

func (s *Store) CreateGatewayModelRoute(ctx context.Context, req shared.GatewayModelRouteRequest) (shared.GatewayModelRoute, error) {
	pattern := strings.TrimSpace(req.ModelPattern)
	targetType := strings.TrimSpace(req.TargetType)
	targetID := strings.TrimSpace(req.TargetID)
	if pattern == "" || targetType == "" || targetID == "" {
		return shared.GatewayModelRoute{}, fmt.Errorf("model_pattern, target_type and target_id are required")
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := time.Now().UTC()
	item := shared.GatewayModelRoute{ID: "gw-route-" + randomToken()[:12], ModelPattern: pattern, TargetType: targetType, TargetID: targetID, Enabled: enabled, Priority: req.Priority, CreatedAt: now, UpdatedAt: now}
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO gateway_model_routes (id,model_pattern,target_type,target_id,enabled,priority,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id,model_pattern,target_type,target_id,enabled,priority,created_at,updated_at`,
		item.ID, item.ModelPattern, item.TargetType, item.TargetID, item.Enabled, item.Priority, item.CreatedAt, item.UpdatedAt,
	).Scan(&item.ID, &item.ModelPattern, &item.TargetType, &item.TargetID, &item.Enabled, &item.Priority, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) ListGatewayModelRoutes(ctx context.Context, enabledOnly bool) ([]shared.GatewayModelRoute, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,model_pattern,target_type,target_id,enabled,priority,created_at,updated_at
		FROM gateway_model_routes
		WHERE ($1 = FALSE OR enabled = TRUE)
		ORDER BY priority ASC, updated_at DESC`, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.GatewayModelRoute
	for rows.Next() {
		var item shared.GatewayModelRoute
		if err := rows.Scan(&item.ID, &item.ModelPattern, &item.TargetType, &item.TargetID, &item.Enabled, &item.Priority, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) DisableGatewayModelRoute(ctx context.Context, id string) error {
	_, err := s.pg.ExecContext(ctx, `UPDATE gateway_model_routes SET enabled=FALSE, updated_at=NOW() WHERE id=$1`, strings.TrimSpace(id))
	return err
}

func (s *Store) SumGatewayTokenUsageTokensSince(ctx context.Context, tokenID string, since time.Time) (int64, error) {
	var total sql.NullInt64
	err := s.pg.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_tokens),0) FROM ai_usage_ledger WHERE gateway_token_id=$1 AND requested_at >= $2`, strings.TrimSpace(tokenID), since).Scan(&total)
	if err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

type nullTimeScanner struct{ dest **time.Time }

func newNullTimePtr(dest **time.Time) any { return &nullTimeScanner{dest: dest} }

func (s *nullTimeScanner) Scan(value any) error {
	var nt sql.NullTime
	if err := nt.Scan(value); err != nil {
		return err
	}
	if nt.Valid {
		t := nt.Time.UTC()
		*s.dest = &t
	} else {
		*s.dest = nil
	}
	return nil
}

type modelsScanner struct{ dest *[]string }

func scanModels(dest *[]string) any { return &modelsScanner{dest: dest} }

func (s *modelsScanner) Scan(value any) error {
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	case nil:
		*s.dest = nil
		return nil
	default:
		return fmt.Errorf("unsupported models_json type %T", value)
	}
	var models []string
	if len(data) > 0 {
		if err := json.Unmarshal(data, &models); err != nil {
			return err
		}
	}
	*s.dest = models
	return nil
}

func (s *Store) RecordAIUsage(ctx context.Context, req shared.AIUsageRecordRequest) (shared.AIUsageRecord, error) {
	item := shared.AIUsageRecord{
		OrganizationID:    strings.TrimSpace(req.OrganizationID),
		ServiceInstanceID: strings.TrimSpace(req.ServiceInstanceID),
		ServiceKeyID:      strings.TrimSpace(req.ServiceKeyID),
		UserID:            strings.TrimSpace(req.UserID),
		GatewayTokenID:    strings.TrimSpace(req.GatewayTokenID),
		TargetType:        strings.TrimSpace(req.TargetType),
		UpstreamID:        strings.TrimSpace(req.UpstreamID),
		ModelAlias:        strings.TrimSpace(req.ModelAlias),
		PromptTokens:      req.PromptTokens,
		CompletionTokens:  req.CompletionTokens,
		TotalTokens:       req.TotalTokens,
		Source:            strings.TrimSpace(req.Source),
		MeteringStatus:    strings.TrimSpace(req.MeteringStatus),
		RequestedAt:       req.RequestedAt.UTC(),
	}
	if item.OrganizationID == "" {
		return shared.AIUsageRecord{}, fmt.Errorf("organization_id is required")
	}
	if item.ServiceInstanceID == "" && item.UpstreamID == "" {
		return shared.AIUsageRecord{}, fmt.Errorf("service_instance_id or upstream_id is required")
	}
	if item.RequestedAt.IsZero() {
		item.RequestedAt = time.Now().UTC()
	}
	if item.MeteringStatus == "" {
		item.MeteringStatus = "actual"
	}
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO ai_usage_ledger (
			organization_id,service_instance_id,service_key_id,user_id,gateway_token_id,target_type,upstream_id,model_alias,prompt_tokens,completion_tokens,total_tokens,source,metering_status,requested_at,created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NOW())
		RETURNING id, created_at`,
		item.OrganizationID, item.ServiceInstanceID, item.ServiceKeyID, item.UserID, item.GatewayTokenID, item.TargetType, item.UpstreamID, item.ModelAlias, item.PromptTokens, item.CompletionTokens, item.TotalTokens, item.Source, item.MeteringStatus, item.RequestedAt).Scan(&item.ID, &item.CreatedAt)
	return item, err
}

func (s *Store) DeleteInactiveAIUsage(ctx context.Context) (int64, error) {
	res, err := s.pg.ExecContext(ctx, `
		DELETE FROM ai_usage_ledger u
		WHERE (u.gateway_token_id <> '' AND NOT EXISTS (SELECT 1 FROM gateway_tokens t WHERE t.id = u.gateway_token_id AND t.enabled = TRUE))
		   OR (u.service_key_id <> '' AND NOT EXISTS (SELECT 1 FROM ai_service_keys k WHERE k.id = u.service_key_id AND k.enabled = TRUE))
		   OR (u.upstream_id <> '' AND NOT EXISTS (SELECT 1 FROM gateway_upstreams up WHERE up.id = u.upstream_id AND up.enabled = TRUE))
		   OR (u.service_instance_id <> '' AND NOT EXISTS (SELECT 1 FROM ai_service_instances svc WHERE svc.id = u.service_instance_id AND svc.enabled = TRUE AND svc.desired_state <> 'deleted'))`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) ListAIUsage(ctx context.Context, organizationID string, limit int) ([]shared.AIUsageRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,organization_id,service_instance_id,service_key_id,user_id,gateway_token_id,target_type,upstream_id,model_alias,prompt_tokens,completion_tokens,total_tokens,source,metering_status,requested_at,created_at
		FROM ai_usage_ledger
		WHERE ($1 = '' OR organization_id = $1)
		ORDER BY requested_at DESC, id DESC
		LIMIT $2`, strings.TrimSpace(organizationID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIUsageRecord
	for rows.Next() {
		var item shared.AIUsageRecord
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.ServiceInstanceID, &item.ServiceKeyID, &item.UserID, &item.GatewayTokenID, &item.TargetType, &item.UpstreamID, &item.ModelAlias, &item.PromptTokens, &item.CompletionTokens, &item.TotalTokens, &item.Source, &item.MeteringStatus, &item.RequestedAt, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetAIOrganizationQuota(ctx context.Context, organizationID string) (shared.AIOrganizationQuota, error) {
	var item shared.AIOrganizationQuota
	err := s.pg.QueryRowContext(ctx, `
		SELECT id,organization_id,monthly_token_quota,enabled,created_at,updated_at
		FROM ai_organization_quotas
		WHERE organization_id = $1`,
		strings.TrimSpace(organizationID),
	).Scan(&item.ID, &item.OrganizationID, &item.MonthlyTokenQuota, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return shared.AIOrganizationQuota{}, err
	}
	item.UsedTokens, _ = s.SumAIUsageTokensSince(ctx, item.OrganizationID, monthStart(time.Now().UTC()))
	return item, nil
}

func (s *Store) ListAIOrganizationQuotas(ctx context.Context) ([]shared.AIOrganizationQuota, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id,organization_id,monthly_token_quota,enabled,created_at,updated_at
		FROM ai_organization_quotas
		ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AIOrganizationQuota
	since := monthStart(time.Now().UTC())
	for rows.Next() {
		var item shared.AIOrganizationQuota
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.MonthlyTokenQuota, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.UsedTokens, _ = s.SumAIUsageTokensSince(ctx, item.OrganizationID, since)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) UpsertAIOrganizationQuota(ctx context.Context, req shared.AIOrganizationQuotaRequest) (shared.AIOrganizationQuota, error) {
	orgID := strings.TrimSpace(req.OrganizationID)
	if orgID == "" {
		return shared.AIOrganizationQuota{}, fmt.Errorf("organization_id is required")
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	id := "ai-quota-" + randomToken()[:12]
	var item shared.AIOrganizationQuota
	err := s.pg.QueryRowContext(ctx, `
		INSERT INTO ai_organization_quotas (id,organization_id,monthly_token_quota,enabled,created_at,updated_at)
		VALUES ($1,$2,$3,$4,NOW(),NOW())
		ON CONFLICT (organization_id) DO UPDATE SET
			monthly_token_quota = EXCLUDED.monthly_token_quota,
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
		RETURNING id,organization_id,monthly_token_quota,enabled,created_at,updated_at`,
		id, orgID, req.MonthlyTokenQuota, enabled,
	).Scan(&item.ID, &item.OrganizationID, &item.MonthlyTokenQuota, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return shared.AIOrganizationQuota{}, err
	}
	item.UsedTokens, _ = s.SumAIUsageTokensSince(ctx, item.OrganizationID, monthStart(time.Now().UTC()))
	return item, nil
}

func (s *Store) SumAIUsageTokensSince(ctx context.Context, organizationID string, since time.Time) (int64, error) {
	var total sql.NullInt64
	err := s.pg.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_tokens),0)
		FROM ai_usage_ledger
		WHERE organization_id = $1
			AND requested_at >= $2`,
		strings.TrimSpace(organizationID), since,
	).Scan(&total)
	if err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

func monthStart(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// --- Project Members (Stage 5.0b) ---

func (s *Store) AddProjectMember(ctx context.Context, projectID, userID, role string) error {
	if _, err := s.GetProject(ctx, projectID); err != nil {
		return fmt.Errorf("project not found: %s", projectID)
	}
	if _, err := s.GetUser(ctx, userID); err != nil {
		return fmt.Errorf("user not found: %s", userID)
	}
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1,$2,$3)
		ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role`,
		projectID, userID, strings.TrimSpace(role),
	)
	return err
}

func (s *Store) RemoveProjectMember(ctx context.Context, projectID, userID string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM project_members WHERE project_id = $1 AND user_id = $2`, projectID, userID)
	return err
}

func (s *Store) ListProjectMembers(ctx context.Context, projectID string) ([]shared.ProjectMember, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT pm.project_id, pm.user_id, pm.role, u.username, u.display_name
		FROM project_members pm JOIN users u ON pm.user_id = u.id
		WHERE pm.project_id = $1 ORDER BY u.username`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ProjectMember
	for rows.Next() {
		var m shared.ProjectMember
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Role, &m.Username, &m.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) ListUserProjects(ctx context.Context, userID string) ([]shared.ProjectMember, error) {
	rows, err := s.pg.QueryContext(ctx, `
		SELECT pm.project_id, pm.user_id, pm.role, u.username, u.display_name
		FROM project_members pm JOIN users u ON pm.user_id = u.id
		WHERE pm.user_id = $1 ORDER BY pm.project_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.ProjectMember
	for rows.Next() {
		var m shared.ProjectMember
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Role, &m.Username, &m.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- Audit Events (Stage 5.1a) ---

func (s *Store) InsertAuditEvent(ctx context.Context, event shared.AuditEvent) error {
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO audit_events (user_id, role, action, resource_type, resource_id, detail_json, source_ip, user_agent, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		event.UserID, event.Role, event.Action, event.ResourceType, event.ResourceID, event.DetailJSON, event.SourceIP, event.UserAgent, time.Now().UTC(),
	)
	return err
}

func (s *Store) ListAuditEvents(ctx context.Context, limit, offset int) ([]shared.AuditEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id, user_id, role, action, resource_type, resource_id, COALESCE(detail_json::text, '{}'), source_ip, user_agent, created_at
		FROM audit_events ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AuditEvent
	for rows.Next() {
		var e shared.AuditEvent
		if err := rows.Scan(&e.ID, &e.UserID, &e.Role, &e.Action, &e.ResourceType, &e.ResourceID, &e.DetailJSON, &e.SourceIP, &e.UserAgent, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListAuditEventsByRole(ctx context.Context, role string, limit, offset int) ([]shared.AuditEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	role = strings.TrimSpace(role)
	rows, err := s.pg.QueryContext(ctx, `
		SELECT id, user_id, role, action, resource_type, resource_id, COALESCE(detail_json::text, '{}'), source_ip, user_agent, created_at
		FROM audit_events WHERE role=$3 ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset, role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.AuditEvent
	for rows.Next() {
		var e shared.AuditEvent
		if err := rows.Scan(&e.ID, &e.UserID, &e.Role, &e.Action, &e.ResourceType, &e.ResourceID, &e.DetailJSON, &e.SourceIP, &e.UserAgent, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) InsertOperationLog(ctx context.Context, entry shared.OperationLog) error {
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO operation_logs (user_id, method, path, module, status_code, duration_ms, bytes_written, source_ip, user_agent, error_message, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		entry.UserID, entry.Method, entry.Path, entry.Module, entry.StatusCode, entry.DurationMillis, entry.BytesWritten,
		entry.SourceIP, entry.UserAgent, entry.ErrorMessage, time.Now().UTC(),
	)
	return err
}

func (s *Store) ListOperationLogs(ctx context.Context, limit, offset int, module string) ([]shared.OperationLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(module) != "" {
		rows, err = s.pg.QueryContext(ctx, `
			SELECT id, user_id, method, path, module, status_code, duration_ms, bytes_written, source_ip, user_agent, error_message, created_at
			FROM operation_logs WHERE module = $3 ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset, strings.TrimSpace(module))
	} else {
		rows, err = s.pg.QueryContext(ctx, `
			SELECT id, user_id, method, path, module, status_code, duration_ms, bytes_written, source_ip, user_agent, error_message, created_at
			FROM operation_logs ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.OperationLog
	for rows.Next() {
		var e shared.OperationLog
		if err := rows.Scan(&e.ID, &e.UserID, &e.Method, &e.Path, &e.Module, &e.StatusCode, &e.DurationMillis, &e.BytesWritten, &e.SourceIP, &e.UserAgent, &e.ErrorMessage, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- helpers ---

func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func legacyMarketplaceSHA256PasswordHash(password string) string {
	s := sha256.Sum256([]byte(password))
	return fmt.Sprintf("%x", s[:])
}

func verifyPassword(password, hash string) bool {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return false
	}
	if strings.HasPrefix(hash, "$2a$") || strings.HasPrefix(hash, "$2b$") || strings.HasPrefix(hash, "$2y$") {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	}
	return legacyMarketplaceSHA256PasswordHash(password) == hash
}

func validateMarketplacePassword(password string) error {
	if len(strings.TrimSpace(password)) < 8 {
		return fmt.Errorf("password must be at least 8 characters")
	}
	return nil
}

func (s *Store) execClickHouse(ctx context.Context, query string) error {
	return s.execClickHouseWithBody(ctx, query, nil)
}

func (s *Store) execClickHouseWithBody(ctx context.Context, query string, body io.Reader) error {
	req, err := s.newClickHouseRequest(ctx, query, body)
	if err != nil {
		return err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		payload, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("clickhouse query failed: %s", strings.TrimSpace(string(payload)))
	}
	io.Copy(io.Discard, resp.Body)
	return nil
}

func (s *Store) newClickHouseRequest(ctx context.Context, query string, body io.Reader) (*http.Request, error) {
	values := url.Values{}
	values.Set("query", query)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.chURL+"/?"+values.Encode(), body)
	if err != nil {
		return nil, err
	}
	if s.chUser != "" {
		req.SetBasicAuth(s.chUser, s.chPassword)
	}
	return req, nil
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func normalizeMarketplaceStringList(values []string) []string {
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

func marketplaceStringListJSONFromPayload(values []string, raw, field string) ([]string, string, error) {
	normalized := normalizeMarketplaceStringList(values)
	raw = strings.TrimSpace(raw)
	if len(normalized) == 0 && raw != "" {
		if !strings.HasPrefix(raw, "[") {
			if strings.TrimSpace(field) == "" {
				field = "字段"
			}
			return nil, "", fmt.Errorf("%s必须是字符串数组", field)
		}
		if err := json.Unmarshal([]byte(raw), &normalized); err != nil {
			if strings.TrimSpace(field) == "" {
				field = "字段"
			}
			return nil, "", fmt.Errorf("%s必须是字符串数组: %w", field, err)
		}
		normalized = normalizeMarketplaceStringList(normalized)
	}
	data, _ := json.Marshal(normalized)
	return normalized, string(data), nil
}

func marketplaceModelNameJSONArray(modelName string) (string, error) {
	data, err := json.Marshal([]string{strings.TrimSpace(modelName)})
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func validateMarketplaceKeyLimits(k shared.MarketplaceKey) error {
	if k.TokenQuota < 0 {
		return fmt.Errorf("密钥 token 额度不能为负")
	}
	if k.MoneyQuota < 0 {
		return fmt.Errorf("密钥金额额度不能为负")
	}
	if k.RateLimitPerMin < 0 {
		return fmt.Errorf("密钥 RPM 不能为负")
	}
	if k.TPM < 0 {
		return fmt.Errorf("密钥 TPM 不能为负")
	}
	return nil
}

func validateMarketplaceUserGroupLimits(g shared.MarketplaceUserGroup) error {
	if g.RateLimitPerMin < 0 {
		return fmt.Errorf("模型分组 RPM 不能为负")
	}
	if g.TPM < 0 {
		return fmt.Errorf("模型分组 TPM 不能为负")
	}
	if g.DefaultBalance < 0 {
		return fmt.Errorf("模型分组默认余额不能为负")
	}
	return nil
}

func validateMarketplaceRateGroupValues(rg shared.MarketplaceRateGroup) error {
	values := []struct {
		name  string
		value float64
	}{
		{name: "输入倍率", value: rg.InputRatio},
		{name: "输出倍率", value: rg.OutputRatio},
		{name: "缓存倍率", value: rg.CacheRatio},
	}
	for _, item := range values {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) {
			return fmt.Errorf("%s必须是有效数字", item.name)
		}
		if item.value < 0 {
			return fmt.Errorf("%s不能为负", item.name)
		}
	}
	return nil
}

func normalizeMarketplaceStoreRateGroup(rg shared.MarketplaceRateGroup) shared.MarketplaceRateGroup {
	rg.Name = strings.TrimSpace(rg.Name)
	if rg.InputRatio == 0 {
		rg.InputRatio = 1
	}
	if rg.OutputRatio == 0 {
		rg.OutputRatio = 1
	}
	if rg.CacheRatio == 0 {
		rg.CacheRatio = 0.5
	}
	if !rg.Enabled {
		rg.Enabled = true
	}
	return rg
}

func validateMarketplaceQuotaValues(q shared.MarketplaceQuota) error {
	if q.TokenLimit < 0 {
		return fmt.Errorf("配额 token 限制不能为负")
	}
	return nil
}

func validateMarketplaceRiskSettings(settings shared.MarketplaceRiskSettings) error {
	if settings.FailureWindowMinutes < 0 {
		return fmt.Errorf("失败统计窗口不能为负")
	}
	if settings.MaxFailuresPerWindow < 0 {
		return fmt.Errorf("失败次数阈值不能为负")
	}
	if settings.UserRequestWindowMinutes < 0 {
		return fmt.Errorf("用户请求统计窗口不能为负")
	}
	if settings.MaxUserRequestsPerWindow < 0 {
		return fmt.Errorf("用户请求次数阈值不能为负")
	}
	return nil
}

func mustJSON(v any) string {
	data, _ := json.Marshal(v)
	if len(data) == 0 {
		return "{}"
	}
	return string(data)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *Store) lookupPoolToken(ctx context.Context, id string) (string, error) {
	var token string
	err := s.pg.QueryRowContext(ctx, `SELECT token FROM managed_pools WHERE id = $1`, id).Scan(&token)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) setRuntimeValue(ctx context.Context, key, value string) error {
	_, err := s.pg.ExecContext(ctx, `
		INSERT INTO server_runtime (key, value, updated_at)
		VALUES ($1,$2,NOW())
		ON CONFLICT (key) DO UPDATE SET
			value = EXCLUDED.value,
			updated_at = EXCLUDED.updated_at`,
		key, value,
	)
	return err
}

func normalizeEnrollName(name, fallback string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
			lastDash = false
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = fallback + "-" + randomToken()[:8]
	}
	return out
}

type configTemplateFunc func(req shared.PoolEnrollRequest, poolToken string) ([]byte, error)

func randomToken() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func normalizeProfile(profile shared.CollectorProfile) shared.CollectorProfile {
	return shared.NormalizeCollectorProfile(profile, "Central collector profile")
}

func atoiDefault(raw string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return value
}

// ---- Marketplace ----

func (s *Store) CreateMarketplaceUser(ctx context.Context, username, password, displayName string) (shared.MarketplaceUser, error) {
	u := shared.MarketplaceUser{ID: "mktu-" + randomToken()[:12], Username: strings.TrimSpace(username), DisplayName: strings.TrimSpace(displayName), Disabled: false, IsAdmin: false, CreatedAt: time.Now().UTC()}
	if u.Username == "" {
		return shared.MarketplaceUser{}, fmt.Errorf("username required")
	}
	if err := validateMarketplacePassword(password); err != nil {
		return shared.MarketplaceUser{}, err
	}
	h, err := hashPassword(password)
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	u.PasswordHash = h
	modelGroupJSON := marketplaceUserModelGroupIDsJSON(u.ModelGroupIDs)
	_, err = s.pg.ExecContext(ctx, `INSERT INTO marketplace_users (id,username,password_hash,display_name,is_admin,disabled,group_id,rate_group_id,model_group_ids_json,balance,total_recharged,total_spent,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		u.ID, u.Username, u.PasswordHash, u.DisplayName, u.IsAdmin, u.Disabled, u.GroupID, u.RateGroupID, modelGroupJSON, u.Balance, u.TotalRecharged, u.TotalSpent, u.CreatedAt)
	if err != nil {
		return shared.MarketplaceUser{}, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

func (s *Store) CreateMarketplaceUserWithOptions(ctx context.Context, username, password, displayName, groupID, rateGroupID string, modelGroupIDs []string, initialBalance float64) (shared.MarketplaceUser, error) {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	defer tx.Rollback()
	balanceKind := "group_default"
	balanceDescription := "用户组默认余额"
	if initialBalance > 0 {
		balanceKind = "admin_initial"
		balanceDescription = "管理员初始额度"
	}
	u, err := createMarketplaceUserTx(ctx, tx, username, password, displayName, groupID, rateGroupID, modelGroupIDs, initialBalance, balanceKind, balanceDescription)
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	return u, tx.Commit()
}

func (s *Store) RegisterMarketplaceUser(ctx context.Context, username, password, displayName string, settings shared.MarketplaceRegistrationSettings, inviteCode string) (shared.MarketplaceUser, error) {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	defer tx.Rollback()
	if settings.InviteRequired {
		code := strings.TrimSpace(inviteCode)
		if code == "" {
			return shared.MarketplaceUser{}, fmt.Errorf("invite code required")
		}
		var invite shared.MarketplaceInviteCode
		var expires sql.NullTime
		err := tx.QueryRowContext(ctx, `UPDATE marketplace_invite_codes SET used_count=used_count+1 WHERE id IN (SELECT id FROM marketplace_invite_codes WHERE upper(btrim(code))=upper(btrim($1)) AND enabled=true AND used_count<max_uses AND (expires_at IS NULL OR expires_at>NOW()) FOR UPDATE) RETURNING id,code,max_uses,used_count,enabled,expires_at,created_at`, code).
			Scan(&invite.ID, &invite.Code, &invite.MaxUses, &invite.UsedCount, &invite.Enabled, &expires, &invite.CreatedAt)
		if err != nil {
			return shared.MarketplaceUser{}, err
		}
		if expires.Valid {
			invite.ExpiresAt = expires.Time
		}
	}
	u, err := createMarketplaceUserTx(ctx, tx, username, password, displayName, settings.DefaultGroupID, "", nil, settings.DefaultBalance, "register_default", "注册默认余额")
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	return u, tx.Commit()
}

func createMarketplaceUserTx(ctx context.Context, tx *sql.Tx, username, password, displayName, groupID, rateGroupID string, modelGroupIDs []string, initialBalance float64, balanceKind, balanceDescription string) (shared.MarketplaceUser, error) {
	u := shared.MarketplaceUser{ID: "mktu-" + randomToken()[:12], Username: strings.TrimSpace(username), DisplayName: strings.TrimSpace(displayName), Disabled: false, IsAdmin: false, GroupID: strings.TrimSpace(groupID), RateGroupID: strings.TrimSpace(rateGroupID), ModelGroupIDs: normalizeMarketplaceStringList(modelGroupIDs), CreatedAt: time.Now().UTC()}
	if u.Username == "" {
		return shared.MarketplaceUser{}, fmt.Errorf("username required")
	}
	if err := validateMarketplacePassword(password); err != nil {
		return shared.MarketplaceUser{}, err
	}
	h, err := hashPassword(password)
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	u.PasswordHash = h
	if u.GroupID != "" {
		var defaultBalance float64
		if err := tx.QueryRowContext(ctx, `SELECT default_balance FROM marketplace_user_groups WHERE id=$1 AND enabled=true`, u.GroupID).Scan(&defaultBalance); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.MarketplaceUser{}, fmt.Errorf("user group not found or disabled")
			}
			return shared.MarketplaceUser{}, err
		}
		if strings.TrimSpace(balanceKind) == "group_default" && initialBalance <= 0 && defaultBalance > 0 {
			initialBalance = defaultBalance
		}
	}
	if u.RateGroupID != "" {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_rate_groups WHERE id=$1 AND enabled=true`, u.RateGroupID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.MarketplaceUser{}, fmt.Errorf("rate group not found or disabled")
			}
			return shared.MarketplaceUser{}, err
		}
	}
	for _, groupID := range u.ModelGroupIDs {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_user_groups WHERE id=$1 AND enabled=true`, groupID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.MarketplaceUser{}, fmt.Errorf("model group not found or disabled")
			}
			return shared.MarketplaceUser{}, err
		}
	}
	if initialBalance > 0 {
		u.Balance = initialBalance
	}
	modelGroupJSON := marketplaceUserModelGroupIDsJSON(u.ModelGroupIDs)
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_users (id,username,password_hash,display_name,is_admin,disabled,group_id,rate_group_id,model_group_ids_json,balance,total_recharged,total_spent,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		u.ID, u.Username, u.PasswordHash, u.DisplayName, u.IsAdmin, u.Disabled, u.GroupID, u.RateGroupID, modelGroupJSON, u.Balance, u.TotalRecharged, u.TotalSpent, u.CreatedAt)
	if err != nil {
		return shared.MarketplaceUser{}, fmt.Errorf("create user: %w", err)
	}
	if initialBalance > 0 {
		kind := strings.TrimSpace(balanceKind)
		if kind == "" {
			kind = "register_default"
		}
		description := strings.TrimSpace(balanceDescription)
		if description == "" {
			description = "初始余额"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_balance_transactions (id,user_id,amount,balance_after,kind,description,operator_id,reference_id,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW())`,
			"mktbt-"+randomToken()[:12], u.ID, initialBalance, u.Balance, kind, description, "system", "")
		if err != nil {
			return shared.MarketplaceUser{}, err
		}
	}
	return u, nil
}

func (s *Store) EnsureMarketplaceAdmin(ctx context.Context, username, password string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		username = "admin"
	}
	existing, err := s.GetMarketplaceUserByUsername(ctx, username)
	if err == nil {
		if strings.TrimSpace(password) != "" && !verifyPassword(password, existing.PasswordHash) {
			if err := validateMarketplacePassword(password); err != nil {
				return err
			}
			h, hashErr := hashPassword(password)
			if hashErr != nil {
				return hashErr
			}
			_, err := s.pg.ExecContext(ctx, `UPDATE marketplace_users SET password_hash=$2, is_admin=TRUE, disabled=FALSE WHERE id=$1`, existing.ID, h)
			return err
		}
		if !existing.IsAdmin || existing.Disabled {
			_, err := s.pg.ExecContext(ctx, `UPDATE marketplace_users SET is_admin=TRUE, disabled=FALSE WHERE id=$1`, existing.ID)
			return err
		}
		return nil
	}
	if err := validateMarketplacePassword(password); err != nil {
		return err
	}
	h, err := hashPassword(password)
	if err != nil {
		return err
	}
	_, err = s.pg.ExecContext(ctx, `
		INSERT INTO marketplace_users (id,username,password_hash,display_name,is_admin,disabled,group_id,rate_group_id,model_group_ids_json,balance,total_recharged,total_spent,created_at)
		VALUES ($1,$2,$3,$2,TRUE,FALSE,'','','[]',0,0,0,NOW())
		ON CONFLICT (username) DO UPDATE SET is_admin=TRUE, disabled=FALSE`,
		"mktu-"+randomToken()[:12], username, h)
	return err
}

func (s *Store) GetMarketplaceUserByUsername(ctx context.Context, username string) (shared.MarketplaceUser, error) {
	var u shared.MarketplaceUser
	var modelGroups string
	err := s.pg.QueryRowContext(ctx, `SELECT id,username,password_hash,display_name,is_admin,disabled,group_id,rate_group_id,model_group_ids_json,balance,total_recharged,total_spent,created_at FROM marketplace_users WHERE username=$1`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.IsAdmin, &u.Disabled, &u.GroupID, &u.RateGroupID, &modelGroups, &u.Balance, &u.TotalRecharged, &u.TotalSpent, &u.CreatedAt)
	u.ModelGroupIDs = marketplaceUserModelGroupIDsFromJSON(modelGroups)
	return u, err
}

func (s *Store) GetMarketplaceUser(ctx context.Context, id string) (shared.MarketplaceUser, error) {
	var u shared.MarketplaceUser
	var modelGroups string
	err := s.pg.QueryRowContext(ctx, `SELECT id,username,password_hash,display_name,is_admin,disabled,group_id,rate_group_id,model_group_ids_json,balance,total_recharged,total_spent,created_at FROM marketplace_users WHERE id=$1`, id).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.IsAdmin, &u.Disabled, &u.GroupID, &u.RateGroupID, &modelGroups, &u.Balance, &u.TotalRecharged, &u.TotalSpent, &u.CreatedAt)
	u.ModelGroupIDs = marketplaceUserModelGroupIDsFromJSON(modelGroups)
	return u, err
}

func (s *Store) ListMarketplaceUsers(ctx context.Context) ([]shared.MarketplaceUser, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT u.id,u.username,u.display_name,u.is_admin,u.disabled,u.group_id,u.rate_group_id,u.model_group_ids_json,u.balance,u.total_recharged,u.total_spent,u.created_at,COALESCE(g.name,''),COALESCE(rg.name,'') FROM marketplace_users u LEFT JOIN marketplace_user_groups g ON g.id=u.group_id LEFT JOIN marketplace_rate_groups rg ON rg.id=u.rate_group_id ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceUser
	for rows.Next() {
		var u shared.MarketplaceUser
		var modelGroups string
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.IsAdmin, &u.Disabled, &u.GroupID, &u.RateGroupID, &modelGroups, &u.Balance, &u.TotalRecharged, &u.TotalSpent, &u.CreatedAt, &u.GroupName, &u.RateGroupName); err != nil {
			return nil, err
		}
		u.ModelGroupIDs = marketplaceUserModelGroupIDsFromJSON(modelGroups)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.enrichMarketplaceUserModelGroupNames(ctx, out)
	return out, nil
}

func (s *Store) DeleteMarketplaceUser(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("user id required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := marketplaceCannotRemoveLastAdminTx(ctx, tx, id, false, true); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_rate_windows WHERE scope IN (SELECT 'key:' || id FROM marketplace_keys WHERE user_id=$1)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_sessions WHERE user_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_quotas WHERE user_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_keys WHERE user_id=$1`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_users WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateMarketplaceUser(ctx context.Context, u shared.MarketplaceUser) error {
	modelGroupJSON := marketplaceUserModelGroupIDsJSON(u.ModelGroupIDs)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := marketplaceCannotRemoveLastAdminTx(ctx, tx, u.ID, u.IsAdmin, u.Disabled); err != nil {
		return err
	}
	if err := validateMarketplaceUserGroupRefsTx(ctx, tx, u.GroupID, u.RateGroupID, u.ModelGroupIDs); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET display_name=$2, is_admin=$3, disabled=$4, group_id=$5, rate_group_id=$6, model_group_ids_json=$7 WHERE id=$1`,
		u.ID, u.DisplayName, u.IsAdmin, u.Disabled, u.GroupID, u.RateGroupID, modelGroupJSON)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

func marketplaceCannotRemoveLastAdminTx(ctx context.Context, tx *sql.Tx, userID string, nextIsAdmin bool, nextDisabled bool) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("user id required")
	}
	var existingAdmin, existingDisabled bool
	if err := tx.QueryRowContext(ctx, `SELECT is_admin,disabled FROM marketplace_users WHERE id=$1`, userID).Scan(&existingAdmin, &existingDisabled); err != nil {
		return err
	}
	wasEnabledAdmin := existingAdmin && !existingDisabled
	willBeEnabledAdmin := nextIsAdmin && !nextDisabled
	if !wasEnabledAdmin || willBeEnabledAdmin {
		return nil
	}
	var otherEnabledAdmins int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_users WHERE id<>$1 AND is_admin=true AND disabled=false`, userID).Scan(&otherEnabledAdmins); err != nil {
		return err
	}
	if otherEnabledAdmins == 0 {
		return fmt.Errorf("last enabled admin cannot be removed")
	}
	return nil
}

func ensureMarketplaceActiveUserTx(ctx context.Context, tx *sql.Tx, userID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("user id required")
	}
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_users WHERE id=$1 AND disabled=false`, userID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("user not found or disabled")
		}
		return err
	}
	return nil
}

func ensureMarketplaceModelExistsTx(ctx context.Context, tx *sql.Tx, modelID string) error {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return fmt.Errorf("model id required")
	}
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE id=$1 AND enabled=true`, modelID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("quota model not found or disabled")
		}
		return err
	}
	return nil
}

func ensureMarketplaceRowsAffected(res sql.Result) error {
	if res == nil {
		return sql.ErrNoRows
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func validateMarketplaceUserGroupRefsTx(ctx context.Context, tx *sql.Tx, groupID, rateGroupID string, modelGroupIDs []string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID != "" {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_user_groups WHERE id=$1 AND enabled=true`, groupID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("user group not found or disabled")
			}
			return err
		}
	}
	rateGroupID = strings.TrimSpace(rateGroupID)
	if rateGroupID != "" {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_rate_groups WHERE id=$1 AND enabled=true`, rateGroupID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("rate group not found or disabled")
			}
			return err
		}
	}
	for _, idValue := range normalizeMarketplaceStringList(modelGroupIDs) {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_user_groups WHERE id=$1 AND enabled=true`, idValue).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("model group not found or disabled")
			}
			return err
		}
	}
	return nil
}

func marketplaceUserModelGroupIDsJSON(ids []string) string {
	ids = normalizeMarketplaceStringList(ids)
	data, _ := json.Marshal(ids)
	return string(data)
}

func marketplaceUserModelGroupIDsFromJSON(raw string) []string {
	var ids []string
	_ = json.Unmarshal([]byte(strings.TrimSpace(raw)), &ids)
	return normalizeMarketplaceStringList(ids)
}

func (s *Store) enrichMarketplaceUserModelGroupNames(ctx context.Context, users []shared.MarketplaceUser) {
	if len(users) == 0 {
		return
	}
	groups, err := s.ListMarketplaceUserGroups(ctx)
	if err != nil {
		return
	}
	byID := map[string]string{}
	for _, group := range groups {
		byID[group.ID] = group.Name
	}
	for i := range users {
		for _, id := range users[i].ModelGroupIDs {
			if name := strings.TrimSpace(byID[id]); name != "" {
				users[i].ModelGroupNames = append(users[i].ModelGroupNames, name)
			}
		}
	}
}

func (s *Store) UpdateMarketplaceUserProfile(ctx context.Context, userID, displayName string) (shared.MarketplaceUser, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return shared.MarketplaceUser{}, fmt.Errorf("user id required")
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_users SET display_name=$2 WHERE id=$1 AND disabled=false`, userID, strings.TrimSpace(displayName))
	if err != nil {
		return shared.MarketplaceUser{}, err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return shared.MarketplaceUser{}, err
	}
	return s.GetMarketplaceUser(ctx, userID)
}

func (s *Store) GetMarketplaceUserSettings(ctx context.Context, userID string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return map[string]any{}, fmt.Errorf("user id required")
	}
	var raw string
	err := s.pg.QueryRowContext(ctx, `SELECT COALESCE(setting_json::text,'{}') FROM marketplace_user_settings WHERE user_id=$1`, userID).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return map[string]any{}, nil
		}
		return map[string]any{}, err
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func (s *Store) UpdateMarketplaceUserSettings(ctx context.Context, userID string, settings map[string]any) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("user id required")
	}
	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureMarketplaceActiveUserTx(ctx, tx, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO marketplace_user_settings (user_id,setting_json,updated_at) VALUES ($1,$2::jsonb,NOW()) ON CONFLICT (user_id) DO UPDATE SET setting_json=EXCLUDED.setting_json, updated_at=NOW()`, userID, string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ChangeMarketplacePassword(ctx context.Context, userID, oldPwd, newPwd string) error {
	var hash string
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("user not found")
	}
	if err := s.pg.QueryRowContext(ctx, `SELECT password_hash FROM marketplace_users WHERE id=$1 AND disabled=false`, userID).Scan(&hash); err != nil {
		return fmt.Errorf("user not found")
	}
	if !verifyPassword(oldPwd, hash) {
		return fmt.Errorf("old password incorrect")
	}
	if err := validateMarketplacePassword(newPwd); err != nil {
		return err
	}
	newHash, err := hashPassword(newPwd)
	if err != nil {
		return err
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_users SET password_hash=$1 WHERE id=$2 AND disabled=false`, newHash, userID)
	if err != nil {
		return err
	}
	return ensureMarketplaceRowsAffected(res)
}

func normalizeMarketplaceStoreBillingUnit(modelType, unit string) string {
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

func normalizeMarketplaceStoreRechargePlan(plan shared.MarketplaceRechargePlan) shared.MarketplaceRechargePlan {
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

func validateMarketplaceRechargePlanValues(plan shared.MarketplaceRechargePlan) error {
	values := []struct {
		name  string
		value float64
	}{
		{name: "到账金额", value: plan.Amount},
		{name: "赠送金额", value: plan.BonusAmount},
		{name: "到账额度", value: plan.CreditAmount},
		{name: "售价", value: plan.Price},
	}
	for _, item := range values {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) {
			return fmt.Errorf("充值套餐%s必须是有效数字", item.name)
		}
		if item.value < 0 {
			return fmt.Errorf("充值套餐%s不能为负", item.name)
		}
	}
	if plan.CreditAmount <= 0 {
		return fmt.Errorf("充值套餐到账额度必须大于 0")
	}
	return nil
}

func normalizeMarketplaceRechargePaymentMethod(raw string) (string, error) {
	method := strings.ToLower(strings.TrimSpace(raw))
	if method == "" {
		return "manual", nil
	}
	if len(method) > 32 {
		return "", fmt.Errorf("支付方式长度不能超过 32")
	}
	for _, ch := range method {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return "", fmt.Errorf("支付方式只能包含小写字母、数字、下划线或连字符")
	}
	return method, nil
}

func (s *Store) CreateMarketplaceRechargePlan(ctx context.Context, plan shared.MarketplaceRechargePlan) (shared.MarketplaceRechargePlan, error) {
	plan = normalizeMarketplaceStoreRechargePlan(plan)
	if err := validateMarketplaceRechargePlanValues(plan); err != nil {
		return plan, err
	}
	if plan.ID == "" {
		plan.ID = "mktrp-" + randomToken()[:12]
	}
	plan.CreatedAt = time.Now().UTC()
	plan.UpdatedAt = plan.CreatedAt
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return plan, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_recharge_plans IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return plan, err
	}
	if err := ensureMarketplaceRechargePlanNameAvailable(ctx, tx, plan.Name, plan.ID); err != nil {
		return plan, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_recharge_plans (id,name,description,amount,bonus_amount,credit_amount,price,currency,status,enabled,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		plan.ID, plan.Name, plan.Description, plan.Amount, plan.BonusAmount, plan.CreditAmount, plan.Price, plan.Currency, plan.Status, plan.Enabled, plan.CreatedAt, plan.UpdatedAt)
	if err != nil {
		return plan, err
	}
	return plan, tx.Commit()
}

func (s *Store) ListMarketplaceRechargePlans(ctx context.Context, includeDisabled bool) ([]shared.MarketplaceRechargePlan, error) {
	q := `SELECT id,name,description,amount,bonus_amount,credit_amount,price,currency,status,enabled,created_at,updated_at FROM marketplace_recharge_plans`
	if !includeDisabled {
		q += ` WHERE enabled=true AND status<>'disabled'`
	}
	q += ` ORDER BY price ASC, created_at DESC`
	rows, err := s.pg.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceRechargePlan
	for rows.Next() {
		var item shared.MarketplaceRechargePlan
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.Amount, &item.BonusAmount, &item.CreditAmount, &item.Price, &item.Currency, &item.Status, &item.Enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceRechargePlan(ctx context.Context, id string) (shared.MarketplaceRechargePlan, error) {
	var item shared.MarketplaceRechargePlan
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,description,amount,bonus_amount,credit_amount,price,currency,status,enabled,created_at,updated_at FROM marketplace_recharge_plans WHERE id=$1`, strings.TrimSpace(id)).Scan(&item.ID, &item.Name, &item.Description, &item.Amount, &item.BonusAmount, &item.CreditAmount, &item.Price, &item.Currency, &item.Status, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func (s *Store) CreateMarketplaceRechargeOrder(ctx context.Context, userID, planID, paymentMethod string) (shared.MarketplaceRechargeOrder, error) {
	userID = strings.TrimSpace(userID)
	planID = strings.TrimSpace(planID)
	paymentMethod, err := normalizeMarketplaceRechargePaymentMethod(paymentMethod)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	plan, err := s.GetMarketplaceRechargePlan(ctx, planID)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	plan = normalizeMarketplaceStoreRechargePlan(plan)
	if !plan.Enabled || plan.Status == "disabled" {
		return shared.MarketplaceRechargeOrder{}, fmt.Errorf("plan disabled")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	defer tx.Rollback()
	if err := ensureMarketplaceActiveUserTx(ctx, tx, userID); err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_recharge_orders IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	var existing shared.MarketplaceRechargeOrder
	var paid sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT id,user_id,plan_id,plan_name,amount,bonus_amount,credit_amount,payable_amount,currency,status,payment_method,callback_json,created_at,paid_at FROM marketplace_recharge_orders WHERE user_id=$1 AND plan_id=$2 AND status='pending' ORDER BY created_at DESC LIMIT 1`, userID, plan.ID).
		Scan(&existing.ID, &existing.UserID, &existing.PlanID, &existing.PlanName, &existing.Amount, &existing.BonusAmount, &existing.CreditAmount, &existing.PayableAmount, &existing.Currency, &existing.Status, &existing.PaymentMethod, &existing.CallbackJSON, &existing.CreatedAt, &paid)
	if err == nil {
		if paid.Valid {
			existing.PaidAt = paid.Time
		}
		return existing, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return shared.MarketplaceRechargeOrder{}, err
	}
	order := shared.MarketplaceRechargeOrder{ID: "mktro-" + randomToken()[:12], UserID: userID, PlanID: plan.ID, PlanName: plan.Name, Amount: plan.Amount, BonusAmount: plan.BonusAmount, CreditAmount: plan.CreditAmount, PayableAmount: plan.Price, Currency: plan.Currency, Status: "pending", PaymentMethod: paymentMethod, CreatedAt: time.Now().UTC()}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_recharge_orders (id,user_id,plan_id,plan_name,amount,bonus_amount,credit_amount,payable_amount,currency,status,payment_method,callback_json,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		order.ID, order.UserID, order.PlanID, order.PlanName, order.Amount, order.BonusAmount, order.CreditAmount, order.PayableAmount, order.Currency, order.Status, order.PaymentMethod, `{}`, order.CreatedAt)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	return order, tx.Commit()
}

func (s *Store) ListMarketplaceRechargeOrders(ctx context.Context, userID string, limit int) ([]shared.MarketplaceRechargeOrder, error) {
	return s.ListMarketplaceRechargeOrdersPaged(ctx, userID, limit, 0)
}

func (s *Store) ListMarketplaceRechargeOrdersPaged(ctx context.Context, userID string, limit, offset int) ([]shared.MarketplaceRechargeOrder, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	q := `SELECT o.id,o.user_id,COALESCE(u.username,''),o.plan_id,o.plan_name,o.amount,o.bonus_amount,o.credit_amount,o.payable_amount,o.currency,o.status,o.payment_method,o.callback_json,o.created_at,o.paid_at FROM marketplace_recharge_orders o LEFT JOIN marketplace_users u ON u.id=o.user_id`
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(userID) != "" {
		rows, err = s.pg.QueryContext(ctx, q+` WHERE o.user_id=$1 ORDER BY o.created_at DESC LIMIT $2 OFFSET $3`, strings.TrimSpace(userID), limit, offset)
	} else {
		rows, err = s.pg.QueryContext(ctx, q+` ORDER BY o.created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceRechargeOrder
	for rows.Next() {
		var item shared.MarketplaceRechargeOrder
		var paid sql.NullTime
		if err := rows.Scan(&item.ID, &item.UserID, &item.Username, &item.PlanID, &item.PlanName, &item.Amount, &item.BonusAmount, &item.CreditAmount, &item.PayableAmount, &item.Currency, &item.Status, &item.PaymentMethod, &item.CallbackJSON, &item.CreatedAt, &paid); err != nil {
			return nil, err
		}
		if paid.Valid {
			item.PaidAt = paid.Time
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) ConfirmMarketplaceRechargeOrder(ctx context.Context, orderID, operatorID string, callback any) (shared.MarketplaceRechargeOrder, error) {
	callbackJSON, _ := json.Marshal(callback)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	defer tx.Rollback()
	var order shared.MarketplaceRechargeOrder
	err = tx.QueryRowContext(ctx, `UPDATE marketplace_recharge_orders SET status='paid', callback_json=$2, paid_at=NOW() WHERE id=$1 AND status='pending' RETURNING id,user_id,plan_id,plan_name,amount,bonus_amount,credit_amount,payable_amount,currency,status,payment_method,callback_json,created_at,paid_at`, strings.TrimSpace(orderID), string(callbackJSON)).Scan(&order.ID, &order.UserID, &order.PlanID, &order.PlanName, &order.Amount, &order.BonusAmount, &order.CreditAmount, &order.PayableAmount, &order.Currency, &order.Status, &order.PaymentMethod, &order.CallbackJSON, &order.CreatedAt, &order.PaidAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			var paid sql.NullTime
			err = tx.QueryRowContext(ctx, `SELECT id,user_id,plan_id,plan_name,amount,bonus_amount,credit_amount,payable_amount,currency,status,payment_method,callback_json,created_at,paid_at FROM marketplace_recharge_orders WHERE id=$1`, strings.TrimSpace(orderID)).
				Scan(&order.ID, &order.UserID, &order.PlanID, &order.PlanName, &order.Amount, &order.BonusAmount, &order.CreditAmount, &order.PayableAmount, &order.Currency, &order.Status, &order.PaymentMethod, &order.CallbackJSON, &order.CreatedAt, &paid)
			if err != nil {
				return shared.MarketplaceRechargeOrder{}, err
			}
			if paid.Valid {
				order.PaidAt = paid.Time
			}
			if order.Status == "paid" {
				return order, tx.Commit()
			}
			return shared.MarketplaceRechargeOrder{}, fmt.Errorf("recharge order is not pending")
		}
		return shared.MarketplaceRechargeOrder{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET balance=balance+$2,total_recharged=total_recharged+$2 WHERE id=$1 AND disabled=false`, order.UserID, order.CreditAmount)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return shared.MarketplaceRechargeOrder{}, fmt.Errorf("user not found or disabled")
	}
	var balanceAfter float64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM marketplace_users WHERE id=$1`, order.UserID).Scan(&balanceAfter); err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_balance_transactions (id,user_id,amount,balance_after,kind,description,operator_id,reference_id,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW())`, "mktbt-"+randomToken()[:12], order.UserID, order.CreditAmount, balanceAfter, "recharge", "充值订单入账", strings.TrimSpace(operatorID), order.ID)
	if err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	if err := tx.Commit(); err != nil {
		return shared.MarketplaceRechargeOrder{}, err
	}
	return order, nil
}

func normalizeMarketplaceStoreRedeemCode(code shared.MarketplaceRedeemCode) shared.MarketplaceRedeemCode {
	code.Code = strings.ToUpper(strings.TrimSpace(code.Code))
	if code.Code == "" {
		code.Code = strings.ToUpper(randomToken()[:10])
	}
	if code.MaxUses <= 0 {
		code.MaxUses = 1
	}
	code.UsedCount = 0
	code.Status = strings.ToLower(strings.TrimSpace(code.Status))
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

func normalizeMarketplaceStoreInviteCode(invite shared.MarketplaceInviteCode) shared.MarketplaceInviteCode {
	invite.Code = strings.TrimSpace(invite.Code)
	if invite.Code == "" {
		invite.Code = strings.ToUpper(randomToken()[:10])
	}
	if invite.MaxUses <= 0 {
		invite.MaxUses = 1
	}
	invite.UsedCount = 0
	if !invite.Enabled {
		invite.Enabled = true
	}
	return invite
}

func (s *Store) CreateMarketplaceRedeemCode(ctx context.Context, code shared.MarketplaceRedeemCode) (shared.MarketplaceRedeemCode, error) {
	code = normalizeMarketplaceStoreRedeemCode(code)
	if code.ID == "" {
		code.ID = "mktrc-" + randomToken()[:12]
	}
	if code.CreditAmount <= 0 {
		return code, fmt.Errorf("兑换码额度必须大于 0")
	}
	code.CreatedAt = time.Now().UTC()
	var expires any
	if !code.ExpiresAt.IsZero() {
		expires = code.ExpiresAt
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return code, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_redeem_codes IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return code, err
	}
	if err := ensureMarketplaceRedeemCodeAvailable(ctx, tx, code.Code, code.ID); err != nil {
		return code, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO marketplace_redeem_codes (id,code,credit_amount,max_uses,used_count,status,enabled,expires_at,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, code.ID, code.Code, code.CreditAmount, code.MaxUses, code.UsedCount, code.Status, code.Enabled, expires, code.CreatedAt); err != nil {
		return code, err
	}
	return code, tx.Commit()
}

func (s *Store) ListMarketplaceRedeemCodes(ctx context.Context) ([]shared.MarketplaceRedeemCode, error) {
	return s.ListMarketplaceRedeemCodesPaged(ctx, 500, 0)
}

func (s *Store) ListMarketplaceRedeemCodesPaged(ctx context.Context, limit, offset int) ([]shared.MarketplaceRedeemCode, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.pg.QueryContext(ctx, `SELECT id,code,credit_amount,max_uses,used_count,status,enabled,expires_at,created_at FROM marketplace_redeem_codes ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceRedeemCode
	for rows.Next() {
		var item shared.MarketplaceRedeemCode
		var expires sql.NullTime
		if err := rows.Scan(&item.ID, &item.Code, &item.CreditAmount, &item.MaxUses, &item.UsedCount, &item.Status, &item.Enabled, &expires, &item.CreatedAt); err != nil {
			return nil, err
		}
		if expires.Valid {
			item.ExpiresAt = expires.Time
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) RedeemMarketplaceCode(ctx context.Context, userID, rawCode string) (shared.MarketplaceBalanceTransaction, error) {
	userID = strings.TrimSpace(userID)
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	defer tx.Rollback()
	if err := ensureMarketplaceActiveUserTx(ctx, tx, userID); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	var item shared.MarketplaceRedeemCode
	err = tx.QueryRowContext(ctx, `UPDATE marketplace_redeem_codes SET used_count=used_count+1 WHERE id IN (SELECT id FROM marketplace_redeem_codes WHERE upper(btrim(code))=upper(btrim($1)) AND enabled=true AND status='enabled' AND used_count<max_uses AND (expires_at IS NULL OR expires_at>NOW()) FOR UPDATE) RETURNING id,code,credit_amount,max_uses,used_count,status,enabled,created_at`, code).Scan(&item.ID, &item.Code, &item.CreditAmount, &item.MaxUses, &item.UsedCount, &item.Status, &item.Enabled, &item.CreatedAt)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	var existingRedeemID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM marketplace_balance_transactions WHERE user_id=$1 AND reference_id=$2 AND kind='redeem' LIMIT 1`, userID, item.ID).Scan(&existingRedeemID)
	if err == nil {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("redeem code already used by user")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET balance=balance+$2,total_recharged=total_recharged+$2 WHERE id=$1 AND disabled=false`, userID, item.CreditAmount)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("user not found or disabled")
	}
	var balanceAfter float64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM marketplace_users WHERE id=$1`, userID).Scan(&balanceAfter); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	bt := shared.MarketplaceBalanceTransaction{ID: "mktbt-" + randomToken()[:12], UserID: userID, Amount: item.CreditAmount, BalanceAfter: balanceAfter, Kind: "redeem", Description: "兑换码入账", ReferenceID: item.ID, CreatedAt: time.Now().UTC()}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_balance_transactions (id,user_id,amount,balance_after,kind,description,operator_id,reference_id,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, bt.ID, bt.UserID, bt.Amount, bt.BalanceAfter, bt.Kind, bt.Description, bt.OperatorID, bt.ReferenceID, bt.CreatedAt)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	if err := tx.Commit(); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	return bt, nil
}

func normalizeMarketplaceBalanceKind(kind string, amount float64) string {
	kind = strings.TrimSpace(kind)
	if kind != "" {
		return kind
	}
	if amount < 0 {
		return "deduct"
	}
	return "adjust"
}

func marketplaceBalanceTotalDeltas(kind string, amount float64) (float64, float64) {
	kind = normalizeMarketplaceBalanceKind(kind, amount)
	switch kind {
	case "recharge", "redeem":
		if amount > 0 {
			return amount, 0
		}
	case "refund", "settle_refund":
		if amount > 0 {
			return 0, -amount
		}
		return 0, 0
	}
	if amount > 0 && (kind == "adjust" || kind == "admin_adjust" || kind == "manual_adjust") {
		return amount, 0
	}
	if amount < 0 {
		return 0, -amount
	}
	return 0, 0
}

func (s *Store) AdjustMarketplaceUserBalance(ctx context.Context, userID string, amount float64, kind, description, operatorID string) (shared.MarketplaceBalanceTransaction, error) {
	if strings.TrimSpace(userID) == "" {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("user_id required")
	}
	if amount == 0 {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("amount required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	defer tx.Rollback()

	normalizedKind := normalizeMarketplaceBalanceKind(kind, amount)
	rechargeDelta, spentDelta := marketplaceBalanceTotalDeltas(normalizedKind, amount)
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET balance=balance+$2,total_recharged=GREATEST(total_recharged+$3,0),total_spent=GREATEST(total_spent+$4,0) WHERE id=$1 AND disabled=false`, userID, amount, rechargeDelta, spentDelta)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("user not found or disabled")
	}
	var balanceAfter float64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM marketplace_users WHERE id=$1`, userID).Scan(&balanceAfter); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	item := shared.MarketplaceBalanceTransaction{
		ID:           "mktbt-" + randomToken()[:12],
		UserID:       userID,
		Amount:       amount,
		BalanceAfter: balanceAfter,
		Kind:         normalizedKind,
		Description:  strings.TrimSpace(description),
		OperatorID:   strings.TrimSpace(operatorID),
		CreatedAt:    time.Now().UTC(),
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_balance_transactions (id,user_id,amount,balance_after,kind,description,operator_id,reference_id,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		item.ID, item.UserID, item.Amount, item.BalanceAfter, item.Kind, item.Description, item.OperatorID, item.ReferenceID, item.CreatedAt)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	if err := tx.Commit(); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	return item, nil
}

func (s *Store) DeductMarketplaceUserBalance(ctx context.Context, userID string, amount float64, description, referenceID string) (shared.MarketplaceBalanceTransaction, error) {
	if strings.TrimSpace(userID) == "" {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("user_id required")
	}
	if amount < 0 {
		amount = -amount
	}
	if amount == 0 {
		return shared.MarketplaceBalanceTransaction{}, nil
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET balance=balance-$2,total_spent=total_spent+$2 WHERE id=$1 AND disabled=false AND balance>=$2`, userID, amount)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return shared.MarketplaceBalanceTransaction{}, fmt.Errorf("insufficient balance")
	}
	var balanceAfter float64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM marketplace_users WHERE id=$1`, userID).Scan(&balanceAfter); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	item := shared.MarketplaceBalanceTransaction{
		ID:           "mktbt-" + randomToken()[:12],
		UserID:       userID,
		Amount:       -amount,
		BalanceAfter: balanceAfter,
		Kind:         "deduct",
		Description:  strings.TrimSpace(description),
		ReferenceID:  strings.TrimSpace(referenceID),
		CreatedAt:    time.Now().UTC(),
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_balance_transactions (id,user_id,amount,balance_after,kind,description,operator_id,reference_id,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		item.ID, item.UserID, item.Amount, item.BalanceAfter, item.Kind, item.Description, item.OperatorID, item.ReferenceID, item.CreatedAt)
	if err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	if err := tx.Commit(); err != nil {
		return shared.MarketplaceBalanceTransaction{}, err
	}
	return item, nil
}

func (s *Store) ListMarketplaceBalanceTransactions(ctx context.Context, userID string, limit int) ([]shared.MarketplaceBalanceTransaction, error) {
	return s.ListMarketplaceBalanceTransactionsPaged(ctx, userID, limit, 0)
}

func (s *Store) ListMarketplaceBalanceTransactionsPaged(ctx context.Context, userID string, limit, offset int) ([]shared.MarketplaceBalanceTransaction, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	q := `SELECT bt.id,bt.user_id,bt.amount,bt.balance_after,bt.kind,bt.description,bt.operator_id,bt.reference_id,bt.created_at,COALESCE(mu.username,'') FROM marketplace_balance_transactions bt LEFT JOIN marketplace_users mu ON bt.user_id=mu.id`
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(userID) != "" {
		rows, err = s.pg.QueryContext(ctx, q+` WHERE bt.user_id=$1 ORDER BY bt.created_at DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	} else {
		rows, err = s.pg.QueryContext(ctx, q+` ORDER BY bt.created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceBalanceTransaction
	for rows.Next() {
		var item shared.MarketplaceBalanceTransaction
		if err := rows.Scan(&item.ID, &item.UserID, &item.Amount, &item.BalanceAfter, &item.Kind, &item.Description, &item.OperatorID, &item.ReferenceID, &item.CreatedAt, &item.Username); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// Models

func marketplaceModelColumns(prefix string) string {
	cols := `id,name,display_name,provider_id,rate_group_id,upstream_model_name,aliases_json,capability_tags_json,input_modalities_json,output_modalities_json,visibility_scope,default_params_json,type,context_length,max_output_tokens,supports_vision,supports_function_call,supports_json_mode,supports_stream,price_per_1k,input_price_per_1k,cache_write_price_per_1k,cache_read_price_per_1k,output_price_per_1k,input_cost_per_1k,cache_write_cost_per_1k,cache_read_cost_per_1k,output_cost_per_1k,billing_unit,unit_price,unit_cost,enabled,created_at,updated_at`
	if strings.TrimSpace(prefix) == "" {
		return cols
	}
	parts := strings.Split(cols, ",")
	for i := range parts {
		parts[i] = prefix + "." + parts[i]
	}
	return strings.Join(parts, ",")
}

func scanMarketplaceModel(row interface{ Scan(dest ...any) error }, m *shared.MarketplaceModel, includeJoined bool) error {
	var ca, ua time.Time
	dest := []any{&m.ID, &m.Name, &m.DisplayName, &m.ProviderID, &m.RateGroupID, &m.UpstreamModelName, &m.AliasesJSON, &m.CapabilityTagsJSON, &m.InputModalitiesJSON, &m.OutputModalitiesJSON, &m.VisibilityScope, &m.DefaultParamsJSON, &m.Type, &m.ContextLength, &m.MaxOutputTokens, &m.SupportsVision, &m.SupportsFunctionCall, &m.SupportsJSONMode, &m.SupportsStream, &m.PricePer1K, &m.InputPricePer1K, &m.CacheWritePricePer1K, &m.CacheReadPricePer1K, &m.OutputPricePer1K, &m.InputCostPer1K, &m.CacheWriteCostPer1K, &m.CacheReadCostPer1K, &m.OutputCostPer1K, &m.BillingUnit, &m.UnitPrice, &m.UnitCost, &m.Enabled, &ca, &ua}
	if includeJoined {
		dest = append(dest, &m.Provider, &m.RateGroup, &m.InputRatio, &m.OutputRatio, &m.CacheRatio)
	}
	if err := row.Scan(dest...); err != nil {
		return err
	}
	json.Unmarshal([]byte(m.AliasesJSON), &m.Aliases)
	json.Unmarshal([]byte(m.CapabilityTagsJSON), &m.CapabilityTags)
	json.Unmarshal([]byte(m.InputModalitiesJSON), &m.InputModalities)
	json.Unmarshal([]byte(m.OutputModalitiesJSON), &m.OutputModalities)
	json.Unmarshal([]byte(m.DefaultParamsJSON), &m.DefaultParams)
	if len(m.InputModalities) == 0 {
		m.InputModalities = []string{"text"}
	}
	if len(m.OutputModalities) == 0 {
		m.OutputModalities = []string{"text"}
	}
	if strings.TrimSpace(m.VisibilityScope) == "" {
		m.VisibilityScope = "public"
	}
	if m.DefaultParams == nil {
		m.DefaultParams = map[string]any{}
	}
	m.CreatedAt = ca.Format(time.RFC3339)
	m.UpdatedAt = ua.Format(time.RFC3339)
	return nil
}

func marketplaceModelInsertColumns() string {
	return `id,name,display_name,provider_id,rate_group_id,upstream_model_name,aliases_json,capability_tags_json,input_modalities_json,output_modalities_json,visibility_scope,default_params_json,type,context_length,max_output_tokens,supports_vision,supports_function_call,supports_json_mode,supports_stream,price_per_1k,input_price_per_1k,cache_write_price_per_1k,cache_read_price_per_1k,output_price_per_1k,input_cost_per_1k,cache_write_cost_per_1k,cache_read_cost_per_1k,output_cost_per_1k,billing_unit,unit_price,unit_cost,enabled,created_at,updated_at`
}

func marketplaceModelInsertValues() string {
	return `$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,NOW(),NOW()`
}

func prepareMarketplaceModelForStore(m shared.MarketplaceModel) shared.MarketplaceModel {
	m.Aliases = normalizeMarketplaceStringList(m.Aliases)
	aliasesJSON, _ := json.Marshal(m.Aliases)
	m.AliasesJSON = string(aliasesJSON)
	m.CapabilityTags = normalizeMarketplaceStringList(m.CapabilityTags)
	tagsJSON, _ := json.Marshal(m.CapabilityTags)
	m.CapabilityTagsJSON = string(tagsJSON)
	m.InputModalities = normalizeMarketplaceStringList(m.InputModalities)
	if len(m.InputModalities) == 0 {
		m.InputModalities = []string{"text"}
	}
	inputJSON, _ := json.Marshal(m.InputModalities)
	m.InputModalitiesJSON = string(inputJSON)
	m.OutputModalities = normalizeMarketplaceStringList(m.OutputModalities)
	if len(m.OutputModalities) == 0 {
		m.OutputModalities = []string{"text"}
	}
	outputJSON, _ := json.Marshal(m.OutputModalities)
	m.OutputModalitiesJSON = string(outputJSON)
	m.VisibilityScope = normalizeMarketplaceStoreVisibility(m.VisibilityScope)
	if m.DefaultParams == nil {
		m.DefaultParams = map[string]any{}
	}
	paramsJSON, _ := json.Marshal(m.DefaultParams)
	m.DefaultParamsJSON = string(paramsJSON)
	m.BillingUnit = normalizeMarketplaceStoreBillingUnit(m.Type, m.BillingUnit)
	return m
}

func validateMarketplaceModelCommercialValues(m shared.MarketplaceModel) error {
	values := []struct {
		name  string
		value float64
	}{
		{name: "基础价格", value: m.PricePer1K},
		{name: "输入价格", value: m.InputPricePer1K},
		{name: "缓存写入价格", value: m.CacheWritePricePer1K},
		{name: "缓存读取价格", value: m.CacheReadPricePer1K},
		{name: "输出价格", value: m.OutputPricePer1K},
		{name: "输入成本", value: m.InputCostPer1K},
		{name: "缓存写入成本", value: m.CacheWriteCostPer1K},
		{name: "缓存读取成本", value: m.CacheReadCostPer1K},
		{name: "输出成本", value: m.OutputCostPer1K},
		{name: "非 token 售价", value: m.UnitPrice},
		{name: "非 token 成本", value: m.UnitCost},
	}
	for _, item := range values {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) {
			return fmt.Errorf("模型%s必须是有效数字", item.name)
		}
		if item.value < 0 {
			return fmt.Errorf("模型%s不能为负", item.name)
		}
	}
	return nil
}

func validateMarketplaceModelBatchCommercialValues(patch shared.MarketplaceModelBatchUpdate) error {
	values := []struct {
		name  string
		value *float64
	}{
		{name: "输入价格", value: patch.InputPricePer1K},
		{name: "缓存写入价格", value: patch.CacheWritePricePer1K},
		{name: "缓存读取价格", value: patch.CacheReadPricePer1K},
		{name: "输出价格", value: patch.OutputPricePer1K},
		{name: "输入成本", value: patch.InputCostPer1K},
		{name: "缓存写入成本", value: patch.CacheWriteCostPer1K},
		{name: "缓存读取成本", value: patch.CacheReadCostPer1K},
		{name: "输出成本", value: patch.OutputCostPer1K},
		{name: "非 token 售价", value: patch.UnitPrice},
		{name: "非 token 成本", value: patch.UnitCost},
	}
	for _, item := range values {
		if item.value == nil {
			continue
		}
		if math.IsNaN(*item.value) || math.IsInf(*item.value, 0) {
			return fmt.Errorf("模型%s必须是有效数字", item.name)
		}
		if *item.value < 0 {
			return fmt.Errorf("模型%s不能为负", item.name)
		}
	}
	return nil
}

func normalizeMarketplaceStoreVisibility(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "private", "owner":
		return "private"
	case "group", "groups", "tenant", "workspace", "project":
		return "group"
	default:
		return "public"
	}
}

func marketplaceModelExecArgs(m shared.MarketplaceModel) []any {
	m = prepareMarketplaceModelForStore(m)
	return []any{m.ID, m.Name, m.DisplayName, m.ProviderID, m.RateGroupID, m.UpstreamModelName, m.AliasesJSON, m.CapabilityTagsJSON, m.InputModalitiesJSON, m.OutputModalitiesJSON, m.VisibilityScope, m.DefaultParamsJSON, m.Type, m.ContextLength, m.MaxOutputTokens, m.SupportsVision, m.SupportsFunctionCall, m.SupportsJSONMode, m.SupportsStream, m.PricePer1K, m.InputPricePer1K, m.CacheWritePricePer1K, m.CacheReadPricePer1K, m.OutputPricePer1K, m.InputCostPer1K, m.CacheWriteCostPer1K, m.CacheReadCostPer1K, m.OutputCostPer1K, m.BillingUnit, m.UnitPrice, m.UnitCost, m.Enabled}
}

func marketplaceAbilityID(groupID, modelName, channelID string) string {
	return "mkta-" + randomToken()[:12]
}

func marketplaceAbilityTagsForModel(m shared.MarketplaceModel) []string {
	tags := append([]string{}, m.CapabilityTags...)
	for _, item := range m.InputModalities {
		tags = append(tags, "input:"+strings.ToLower(strings.TrimSpace(item)))
	}
	for _, item := range m.OutputModalities {
		tags = append(tags, "output:"+strings.ToLower(strings.TrimSpace(item)))
	}
	if strings.TrimSpace(m.Type) != "" {
		tags = append(tags, strings.ToLower(strings.TrimSpace(m.Type)))
	}
	if m.SupportsVision {
		tags = append(tags, "vision")
	}
	if m.SupportsFunctionCall {
		tags = append(tags, "function_call")
	}
	if m.SupportsJSONMode {
		tags = append(tags, "json_mode")
	}
	if m.SupportsStream {
		tags = append(tags, "stream")
	}
	return normalizeMarketplaceStringList(tags)
}

func marketplaceAbilityGroupIDsForModel(ctx context.Context, tx *sql.Tx, m shared.MarketplaceModel) ([]string, error) {
	if strings.TrimSpace(m.VisibilityScope) != "group" {
		return []string{""}, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,model_allowlist_json FROM marketplace_user_groups WHERE enabled=true`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []string{}
	for rows.Next() {
		var id, allowJSON string
		if err := rows.Scan(&id, &allowJSON); err != nil {
			return nil, err
		}
		var allow []string
		_ = json.Unmarshal([]byte(allowJSON), &allow)
		if len(allow) == 0 || stringListContainsFold(allow, m.Name) || stringListContainsFold(allow, m.DisplayName) || stringListContainsFold(allow, m.UpstreamModelName) {
			groups = append(groups, id)
		}
	}
	return groups, rows.Err()
}

func stringListContainsFold(values []string, needle string) bool {
	needle = strings.TrimSpace(needle)
	if needle == "" {
		return false
	}
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), needle) {
			return true
		}
	}
	return false
}

func (s *Store) SyncMarketplaceAbilities(ctx context.Context) error {
	if s == nil || s.pg == nil {
		return nil
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func syncMarketplaceAbilitiesTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_abilities`); err != nil {
		return err
	}
	// #nosec G202 -- marketplaceModelColumns returns a fixed internal column list; no user input is concatenated.
	rows, err := tx.QueryContext(ctx, `SELECT `+marketplaceModelColumns("m")+`,c.id,c.provider_type,c.priority,c.weight,c.enabled,c.models_json,c.model_mapping_json FROM marketplace_models m JOIN marketplace_channels c ON c.enabled=true WHERE m.enabled=true`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m shared.MarketplaceModel
		var chID, providerType, modelsJSON, mappingJSON string
		var priority, weight int
		var channelEnabled bool
		if err := scanMarketplaceModelAndChannelAbility(rows, &m, &chID, &providerType, &priority, &weight, &channelEnabled, &modelsJSON, &mappingJSON); err != nil {
			return err
		}
		if !marketplaceChannelServesStoreModel(modelsJSON, mappingJSON, m) {
			continue
		}
		groups, err := marketplaceAbilityGroupIDsForModel(ctx, tx, m)
		if err != nil {
			return err
		}
		tags, _ := json.Marshal(marketplaceAbilityTagsForModel(m))
		for _, groupID := range groups {
			_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_abilities (id,group_id,model_name,channel_id,provider_type,tags_json,priority,weight,enabled,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW()) ON CONFLICT (group_id,model_name,channel_id) DO UPDATE SET provider_type=EXCLUDED.provider_type,tags_json=EXCLUDED.tags_json,priority=EXCLUDED.priority,weight=EXCLUDED.weight,enabled=EXCLUDED.enabled,updated_at=NOW()`, marketplaceAbilityID(groupID, m.Name, chID), groupID, m.Name, chID, providerType, string(tags), priority, weight, channelEnabled && m.Enabled)
			if err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func scanMarketplaceModelAndChannelAbility(row interface{ Scan(dest ...any) error }, m *shared.MarketplaceModel, channelID *string, providerType *string, priority *int, weight *int, channelEnabled *bool, modelsJSON *string, mappingJSON *string) error {
	var ca, ua time.Time
	dest := []any{&m.ID, &m.Name, &m.DisplayName, &m.ProviderID, &m.RateGroupID, &m.UpstreamModelName, &m.AliasesJSON, &m.CapabilityTagsJSON, &m.InputModalitiesJSON, &m.OutputModalitiesJSON, &m.VisibilityScope, &m.DefaultParamsJSON, &m.Type, &m.ContextLength, &m.MaxOutputTokens, &m.SupportsVision, &m.SupportsFunctionCall, &m.SupportsJSONMode, &m.SupportsStream, &m.PricePer1K, &m.InputPricePer1K, &m.CacheWritePricePer1K, &m.CacheReadPricePer1K, &m.OutputPricePer1K, &m.InputCostPer1K, &m.CacheWriteCostPer1K, &m.CacheReadCostPer1K, &m.OutputCostPer1K, &m.BillingUnit, &m.UnitPrice, &m.UnitCost, &m.Enabled, &ca, &ua, channelID, providerType, priority, weight, channelEnabled, modelsJSON, mappingJSON}
	if err := row.Scan(dest...); err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(m.AliasesJSON), &m.Aliases)
	_ = json.Unmarshal([]byte(m.CapabilityTagsJSON), &m.CapabilityTags)
	_ = json.Unmarshal([]byte(m.InputModalitiesJSON), &m.InputModalities)
	_ = json.Unmarshal([]byte(m.OutputModalitiesJSON), &m.OutputModalities)
	_ = json.Unmarshal([]byte(m.DefaultParamsJSON), &m.DefaultParams)
	return nil
}

func marketplaceChannelServesStoreModel(modelsJSON, mappingJSON string, m shared.MarketplaceModel) bool {
	var models []string
	_ = json.Unmarshal([]byte(modelsJSON), &models)
	models = normalizeMarketplaceStringList(models)
	if len(models) == 0 {
		return false
	}
	var mapping map[string]string
	_ = json.Unmarshal([]byte(mappingJSON), &mapping)
	candidates := []string{m.Name, m.DisplayName, m.UpstreamModelName}
	candidates = append(candidates, m.Aliases...)
	for _, candidate := range candidates {
		if stringListContainsFold(models, candidate) {
			return true
		}
		if mapped, ok := resolveMarketplaceStoreModelMappingChain(candidate, mapping); ok && stringListContainsFold(models, mapped) {
			return true
		}
		for _, value := range mapping {
			if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(candidate)) {
				return true
			}
		}
	}
	return false
}

func marketplaceModelReferenceNames(m shared.MarketplaceModel) []string {
	names := []string{m.Name, m.DisplayName, m.UpstreamModelName}
	names = append(names, m.Aliases...)
	return normalizeMarketplaceStringList(names)
}

func marketplaceCleanStringAllowlist(values []string, removed []string) []string {
	values = normalizeMarketplaceStringList(values)
	removed = normalizeMarketplaceStringList(removed)
	if len(values) == 0 || len(removed) == 0 {
		return values
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if stringListContainsFold(removed, value) {
			continue
		}
		out = append(out, value)
	}
	return out
}

func marketplaceCleanStringAllowlistJSON(raw string, removed []string) (string, bool) {
	var values []string
	_ = json.Unmarshal([]byte(raw), &values)
	values = normalizeMarketplaceStringList(values)
	cleaned := marketplaceCleanStringAllowlist(values, removed)
	if len(cleaned) == len(values) {
		return raw, false
	}
	data, _ := json.Marshal(cleaned)
	return string(data), true
}

func marketplaceChannelsServeStoreModel(channels []shared.MarketplaceChannel, m shared.MarketplaceModel) bool {
	for _, ch := range channels {
		if marketplaceChannelServesStoreModel(ch.ModelsJSON, ch.ModelMappingJSON, m) {
			return true
		}
	}
	return false
}

func marketplaceOrphanedModelsAfterChannelDelete(models []shared.MarketplaceModel, deleted shared.MarketplaceChannel, remaining []shared.MarketplaceChannel) []shared.MarketplaceModel {
	out := []shared.MarketplaceModel{}
	for _, model := range models {
		if !marketplaceChannelServesStoreModel(deleted.ModelsJSON, deleted.ModelMappingJSON, model) {
			continue
		}
		if marketplaceChannelsServeStoreModel(remaining, model) {
			continue
		}
		out = append(out, model)
	}
	return out
}

func marketplaceOrphanedModelsAfterChannelUpdate(models []shared.MarketplaceModel, before shared.MarketplaceChannel, after shared.MarketplaceChannel, remaining []shared.MarketplaceChannel) []shared.MarketplaceModel {
	out := []shared.MarketplaceModel{}
	for _, model := range models {
		if !marketplaceChannelServesStoreModel(before.ModelsJSON, before.ModelMappingJSON, model) {
			continue
		}
		if marketplaceChannelServesStoreModel(after.ModelsJSON, after.ModelMappingJSON, model) {
			continue
		}
		if marketplaceChannelsServeStoreModel(remaining, model) {
			continue
		}
		out = append(out, model)
	}
	return out
}

func marketplaceRepairableOrphanModels(models []shared.MarketplaceModel, channels []shared.MarketplaceChannel) []shared.MarketplaceModel {
	out := []shared.MarketplaceModel{}
	for _, model := range models {
		if strings.TrimSpace(model.ProviderID) != "" {
			continue
		}
		if !stringListContainsFold(model.CapabilityTags, "api") {
			continue
		}
		if marketplaceChannelsServeStoreModel(channels, model) {
			continue
		}
		out = append(out, model)
	}
	return out
}

func resolveMarketplaceStoreModelMappingChain(model string, mapping map[string]string) (string, bool) {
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

func (s *Store) ListMarketplaceModels(ctx context.Context) ([]shared.MarketplaceModel, error) {
	// #nosec G202 -- marketplaceModelColumns returns a fixed internal column list; no user input is concatenated.
	rows, err := s.pg.QueryContext(ctx, `SELECT `+marketplaceModelColumns("m")+`,COALESCE(p.name,''),COALESCE(rg.name,''),COALESCE(rg.input_ratio,1.0),COALESCE(rg.output_ratio,1.0),COALESCE(rg.cache_ratio,0.5) FROM marketplace_models m LEFT JOIN marketplace_providers p ON m.provider_id=p.id LEFT JOIN marketplace_rate_groups rg ON m.rate_group_id=rg.id ORDER BY m.enabled DESC,m.display_name,m.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceModel
	for rows.Next() {
		var m shared.MarketplaceModel
		if err := scanMarketplaceModel(rows, &m, true); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) CreateMarketplaceModel(ctx context.Context, m shared.MarketplaceModel) (shared.MarketplaceModel, error) {
	m.ID = "mktm-" + randomToken()[:12]
	m = prepareMarketplaceModelForStore(m)
	if err := validateMarketplaceModelCommercialValues(m); err != nil {
		return m, err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return m, err
	}
	if err := ensureMarketplaceModelNameAvailable(ctx, tx, m.Name, m.ID); err != nil {
		return m, err
	}
	// #nosec G202 -- insert columns/placeholders are fixed internal helper strings; values are parameterized.
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_models (`+marketplaceModelInsertColumns()+`) VALUES (`+marketplaceModelInsertValues()+`)`, marketplaceModelExecArgs(m)...)
	if err != nil {
		return m, err
	}
	if err := tx.Commit(); err != nil {
		return m, err
	}
	_ = s.SyncMarketplaceAbilities(ctx)
	return m, nil
}

func (s *Store) UpsertMarketplaceModels(ctx context.Context, models []shared.MarketplaceModel) ([]shared.MarketplaceModel, error) {
	out := make([]shared.MarketplaceModel, 0, len(models))
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return out, err
	}
	seenNames := map[string]struct{}{}
	for _, m := range models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			continue
		}
		nameKey := strings.ToLower(m.Name)
		if _, ok := seenNames[nameKey]; ok {
			continue
		}
		seenNames[nameKey] = struct{}{}
		if m.ID == "" {
			m.ID = "mktm-" + randomToken()[:12]
		}
		if m.DisplayName == "" {
			m.DisplayName = m.Name
		}
		if m.Type == "" {
			m.Type = "LLM"
		}
		m = prepareMarketplaceModelForStore(m)
		if err := validateMarketplaceModelCommercialValues(m); err != nil {
			return out, err
		}
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE name=$1 ORDER BY created_at ASC LIMIT 1`, m.Name).Scan(&existingID)
		if err == sql.ErrNoRows {
			// #nosec G202 -- insert columns/placeholders are fixed internal helper strings; values are parameterized.
			_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_models (`+marketplaceModelInsertColumns()+`) VALUES (`+marketplaceModelInsertValues()+`)`, marketplaceModelExecArgs(m)...)
		} else if err == nil {
			existing := shared.MarketplaceModel{}
			if scanErr := scanMarketplaceModel(tx.QueryRowContext(ctx, `SELECT `+marketplaceModelColumns("")+` FROM marketplace_models WHERE id=$1`, existingID), &existing, false); scanErr != nil {
				return out, scanErr
			}
			m = mergeMarketplaceImportedModel(existing, m)
			m.ID = existingID
			if err := validateMarketplaceModelCommercialValues(m); err != nil {
				return out, err
			}
			res, execErr := tx.ExecContext(ctx, `UPDATE marketplace_models SET display_name=$2,provider_id=$3,rate_group_id=$4,upstream_model_name=$5,aliases_json=$6,capability_tags_json=$7,input_modalities_json=$8,output_modalities_json=$9,visibility_scope=$10,default_params_json=$11,type=$12,context_length=$13,max_output_tokens=$14,supports_vision=$15,supports_function_call=$16,supports_json_mode=$17,supports_stream=$18,price_per_1k=$19,input_price_per_1k=$20,cache_write_price_per_1k=$21,cache_read_price_per_1k=$22,output_price_per_1k=$23,input_cost_per_1k=$24,cache_write_cost_per_1k=$25,cache_read_cost_per_1k=$26,output_cost_per_1k=$27,billing_unit=$28,unit_price=$29,unit_cost=$30,enabled=$31,updated_at=NOW() WHERE id=$1`,
				existingID, m.DisplayName, m.ProviderID, m.RateGroupID, m.UpstreamModelName, m.AliasesJSON, m.CapabilityTagsJSON, m.InputModalitiesJSON, m.OutputModalitiesJSON, m.VisibilityScope, m.DefaultParamsJSON, m.Type, m.ContextLength, m.MaxOutputTokens, m.SupportsVision, m.SupportsFunctionCall, m.SupportsJSONMode, m.SupportsStream, m.PricePer1K, m.InputPricePer1K, m.CacheWritePricePer1K, m.CacheReadPricePer1K, m.OutputPricePer1K, m.InputCostPer1K, m.CacheWriteCostPer1K, m.CacheReadCostPer1K, m.OutputCostPer1K, m.BillingUnit, m.UnitPrice, m.UnitCost, m.Enabled)
			err = execErr
			if err == nil {
				err = ensureMarketplaceRowsAffected(res)
			}
		}
		if err != nil {
			return out, err
		}
		out = append(out, m)
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func mergeMarketplaceImportedModel(existing, incoming shared.MarketplaceModel) shared.MarketplaceModel {
	incoming.ID = existing.ID
	hasCommercialConfig := existing.PricePer1K != 0 || existing.InputPricePer1K != 0 || existing.CacheWritePricePer1K != 0 || existing.CacheReadPricePer1K != 0 || existing.OutputPricePer1K != 0 || existing.InputCostPer1K != 0 || existing.CacheWriteCostPer1K != 0 || existing.CacheReadCostPer1K != 0 || existing.OutputCostPer1K != 0 || existing.UnitPrice != 0 || existing.UnitCost != 0
	if strings.TrimSpace(existing.DisplayName) != "" {
		incoming.DisplayName = existing.DisplayName
	}
	if strings.TrimSpace(existing.ProviderID) != "" {
		incoming.ProviderID = existing.ProviderID
	}
	if strings.TrimSpace(existing.RateGroupID) != "" {
		incoming.RateGroupID = existing.RateGroupID
	}
	if strings.TrimSpace(existing.UpstreamModelName) != "" {
		incoming.UpstreamModelName = existing.UpstreamModelName
	}
	if len(existing.Aliases) > 0 {
		incoming.Aliases = existing.Aliases
	}
	if len(existing.InputModalities) > 0 {
		incoming.InputModalities = existing.InputModalities
	}
	if len(existing.OutputModalities) > 0 {
		incoming.OutputModalities = existing.OutputModalities
	}
	if len(existing.DefaultParams) > 0 {
		incoming.DefaultParams = existing.DefaultParams
	}
	if hasCommercialConfig && strings.TrimSpace(existing.VisibilityScope) != "" {
		incoming.VisibilityScope = existing.VisibilityScope
	}
	if existing.PricePer1K != 0 {
		incoming.PricePer1K = existing.PricePer1K
	}
	if existing.InputPricePer1K != 0 {
		incoming.InputPricePer1K = existing.InputPricePer1K
	}
	if existing.CacheWritePricePer1K != 0 {
		incoming.CacheWritePricePer1K = existing.CacheWritePricePer1K
	}
	if existing.CacheReadPricePer1K != 0 {
		incoming.CacheReadPricePer1K = existing.CacheReadPricePer1K
	}
	if existing.OutputPricePer1K != 0 {
		incoming.OutputPricePer1K = existing.OutputPricePer1K
	}
	if existing.InputCostPer1K != 0 {
		incoming.InputCostPer1K = existing.InputCostPer1K
	}
	if existing.CacheWriteCostPer1K != 0 {
		incoming.CacheWriteCostPer1K = existing.CacheWriteCostPer1K
	}
	if existing.CacheReadCostPer1K != 0 {
		incoming.CacheReadCostPer1K = existing.CacheReadCostPer1K
	}
	if existing.OutputCostPer1K != 0 {
		incoming.OutputCostPer1K = existing.OutputCostPer1K
	}
	if strings.TrimSpace(existing.BillingUnit) != "" && hasCommercialConfig {
		incoming.BillingUnit = existing.BillingUnit
	}
	if existing.UnitPrice != 0 {
		incoming.UnitPrice = existing.UnitPrice
	}
	if existing.UnitCost != 0 {
		incoming.UnitCost = existing.UnitCost
	}
	incoming.Enabled = existing.Enabled
	return prepareMarketplaceModelForStore(incoming)
}

func (s *Store) CreateMissingMarketplaceModels(ctx context.Context, models []shared.MarketplaceModel) ([]shared.MarketplaceModel, error) {
	out := make([]shared.MarketplaceModel, 0, len(models))
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return out, err
	}
	seenNames := map[string]struct{}{}
	for _, m := range models {
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			continue
		}
		nameKey := strings.ToLower(m.Name)
		if _, ok := seenNames[nameKey]; ok {
			continue
		}
		seenNames[nameKey] = struct{}{}
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE name=$1 ORDER BY created_at ASC LIMIT 1`, m.Name).Scan(&existingID)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return out, err
		}
		if m.ID == "" {
			m.ID = "mktm-" + randomToken()[:12]
		}
		if m.DisplayName == "" {
			m.DisplayName = m.Name
		}
		if m.UpstreamModelName == "" {
			m.UpstreamModelName = m.Name
		}
		if m.Type == "" {
			m.Type = "LLM"
		}
		m.Enabled = true
		m = prepareMarketplaceModelForStore(m)
		if err := validateMarketplaceModelCommercialValues(m); err != nil {
			return out, err
		}
		// #nosec G202 -- insert columns/placeholders are fixed internal helper strings; values are parameterized.
		if _, err := tx.ExecContext(ctx, `INSERT INTO marketplace_models (`+marketplaceModelInsertColumns()+`) VALUES (`+marketplaceModelInsertValues()+`)`, marketplaceModelExecArgs(m)...); err != nil {
			return out, err
		}
		out = append(out, m)
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (s *Store) DeleteMarketplaceModel(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("model id required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var model shared.MarketplaceModel
	if err := scanMarketplaceModel(tx.QueryRowContext(ctx, `SELECT `+marketplaceModelColumns("")+` FROM marketplace_models WHERE id=$1`, id), &model, false); err != nil {
		return err
	}
	removedRefs := marketplaceModelReferenceNames(model)
	if err := cleanupMarketplaceModelReferencesTx(ctx, tx, []shared.MarketplaceModel{model}, removedRefs); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_models WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetMarketplaceModelByName(ctx context.Context, name string) (shared.MarketplaceModel, error) {
	var m shared.MarketplaceModel
	err := scanMarketplaceModel(s.pg.QueryRowContext(ctx, `SELECT `+marketplaceModelColumns("")+` FROM marketplace_models WHERE name=$1 AND enabled=true`, name), &m, false)
	return m, err
}

// Keys
func scanMarketplaceKey(rows interface{ Scan(dest ...any) error }, k *shared.MarketplaceKey) error {
	var lastUsed, expiresAt sql.NullTime
	if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyValue, &k.ModelAllowlistJSON, &k.IPAllowlistJSON, &k.TokenQuota, &k.TokenUsed, &k.MoneyQuota, &k.MoneyUsed, &k.RateLimitPerMin, &k.TPM, &k.Enabled, &expiresAt, &lastUsed, &k.LastUsedIP, &k.CreatedAt); err != nil {
		return err
	}
	if expiresAt.Valid {
		k.ExpiresAt = expiresAt.Time
	}
	if lastUsed.Valid {
		k.LastUsedAt = lastUsed.Time
	}
	if k.ModelAllowlistJSON != "" {
		json.Unmarshal([]byte(k.ModelAllowlistJSON), &k.ModelAllowlist)
	}
	if k.IPAllowlistJSON != "" {
		json.Unmarshal([]byte(k.IPAllowlistJSON), &k.IPAllowlist)
	}
	return nil
}

func marketplaceKeyColumns() string {
	return `id,user_id,name,key_value,model_allowlist_json,ip_allowlist_json,token_quota,token_used,money_quota,money_used,rate_limit_per_min,tokens_per_min,enabled,expires_at,last_used_at,last_used_ip,created_at`
}

func (s *Store) ListMarketplaceKeys(ctx context.Context, userID string) ([]shared.MarketplaceKey, error) {
	cols := marketplaceKeyColumns()
	var rows *sql.Rows
	var err error
	if userID != "" {
		// #nosec G202 -- cols is marketplaceKeyColumns(), a fixed internal column list; userID is parameterized.
		rows, err = s.pg.QueryContext(ctx, `SELECT `+cols+` FROM marketplace_keys WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	} else {
		// #nosec G202 -- cols is marketplaceKeyColumns(), a fixed internal column list; no user input is concatenated.
		rows, err = s.pg.QueryContext(ctx, `SELECT `+cols+` FROM marketplace_keys ORDER BY created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceKey
	for rows.Next() {
		var k shared.MarketplaceKey
		if err := scanMarketplaceKey(rows, &k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceKey(ctx context.Context, id, userID string) (shared.MarketplaceKey, error) {
	cols := marketplaceKeyColumns()
	var k shared.MarketplaceKey
	if strings.TrimSpace(userID) != "" {
		err := scanMarketplaceKey(s.pg.QueryRowContext(ctx, `SELECT `+cols+` FROM marketplace_keys WHERE id=$1 AND user_id=$2`, id, userID), &k)
		return k, err
	}
	err := scanMarketplaceKey(s.pg.QueryRowContext(ctx, `SELECT `+cols+` FROM marketplace_keys WHERE id=$1`, id), &k)
	return k, err
}

func (s *Store) CreateMarketplaceKey(ctx context.Context, userID, name string) (shared.MarketplaceKey, error) {
	req := shared.MarketplaceKey{Name: name}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceKey{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return shared.MarketplaceKey{}, err
	}
	k, err := createMarketplaceKeyTx(ctx, tx, userID, req)
	if err != nil {
		return k, err
	}
	return k, tx.Commit()
}

func (s *Store) CreateMarketplaceKeyWithOptions(ctx context.Context, userID string, req shared.MarketplaceKey) (shared.MarketplaceKey, error) {
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return shared.MarketplaceKey{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return shared.MarketplaceKey{}, err
	}
	k, err := createMarketplaceKeyTx(ctx, tx, userID, req)
	if err != nil {
		return k, err
	}
	return k, tx.Commit()
}

func createMarketplaceKeyTx(ctx context.Context, tx *sql.Tx, userID string, req shared.MarketplaceKey) (shared.MarketplaceKey, error) {
	userID = strings.TrimSpace(userID)
	req.Name = strings.TrimSpace(req.Name)
	if userID == "" {
		return shared.MarketplaceKey{}, fmt.Errorf("user id required")
	}
	if req.Name == "" {
		return shared.MarketplaceKey{}, fmt.Errorf("密钥名称不能为空")
	}
	if err := validateMarketplaceKeyLimits(req); err != nil {
		return shared.MarketplaceKey{}, err
	}
	if err := ensureMarketplaceActiveUserTx(ctx, tx, userID); err != nil {
		return shared.MarketplaceKey{}, err
	}
	if err := ensureMarketplaceKeyNameAvailable(ctx, tx, userID, req.Name, ""); err != nil {
		return shared.MarketplaceKey{}, err
	}
	modelAllowlist, modelAllowlistJSON, err := marketplaceStringListJSONFromPayload(req.ModelAllowlist, req.ModelAllowlistJSON, "模型权限")
	if err != nil {
		return shared.MarketplaceKey{}, err
	}
	ipAllowlist, ipAllowlistJSON, err := marketplaceStringListJSONFromPayload(req.IPAllowlist, req.IPAllowlistJSON, "IP 白名单")
	if err != nil {
		return shared.MarketplaceKey{}, err
	}
	k := shared.MarketplaceKey{
		ID:                 "mktk-" + randomToken()[:12],
		UserID:             userID,
		Name:               req.Name,
		KeyValue:           "cqyd-mkt-" + randomToken(),
		ModelAllowlistJSON: modelAllowlistJSON,
		ModelAllowlist:     modelAllowlist,
		IPAllowlistJSON:    ipAllowlistJSON,
		IPAllowlist:        ipAllowlist,
		TokenQuota:         req.TokenQuota,
		TokenUsed:          0,
		MoneyQuota:         req.MoneyQuota,
		MoneyUsed:          0,
		RateLimitPerMin:    req.RateLimitPerMin,
		TPM:                req.TPM,
		ExpiresAt:          req.ExpiresAt,
		Enabled:            true,
		CreatedAt:          time.Now().UTC(),
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_keys (id,user_id,name,key_value,model_allowlist_json,ip_allowlist_json,token_quota,token_used,money_quota,money_used,rate_limit_per_min,tokens_per_min,enabled,expires_at,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		k.ID, k.UserID, k.Name, k.KeyValue, k.ModelAllowlistJSON, k.IPAllowlistJSON, k.TokenQuota, k.TokenUsed, k.MoneyQuota, k.MoneyUsed, k.RateLimitPerMin, k.TPM, k.Enabled, nullableTime(k.ExpiresAt), k.CreatedAt)
	if err != nil {
		return k, err
	}
	return k, nil
}

func (s *Store) DeleteMarketplaceKey(ctx context.Context, id, userID string) error {
	id = strings.TrimSpace(id)
	userID = strings.TrimSpace(userID)
	if id == "" {
		return fmt.Errorf("key id required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if userID == "" {
		res, err = tx.ExecContext(ctx, `DELETE FROM marketplace_keys WHERE id=$1`, id)
	} else {
		res, err = tx.ExecContext(ctx, `DELETE FROM marketplace_keys WHERE id=$1 AND user_id=$2`, id, userID)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_rate_windows WHERE scope=$1`, MarketplaceRateWindowScope("key", id)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetMarketplaceKeyByValue(ctx context.Context, keyValue string) (shared.MarketplaceKey, error) {
	var k shared.MarketplaceKey
	var expiresAt, lastUsed sql.NullTime
	err := s.pg.QueryRowContext(ctx, `SELECT `+marketplaceKeyColumns()+` FROM marketplace_keys WHERE key_value=$1 AND enabled=true`, keyValue).
		Scan(&k.ID, &k.UserID, &k.Name, &k.KeyValue, &k.ModelAllowlistJSON, &k.IPAllowlistJSON, &k.TokenQuota, &k.TokenUsed, &k.MoneyQuota, &k.MoneyUsed, &k.RateLimitPerMin, &k.TPM, &k.Enabled, &expiresAt, &lastUsed, &k.LastUsedIP, &k.CreatedAt)
	if err != nil {
		return k, err
	}
	if expiresAt.Valid {
		k.ExpiresAt = expiresAt.Time
	}
	if lastUsed.Valid {
		k.LastUsedAt = lastUsed.Time
	}
	if k.ModelAllowlistJSON != "" {
		json.Unmarshal([]byte(k.ModelAllowlistJSON), &k.ModelAllowlist)
	}
	if k.IPAllowlistJSON != "" {
		json.Unmarshal([]byte(k.IPAllowlistJSON), &k.IPAllowlist)
	}
	return k, nil
}

// Usage
func (s *Store) CreateMarketplaceRequestLog(ctx context.Context, item shared.MarketplaceRequestLog) error {
	if strings.TrimSpace(item.ID) == "" {
		item.ID = "mktr-" + randomToken()[:12]
	}
	if strings.TrimSpace(item.Phase) == "" {
		item.Phase = "final"
	}
	if strings.TrimSpace(item.BillingDetailJSON) == "" {
		item.BillingDetailJSON = "{}"
	}
	_, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_request_logs (id,request_id,upstream_request_id,user_id,key_id,model,channel_id,provider_id,provider_name,channel_name,user_group_id,user_group_name,client_ip,stream,retry_count,phase,attempt_index,route_reason,upstream_status_code,api_key_index,precharge_status,settlement_status,status_code,elapsed_ms,first_token_ms,request_path,reasoning_effort,billing_detail_json,error_type,error_message,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,NOW())`,
		item.ID, item.RequestID, item.UpstreamRequestID, item.UserID, item.KeyID, item.Model, item.ChannelID, item.ProviderID, item.ProviderName, item.ChannelName, item.UserGroupID, item.UserGroupName, item.ClientIP, item.Stream, item.RetryCount, item.Phase, item.AttemptIndex, item.RouteReason, item.UpstreamStatusCode, item.APIKeyIndex, item.PrechargeStatus, item.SettlementStatus, item.StatusCode, item.ElapsedMs, item.FirstTokenMs, item.RequestPath, item.ReasoningEffort, item.BillingDetailJSON, item.ErrorType, item.ErrorMessage)
	return err
}

func (s *Store) ListMarketplaceRequestLogs(ctx context.Context, filter shared.MarketplaceRequestLogFilter) ([]shared.MarketplaceRequestLog, error) {
	limit := filter.Limit
	offset := filter.Offset
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	conds := []string{"1=1"}
	args := []any{}
	if strings.TrimSpace(filter.UserID) != "" {
		args = append(args, strings.TrimSpace(filter.UserID))
		conds = append(conds, fmt.Sprintf("l.user_id=$%d", len(args)))
	}
	if strings.TrimSpace(filter.KeyID) != "" {
		args = append(args, strings.TrimSpace(filter.KeyID))
		conds = append(conds, fmt.Sprintf("l.key_id=$%d", len(args)))
	}
	if strings.TrimSpace(filter.Model) != "" {
		args = append(args, strings.TrimSpace(filter.Model))
		conds = append(conds, fmt.Sprintf("l.model=$%d", len(args)))
	}
	if strings.TrimSpace(filter.ChannelID) != "" {
		args = append(args, strings.TrimSpace(filter.ChannelID))
		conds = append(conds, fmt.Sprintf("l.channel_id=$%d", len(args)))
	}
	if filter.StatusCode > 0 {
		args = append(args, filter.StatusCode)
		conds = append(conds, fmt.Sprintf("l.status_code=$%d", len(args)))
	}
	if strings.TrimSpace(filter.RequestID) != "" {
		args = append(args, "%"+strings.TrimSpace(filter.RequestID)+"%")
		conds = append(conds, fmt.Sprintf("(l.request_id ILIKE $%d OR l.upstream_request_id ILIKE $%d)", len(args), len(args)))
	}
	if strings.TrimSpace(filter.ErrorType) != "" {
		args = append(args, strings.TrimSpace(filter.ErrorType))
		conds = append(conds, fmt.Sprintf("l.error_type=$%d", len(args)))
	}
	if filter.Stream != nil {
		args = append(args, *filter.Stream)
		conds = append(conds, fmt.Sprintf("l.stream=$%d", len(args)))
	}
	if !filter.CreatedFrom.IsZero() {
		args = append(args, filter.CreatedFrom)
		conds = append(conds, fmt.Sprintf("l.created_at >= $%d", len(args)))
	}
	if !filter.CreatedTo.IsZero() {
		args = append(args, filter.CreatedTo)
		conds = append(conds, fmt.Sprintf("l.created_at <= $%d", len(args)))
	}
	args = append(args, limit, offset)
	// #nosec G202 -- conds is assembled only from fixed predicate strings; all request values are parameterized in args.
	q := `SELECT l.id,l.request_id,COALESCE(l.upstream_request_id,''),l.user_id,COALESCE(u.username,''),l.key_id,l.model,l.channel_id,l.provider_id,COALESCE(l.provider_name,''),COALESCE(l.channel_name,''),COALESCE(l.user_group_id,''),COALESCE(l.user_group_name,''),COALESCE(l.client_ip,''),COALESCE(l.stream,FALSE),COALESCE(l.retry_count,0),COALESCE(l.phase,'final'),COALESCE(l.attempt_index,0),COALESCE(l.route_reason,''),COALESCE(l.upstream_status_code,0),COALESCE(l.api_key_index,-1),COALESCE(l.precharge_status,''),COALESCE(l.settlement_status,''),l.status_code,l.elapsed_ms,COALESCE(l.first_token_ms,0),COALESCE(l.request_path,''),COALESCE(l.reasoning_effort,''),COALESCE(l.billing_detail_json,'{}'),COALESCE(l.error_type,''),l.error_message,l.created_at FROM marketplace_request_logs l LEFT JOIN marketplace_users u ON l.user_id=u.id WHERE ` + strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY l.created_at DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args))
	rows, err := s.pg.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []shared.MarketplaceRequestLog{}
	for rows.Next() {
		var item shared.MarketplaceRequestLog
		if err := rows.Scan(&item.ID, &item.RequestID, &item.UpstreamRequestID, &item.UserID, &item.Username, &item.KeyID, &item.Model, &item.ChannelID, &item.ProviderID, &item.ProviderName, &item.ChannelName, &item.UserGroupID, &item.UserGroupName, &item.ClientIP, &item.Stream, &item.RetryCount, &item.Phase, &item.AttemptIndex, &item.RouteReason, &item.UpstreamStatusCode, &item.APIKeyIndex, &item.PrechargeStatus, &item.SettlementStatus, &item.StatusCode, &item.ElapsedMs, &item.FirstTokenMs, &item.RequestPath, &item.ReasoningEffort, &item.BillingDetailJSON, &item.ErrorType, &item.ErrorMessage, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) CountMarketplaceRequestLogsSince(ctx context.Context, userID, keyID string, statusMin int, since time.Time) (int, error) {
	conds := []string{"created_at >= $1", "COALESCE(phase,'final')='final'"}
	args := []any{since}
	if strings.TrimSpace(userID) != "" {
		args = append(args, strings.TrimSpace(userID))
		conds = append(conds, fmt.Sprintf("user_id=$%d", len(args)))
	}
	if strings.TrimSpace(keyID) != "" {
		args = append(args, strings.TrimSpace(keyID))
		conds = append(conds, fmt.Sprintf("key_id=$%d", len(args)))
	}
	if statusMin > 0 {
		args = append(args, statusMin)
		conds = append(conds, fmt.Sprintf("status_code >= $%d", len(args)))
	}
	var count int
	err := s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_request_logs WHERE `+strings.Join(conds, " AND "), args...).Scan(&count)
	return count, err
}

func (s *Store) ListMarketplaceUsage(ctx context.Context, userID string) ([]shared.MarketplaceUsage, error) {
	return s.ListMarketplaceUsagePaged(ctx, userID, 200, 0)
}

func (s *Store) ListMarketplaceUsagePaged(ctx context.Context, userID string, limit, offset int) ([]shared.MarketplaceUsage, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	q := `SELECT u.id,u.user_id,u.key_id,COALESCE(mk.name,''),u.model,u.provider_id,u.channel_id,u.prompt_tokens,u.completion_tokens,u.total_tokens,u.billing_unit,u.billable_units,u.unit_cost,u.unit_revenue,u.cached_tokens,u.cache_write_tokens,u.input_cost,u.output_cost,u.total_cost,u.input_revenue,u.output_revenue,u.total_revenue,u.profit,u.is_cached,u.created_at,COALESCE(mu.username,'') FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id LEFT JOIN marketplace_keys mk ON u.key_id=mk.id`
	var rows *sql.Rows
	var err error
	if userID != "" {
		rows, err = s.pg.QueryContext(ctx, q+` WHERE u.user_id=$1 ORDER BY u.created_at DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	} else {
		rows, err = s.pg.QueryContext(ctx, q+` ORDER BY u.created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceUsage
	for rows.Next() {
		var u shared.MarketplaceUsage
		var ca time.Time
		if err := rows.Scan(&u.ID, &u.UserID, &u.KeyID, &u.KeyName, &u.Model, &u.ProviderID, &u.ChannelID, &u.PromptTokens, &u.CompletionTokens, &u.TotalTokens, &u.BillingUnit, &u.BillableUnits, &u.UnitCost, &u.UnitRevenue, &u.CachedTokens, &u.CacheWriteTokens, &u.InputCost, &u.OutputCost, &u.TotalCost, &u.InputRevenue, &u.OutputRevenue, &u.TotalRevenue, &u.Profit, &u.IsCached, &ca, &u.Username); err != nil {
			return nil, err
		}
		u.CreatedAt = ca
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) CreateMarketplaceUsage(ctx context.Context, u shared.MarketplaceUsage) error {
	_, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_usage (id,user_id,key_id,model,provider_id,channel_id,prompt_tokens,completion_tokens,total_tokens,billing_unit,billable_units,unit_cost,unit_revenue,cached_tokens,cache_write_tokens,input_cost,output_cost,total_cost,input_revenue,output_revenue,total_revenue,profit,is_cached,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,NOW())`,
		"mktu-"+randomToken()[:12], u.UserID, u.KeyID, u.Model, u.ProviderID, u.ChannelID, u.PromptTokens, u.CompletionTokens, u.TotalTokens, normalizeMarketplaceStoreBillingUnit("", u.BillingUnit), u.BillableUnits, u.UnitCost, u.UnitRevenue, u.CachedTokens, u.CacheWriteTokens, u.InputCost, u.OutputCost, u.TotalCost, u.InputRevenue, u.OutputRevenue, u.TotalRevenue, u.Profit, u.IsCached)
	return err
}

// Providers
func (s *Store) ListMarketplaceProviders(ctx context.Context) ([]shared.MarketplaceProvider, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT id,name,type,base_url,enabled,created_at FROM marketplace_providers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceProvider
	for rows.Next() {
		var p shared.MarketplaceProvider
		var ca time.Time
		if err := rows.Scan(&p.ID, &p.Name, &p.Type, &p.BaseURL, &p.Enabled, &ca); err != nil {
			return nil, err
		}
		p.CreatedAt = ca
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateMarketplaceProvider(ctx context.Context, p shared.MarketplaceProvider) (shared.MarketplaceProvider, error) {
	p.ID = "mktp-" + randomToken()[:12]
	p.Name = strings.TrimSpace(p.Name)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_providers IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return p, err
	}
	if err := ensureMarketplaceProviderNameAvailable(ctx, tx, p.Name, p.ID); err != nil {
		return p, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_providers (id,name,type,base_url,api_key,enabled,created_at) VALUES ($1,$2,$3,$4,$5,$6,NOW())`,
		p.ID, p.Name, p.Type, p.BaseURL, p.APIKey, p.Enabled)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func (s *Store) DeleteMarketplaceProvider(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("provider id required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE marketplace_models SET provider_id='',updated_at=NOW() WHERE provider_id=$1`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_providers WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetMarketplaceProvider(ctx context.Context, id string) (shared.MarketplaceProvider, error) {
	var p shared.MarketplaceProvider
	var ca time.Time
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,type,base_url,api_key,enabled,created_at FROM marketplace_providers WHERE id=$1`, id).
		Scan(&p.ID, &p.Name, &p.Type, &p.BaseURL, &p.APIKey, &p.Enabled, &ca)
	p.CreatedAt = ca
	return p, err
}

// Stats
func (s *Store) GetMarketplaceStats(ctx context.Context) (map[string]any, error) {
	var totalUsers, totalModels, totalKeys, totalReqs, totalChannels, activeUsers24h int
	var tokens24h int64
	var revenue24h, revenueMonth float64
	s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_users`).Scan(&totalUsers)
	s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_models WHERE enabled=true`).Scan(&totalModels)
	s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_keys WHERE enabled=true`).Scan(&totalKeys)
	s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_channels WHERE enabled=true`).Scan(&totalChannels)
	s.pg.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_tokens),0) FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '24 hours'`).Scan(&tokens24h)
	s.pg.QueryRowContext(ctx, `SELECT COUNT(*) FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '24 hours'`).Scan(&totalReqs)
	s.pg.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_revenue),0) FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '24 hours'`).Scan(&revenue24h)
	s.pg.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_revenue),0) FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '30 days'`).Scan(&revenueMonth)
	s.pg.QueryRowContext(ctx, `SELECT COUNT(DISTINCT user_id) FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '24 hours'`).Scan(&activeUsers24h)
	return map[string]any{
		"total_users": totalUsers, "total_models": totalModels, "total_keys": totalKeys,
		"total_channels": totalChannels, "total_requests_24h": totalReqs,
		"tokens_24h": tokens24h, "revenue_24h": revenue24h,
		"revenue_month": revenueMonth, "active_users_24h": activeUsers24h,
	}, nil
}

func (s *Store) GetMarketplaceHealthStats(ctx context.Context) (map[string]any, error) {
	return s.GetMarketplaceScopedStats(ctx, "", true)
}

func (s *Store) GetMarketplaceScopedStats(ctx context.Context, userID string, isAdmin bool) (map[string]any, error) {
	stats := map[string]any{}
	if isAdmin {
		var err error
		stats, err = s.GetMarketplaceStats(ctx)
		if err != nil {
			return nil, err
		}
	}
	usageWhere := "1=1"
	logWhere := "1=1"
	args := []any{}
	if !isAdmin && strings.TrimSpace(userID) != "" {
		args = append(args, strings.TrimSpace(userID))
		usageWhere = fmt.Sprintf("u.user_id=$%d", len(args))
		logWhere = fmt.Sprintf("l.user_id=$%d", len(args))
	}

	var requestCount int64
	var avgLatency, p50Latency, p95Latency, p99Latency float64
	latencyQuery := `SELECT COUNT(*), COALESCE(AVG(elapsed_ms),0), COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY elapsed_ms),0), COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY elapsed_ms),0), COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY elapsed_ms),0) FROM marketplace_request_logs l WHERE ` + logWhere + ` AND COALESCE(phase,'final')='final' AND created_at > NOW() - INTERVAL '24 hours'`
	_ = s.pg.QueryRowContext(ctx, latencyQuery, args...).Scan(&requestCount, &avgLatency, &p50Latency, &p95Latency, &p99Latency)
	stats["latency_24h"] = map[string]any{"requests": requestCount, "avg_ms": avgLatency, "p50_ms": p50Latency, "p95_ms": p95Latency, "p99_ms": p99Latency}

	var cost24h, revenue24h, profit24h float64
	var usageReq24h, tokensFromUsage24h int64
	financeQuery := `SELECT COUNT(*), COALESCE(SUM(total_tokens),0), COALESCE(SUM(total_cost),0), COALESCE(SUM(total_revenue),0), COALESCE(SUM(profit),0) FROM marketplace_usage u WHERE ` + usageWhere + ` AND created_at > NOW() - INTERVAL '24 hours'`
	_ = s.pg.QueryRowContext(ctx, financeQuery, args...).Scan(&usageReq24h, &tokensFromUsage24h, &cost24h, &revenue24h, &profit24h)
	stats["finance_24h"] = map[string]any{"requests": usageReq24h, "tokens": tokensFromUsage24h, "cost": cost24h, "revenue": revenue24h, "profit": profit24h}

	channelHealth, err := s.queryMarketplaceRows(ctx, `SELECT COALESCE(NULLIF(health_status,''),'unknown') AS name, COUNT(*) AS count FROM marketplace_channels GROUP BY COALESCE(NULLIF(health_status,''),'unknown') ORDER BY count DESC`)
	if err != nil {
		return nil, err
	}
	stats["channel_health"] = channelHealth

	errorDistribution, err := s.queryMarketplaceRows(ctx, `SELECT COALESCE(NULLIF(error_type,''),'unknown') AS name, COUNT(*) AS count FROM marketplace_request_logs l WHERE `+logWhere+` AND COALESCE(phase,'final')='final' AND created_at > NOW() - INTERVAL '24 hours' AND status_code >= 400 GROUP BY COALESCE(NULLIF(error_type,''),'unknown') ORDER BY count DESC LIMIT 12`, args...)
	if err != nil {
		return nil, err
	}
	stats["error_distribution_24h"] = errorDistribution

	topModels, err := s.queryMarketplaceRows(ctx, `SELECT model AS name, COUNT(*) AS requests, COALESCE(SUM(total_tokens),0) AS tokens, COALESCE(SUM(total_cost),0) AS cost, COALESCE(SUM(total_revenue),0) AS revenue, COALESCE(SUM(profit),0) AS profit FROM marketplace_usage u WHERE `+usageWhere+` AND created_at > NOW() - INTERVAL '24 hours' GROUP BY model ORDER BY revenue DESC, requests DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	stats["top_models_24h"] = topModels

	if isAdmin {
		topUsers, err := s.queryMarketplaceRows(ctx, `SELECT COALESCE(NULLIF(mu.username,''), u.user_id) AS name, COUNT(*) AS requests, COALESCE(SUM(u.total_tokens),0) AS tokens, COALESCE(SUM(u.total_revenue),0) AS revenue, COALESCE(SUM(u.profit),0) AS profit FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id WHERE u.created_at > NOW() - INTERVAL '24 hours' GROUP BY COALESCE(NULLIF(mu.username,''), u.user_id) ORDER BY revenue DESC, requests DESC LIMIT 10`)
		if err != nil {
			return nil, err
		}
		stats["top_users_24h"] = topUsers
	}

	topChannels, err := s.queryMarketplaceRows(ctx, `SELECT COALESCE(NULLIF(c.name,''), u.channel_id) AS name, COUNT(*) AS requests, COALESCE(SUM(u.total_tokens),0) AS tokens, COALESCE(SUM(u.total_cost),0) AS cost, COALESCE(SUM(u.total_revenue),0) AS revenue, COALESCE(SUM(u.profit),0) AS profit FROM marketplace_usage u LEFT JOIN marketplace_channels c ON u.channel_id=c.id WHERE u.created_at > NOW() - INTERVAL '24 hours' GROUP BY COALESCE(NULLIF(c.name,''), u.channel_id) ORDER BY revenue DESC, requests DESC LIMIT 10`)
	if err != nil {
		return nil, err
	}
	stats["top_channels_24h"] = topChannels

	recentFailures, err := s.queryMarketplaceRows(ctx, `SELECT request_id, COALESCE(NULLIF(upstream_request_id,''),'') AS upstream_request_id, COALESCE(NULLIF(error_type,''),'unknown') AS error_type, model, channel_id, COALESCE(NULLIF(channel_name,''),channel_id) AS channel_name, provider_id, COALESCE(NULLIF(provider_name,''),provider_id) AS provider_name, user_group_id, user_group_name, client_ip, stream, retry_count, COALESCE(phase,'final') AS phase, COALESCE(attempt_index,0) AS attempt_index, COALESCE(route_reason,'') AS route_reason, COALESCE(upstream_status_code,0) AS upstream_status_code, COALESCE(api_key_index,-1) AS api_key_index, precharge_status, settlement_status, status_code, elapsed_ms, error_message, created_at FROM marketplace_request_logs l WHERE `+logWhere+` AND COALESCE(phase,'final')='final' AND status_code >= 400 ORDER BY created_at DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	stats["recent_failures"] = recentFailures

	charts, err := s.GetMarketplaceDashboardCharts(ctx, userID, isAdmin)
	if err != nil {
		return nil, err
	}
	stats["charts"] = charts
	health, err := s.GetMarketplaceModelHealth(ctx, "", true)
	if err != nil {
		return nil, err
	}
	stats["model_health"] = health
	return stats, nil
}

func (s *Store) queryMarketplaceRows(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := s.pg.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		item := map[string]any{}
		for i, col := range cols {
			switch v := values[i].(type) {
			case []byte:
				item[col] = string(v)
			default:
				item[col] = v
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceDashboardCharts(ctx context.Context, userID string, isAdmin bool) (map[string]any, error) {
	usageWhere := "1=1"
	args := []any{}
	if !isAdmin && strings.TrimSpace(userID) != "" {
		args = append(args, strings.TrimSpace(userID))
		usageWhere = fmt.Sprintf("u.user_id=$%d", len(args))
	}

	consumption, err := s.queryMarketplaceRows(ctx, `SELECT model AS name, COALESCE(SUM(total_revenue),0) AS value, COALESCE(SUM(total_tokens),0) AS tokens, COUNT(*) AS requests FROM marketplace_usage u WHERE `+usageWhere+` AND created_at > NOW() - INTERVAL '30 days' GROUP BY model ORDER BY value DESC LIMIT 12`, args...)
	if err != nil {
		return nil, err
	}
	callTrend, err := s.queryMarketplaceRows(ctx, `SELECT TO_CHAR(DATE_TRUNC('day', created_at), 'YYYY-MM-DD') AS time, model AS name, COUNT(*) AS value FROM marketplace_usage u WHERE `+usageWhere+` AND created_at > NOW() - INTERVAL '30 days' GROUP BY DATE_TRUNC('day', created_at), model ORDER BY time ASC, value DESC`, args...)
	if err != nil {
		return nil, err
	}
	callDistribution, err := s.queryMarketplaceRows(ctx, `SELECT model AS name, COUNT(*) AS value, COALESCE(SUM(total_tokens),0) AS tokens FROM marketplace_usage u WHERE `+usageWhere+` AND created_at > NOW() - INTERVAL '30 days' GROUP BY model ORDER BY value DESC LIMIT 12`, args...)
	if err != nil {
		return nil, err
	}
	callRanking, err := s.queryMarketplaceRows(ctx, `SELECT model AS name, COUNT(*) AS value, COALESCE(SUM(total_revenue),0) AS revenue FROM marketplace_usage u WHERE `+usageWhere+` AND created_at > NOW() - INTERVAL '30 days' GROUP BY model ORDER BY value DESC, revenue DESC LIMIT 12`, args...)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"consumption_distribution": consumption,
		"call_trend":               callTrend,
		"call_distribution":        callDistribution,
		"call_ranking":             callRanking,
	}
	if isAdmin {
		userRanking, err := s.queryMarketplaceRows(ctx, `SELECT COALESCE(NULLIF(mu.username,''), u.user_id) AS name, COALESCE(SUM(u.total_revenue),0) AS value, COUNT(*) AS requests, COALESCE(SUM(u.total_tokens),0) AS tokens FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id WHERE u.created_at > NOW() - INTERVAL '30 days' GROUP BY COALESCE(NULLIF(mu.username,''), u.user_id) ORDER BY value DESC, requests DESC LIMIT 12`)
		if err != nil {
			return nil, err
		}
		out["user_consumption_ranking"] = userRanking
	}
	return out, nil
}

func (s *Store) GetMarketplaceModelHealth(ctx context.Context, userID string, isAdmin bool) ([]map[string]any, error) {
	models, err := s.ListMarketplaceModels(ctx)
	if err != nil {
		return nil, err
	}
	channels, _ := s.ListMarketplaceChannels(ctx)
	publicToInternal := map[string]string{}
	for _, model := range models {
		if !model.Enabled {
			continue
		}
		internal := strings.TrimSpace(model.Name)
		if internal == "" {
			continue
		}
		publicToInternal[internal] = internal
		if display := strings.TrimSpace(model.DisplayName); display != "" {
			publicToInternal[display] = internal
		}
		for _, alias := range model.Aliases {
			if alias = strings.TrimSpace(alias); alias != "" {
				publicToInternal[alias] = internal
			}
		}
	}
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		for _, model := range ch.Models {
			model = strings.TrimSpace(model)
			if model != "" {
				publicToInternal[model] = model
			}
		}
		for public, internal := range ch.ModelMapping {
			public = strings.TrimSpace(public)
			internal = strings.TrimSpace(internal)
			if public != "" && internal != "" {
				publicToInternal[public] = internal
			}
		}
	}

	args := []any{}
	whereUser := ""
	if !isAdmin && strings.TrimSpace(userID) != "" {
		args = append(args, strings.TrimSpace(userID))
		whereUser = fmt.Sprintf(" AND user_id=$%d", len(args))
	}
	buckets := marketplaceModelHealthBuckets(time.Now().UTC(), 18, 10*time.Minute)
	rows, err := s.pg.QueryContext(ctx, `SELECT model, DATE_TRUNC('minute', created_at) - (EXTRACT(MINUTE FROM created_at)::int % 10) * INTERVAL '1 minute' AS bucket, COUNT(*) AS total, SUM(CASE WHEN status_code >= 200 AND status_code < 400 THEN 1 ELSE 0 END) AS ok FROM marketplace_request_logs WHERE COALESCE(phase,'final')='final' AND created_at > NOW() - INTERVAL '3 hours'`+whereUser+` GROUP BY model,bucket ORDER BY bucket ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type bucketStat struct{ total, ok int64 }
	stats := map[string]map[time.Time]bucketStat{}
	for rows.Next() {
		var model string
		var bucket time.Time
		var total, ok int64
		if err := rows.Scan(&model, &bucket, &total, &ok); err != nil {
			return nil, err
		}
		internal := marketplaceFirstNonEmpty(publicToInternal[model], model)
		if stats[internal] == nil {
			stats[internal] = map[time.Time]bucketStat{}
		}
		b := stats[internal][bucket]
		b.total += total
		b.ok += ok
		stats[internal][bucket] = b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := []map[string]any{}
	for public, internal := range publicToInternal {
		series := []map[string]any{}
		var total, ok int64
		bucketStats := stats[internal]
		for _, bucket := range buckets {
			stat := bucketStats[bucket]
			rate := 100.0
			if stat.total > 0 {
				rate = float64(stat.ok) / float64(stat.total) * 100
			}
			if stat.total == 0 {
				series = append(series, map[string]any{"time": bucket, "availability": 100.0, "requests": int64(0), "success": int64(0), "failure": int64(0)})
			} else {
				series = append(series, map[string]any{"time": bucket, "availability": rate, "requests": stat.total, "success": stat.ok, "failure": stat.total - stat.ok})
			}
			total += stat.total
			ok += stat.ok
		}
		rate := 100.0
		if total > 0 {
			rate = float64(ok) / float64(total) * 100
		}
		status := "healthy"
		if rate < 20 {
			status = "down"
		} else if rate < 80 {
			status = "busy"
		}
		out = append(out, map[string]any{"model": public, "internal_model": internal, "availability": rate, "status": status, "requests": total, "series": series})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["model"]) < fmt.Sprint(out[j]["model"]) })
	return out, nil
}

func marketplaceModelHealthBuckets(now time.Time, slots int, interval time.Duration) []time.Time {
	if slots <= 0 {
		slots = 18
	}
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	now = now.UTC().Truncate(time.Minute)
	offset := time.Duration(now.Minute()%int(interval.Minutes())) * time.Minute
	end := now.Add(-offset)
	out := make([]time.Time, 0, slots)
	for i := slots - 1; i >= 0; i-- {
		out = append(out, end.Add(-time.Duration(i)*interval))
	}
	return out
}

func marketplaceFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (s *Store) QueryMarketplaceRevenueStats(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT model, COUNT(*) as requests, SUM(total_tokens) as tokens, SUM(total_revenue) as cost FROM marketplace_usage WHERE created_at > NOW() - INTERVAL '30 days' GROUP BY model ORDER BY cost DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var model string
		var reqs int64
		var tokens int64
		var cost float64
		if err := rows.Scan(&model, &reqs, &tokens, &cost); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"model": model, "requests": reqs, "tokens": tokens, "cost": cost})
	}
	return out, rows.Err()
}

// Channels
func marketplaceChannelColumns(includeAPIKey bool) string {
	cols := `id,name,provider_type,base_url`
	if includeAPIKey {
		cols += `,api_key,api_keys_json`
	}
	return cols + `,api_key_mode,models_json,model_options_json,model_mapping_json,status_code_mapping_json,param_override_json,header_override_json,tags_json,remark,enabled,weight,priority,health_status,consecutive_failures,circuit_open_until,last_error,last_health_check,last_latency_ms,success_count,failure_count,last_balance,last_balance_checked_at,created_at,updated_at`
}

type marketplaceStoredAPIKeysPayload struct {
	Keys   []string                               `json:"keys"`
	States []shared.MarketplaceChannelAPIKeyState `json:"states"`
}

func marshalMarketplaceStoredAPIKeys(c shared.MarketplaceChannel) string {
	refreshStoredMarketplaceChannelAPIKeyInfo(&c)
	payload := marketplaceStoredAPIKeysPayload{Keys: c.APIKeys, States: c.APIKeyStates}
	data, _ := json.Marshal(payload)
	return string(data)
}

func unmarshalMarketplaceStoredAPIKeys(raw string, c *shared.MarketplaceChannel) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	var payload marketplaceStoredAPIKeysPayload
	if err := json.Unmarshal([]byte(raw), &payload); err == nil && (payload.Keys != nil || payload.States != nil) {
		c.APIKeys = payload.Keys
		c.APIKeyStates = payload.States
		return
	}
	var keys []string
	if err := json.Unmarshal([]byte(raw), &keys); err == nil {
		c.APIKeys = keys
	}
}

func marketplaceStoredAPIKeyPreview(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return key
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func refreshStoredMarketplaceChannelAPIKeyInfo(c *shared.MarketplaceChannel) {
	states := make([]shared.MarketplaceChannelAPIKeyState, len(c.APIKeys))
	for i, key := range c.APIKeys {
		states[i] = shared.MarketplaceChannelAPIKeyState{Index: i, Preview: marketplaceStoredAPIKeyPreview(key), Enabled: true}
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
	c.APIKeyStates = states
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

func scanMarketplaceChannel(row interface{ Scan(dest ...any) error }, c *shared.MarketplaceChannel, includeAPIKey bool) error {
	var modelsJSON string
	var modelOptionsJSON string
	var mappingJSON string
	var apiKeysJSON string
	var statusJSON string
	var paramJSON string
	var headerJSON string
	var tagsJSON string
	var circuitOpenUntil sql.NullTime
	var lastHealthCheck sql.NullTime
	var lastBalanceCheckedAt sql.NullTime
	var err error
	if includeAPIKey {
		err = row.Scan(&c.ID, &c.Name, &c.ProviderType, &c.BaseURL, &c.APIKey, &apiKeysJSON, &c.APIKeyMode, &modelsJSON, &modelOptionsJSON, &mappingJSON, &statusJSON, &paramJSON, &headerJSON, &tagsJSON, &c.Remark, &c.Enabled, &c.Weight, &c.Priority, &c.HealthStatus, &c.ConsecutiveFailures, &circuitOpenUntil, &c.LastError, &lastHealthCheck, &c.LastLatencyMs, &c.SuccessCount, &c.FailureCount, &c.LastBalance, &lastBalanceCheckedAt, &c.CreatedAt, &c.UpdatedAt)
	} else {
		err = row.Scan(&c.ID, &c.Name, &c.ProviderType, &c.BaseURL, &c.APIKeyMode, &modelsJSON, &modelOptionsJSON, &mappingJSON, &statusJSON, &paramJSON, &headerJSON, &tagsJSON, &c.Remark, &c.Enabled, &c.Weight, &c.Priority, &c.HealthStatus, &c.ConsecutiveFailures, &circuitOpenUntil, &c.LastError, &lastHealthCheck, &c.LastLatencyMs, &c.SuccessCount, &c.FailureCount, &c.LastBalance, &lastBalanceCheckedAt, &c.CreatedAt, &c.UpdatedAt)
	}
	if err != nil {
		return err
	}
	c.ModelsJSON = modelsJSON
	if modelsJSON != "" {
		json.Unmarshal([]byte(modelsJSON), &c.Models)
	}
	c.ModelOptionsJSON = modelOptionsJSON
	if modelOptionsJSON != "" {
		json.Unmarshal([]byte(modelOptionsJSON), &c.ModelOptions)
	}
	if includeAPIKey {
		unmarshalMarketplaceStoredAPIKeys(apiKeysJSON, c)
	}
	c.ModelMappingJSON = mappingJSON
	if mappingJSON != "" {
		json.Unmarshal([]byte(mappingJSON), &c.ModelMapping)
	}
	c.StatusCodeMappingJSON = statusJSON
	if statusJSON != "" {
		json.Unmarshal([]byte(statusJSON), &c.StatusCodeMapping)
	}
	c.ParamOverrideJSON = paramJSON
	if paramJSON != "" {
		json.Unmarshal([]byte(paramJSON), &c.ParamOverride)
	}
	c.HeaderOverrideJSON = headerJSON
	if headerJSON != "" {
		json.Unmarshal([]byte(headerJSON), &c.HeaderOverride)
	}
	c.TagsJSON = tagsJSON
	if tagsJSON != "" {
		json.Unmarshal([]byte(tagsJSON), &c.Tags)
	}
	refreshStoredMarketplaceChannelAPIKeyInfo(c)
	if circuitOpenUntil.Valid {
		c.CircuitOpenUntil = circuitOpenUntil.Time
	}
	if lastHealthCheck.Valid {
		c.LastHealthCheck = lastHealthCheck.Time
	}
	if lastBalanceCheckedAt.Valid {
		c.LastBalanceCheckedAt = lastBalanceCheckedAt.Time
	}
	total := c.SuccessCount + c.FailureCount
	if total > 0 {
		c.SuccessRate = float64(c.SuccessCount) / float64(total)
		c.FailureRate = float64(c.FailureCount) / float64(total)
	}
	c.APIKeySet = strings.TrimSpace(c.APIKey) != "" || len(c.APIKeys) > 0
	return nil
}

func (s *Store) ListMarketplaceChannels(ctx context.Context) ([]shared.MarketplaceChannel, error) {
	// #nosec G202 -- marketplaceChannelColumns returns a fixed internal column list; no user input is concatenated.
	rows, err := s.pg.QueryContext(ctx, `SELECT `+marketplaceChannelColumns(true)+` FROM marketplace_channels ORDER BY priority DESC, weight DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceChannel
	for rows.Next() {
		var c shared.MarketplaceChannel
		if err := scanMarketplaceChannel(rows, &c, true); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateMarketplaceChannel(ctx context.Context, c shared.MarketplaceChannel) (shared.MarketplaceChannel, error) {
	c.ID = "mktc-" + randomToken()[:12]
	c.Name = strings.TrimSpace(c.Name)
	modelsJSON, _ := json.Marshal(c.Models)
	c.ModelsJSON = string(modelsJSON)
	modelOptionsJSON, _ := json.Marshal(c.ModelOptions)
	c.ModelOptionsJSON = string(modelOptionsJSON)
	mappingJSON, _ := json.Marshal(c.ModelMapping)
	c.ModelMappingJSON = string(mappingJSON)
	apiKeysJSON := marshalMarketplaceStoredAPIKeys(c)
	statusJSON, _ := json.Marshal(c.StatusCodeMapping)
	paramJSON, _ := json.Marshal(c.ParamOverride)
	headerJSON, _ := json.Marshal(c.HeaderOverride)
	tagsJSON, _ := json.Marshal(c.Tags)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_channels IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return c, err
	}
	if err := ensureMarketplaceChannelNameAvailable(ctx, tx, c.Name, c.ID); err != nil {
		return c, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_channels (id,name,provider_type,base_url,api_key,api_keys_json,api_key_mode,models_json,model_options_json,model_mapping_json,status_code_mapping_json,param_override_json,header_override_json,tags_json,remark,enabled,weight,priority,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,NOW(),NOW())`,
		c.ID, c.Name, c.ProviderType, c.BaseURL, c.APIKey, apiKeysJSON, c.APIKeyMode, c.ModelsJSON, c.ModelOptionsJSON, c.ModelMappingJSON, string(statusJSON), string(paramJSON), string(headerJSON), string(tagsJSON), c.Remark, c.Enabled, c.Weight, c.Priority)
	if err != nil {
		return c, err
	}
	if err := tx.Commit(); err != nil {
		return c, err
	}
	_ = s.SyncMarketplaceAbilities(ctx)
	return c, nil
}

func (s *Store) CloneMarketplaceChannel(ctx context.Context, id string, clone func(shared.MarketplaceChannel) shared.MarketplaceChannel) (shared.MarketplaceChannel, error) {
	source, err := s.GetMarketplaceChannel(ctx, id)
	if err != nil {
		return shared.MarketplaceChannel{}, err
	}
	cloned := clone(source)
	return s.CreateMarketplaceChannel(ctx, cloned)
}

func (s *Store) UpdateMarketplaceChannel(ctx context.Context, c shared.MarketplaceChannel) error {
	c.Name = strings.TrimSpace(c.Name)
	modelsJSON, _ := json.Marshal(c.Models)
	modelOptionsJSON, _ := json.Marshal(c.ModelOptions)
	mappingJSON, _ := json.Marshal(c.ModelMapping)
	apiKeysJSON := marshalMarketplaceStoredAPIKeys(c)
	statusJSON, _ := json.Marshal(c.StatusCodeMapping)
	paramJSON, _ := json.Marshal(c.ParamOverride)
	headerJSON, _ := json.Marshal(c.HeaderOverride)
	tagsJSON, _ := json.Marshal(c.Tags)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_channels IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceChannelNameAvailable(ctx, tx, c.Name, c.ID); err != nil {
		return err
	}
	var before shared.MarketplaceChannel
	if err := scanMarketplaceChannel(tx.QueryRowContext(ctx, `SELECT `+marketplaceChannelColumns(false)+` FROM marketplace_channels WHERE id=$1`, c.ID), &before, false); err != nil {
		return err
	}
	models, err := listMarketplaceModelsForCleanupTx(ctx, tx)
	if err != nil {
		return err
	}
	remaining, err := listMarketplaceChannelsForCleanupTx(ctx, tx, c.ID)
	if err != nil {
		return err
	}
	after := c
	after.ModelsJSON = string(modelsJSON)
	after.ModelOptionsJSON = string(modelOptionsJSON)
	after.ModelMappingJSON = string(mappingJSON)
	orphaned := marketplaceOrphanedModelsAfterChannelUpdate(models, before, after, remaining)
	removedRefs := []string{}
	removedIDs := []string{}
	for _, model := range orphaned {
		removedIDs = append(removedIDs, model.ID)
		removedRefs = append(removedRefs, marketplaceModelReferenceNames(model)...)
	}
	if err := cleanupMarketplaceModelReferencesTx(ctx, tx, orphaned, removedRefs); err != nil {
		return err
	}
	if len(removedIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_models WHERE id=ANY($1)`, pq.Array(removedIDs)); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_channels SET name=$2,provider_type=$3,base_url=$4,api_key=$5,api_keys_json=$6,api_key_mode=$7,models_json=$8,model_options_json=$9,model_mapping_json=$10,status_code_mapping_json=$11,param_override_json=$12,header_override_json=$13,tags_json=$14,remark=$15,enabled=$16,weight=$17,priority=$18,health_status=$19,consecutive_failures=$20,circuit_open_until=$21,last_error=$22,last_health_check=$23,updated_at=NOW() WHERE id=$1`,
		c.ID, c.Name, c.ProviderType, c.BaseURL, c.APIKey, apiKeysJSON, c.APIKeyMode, string(modelsJSON), string(modelOptionsJSON), string(mappingJSON), string(statusJSON), string(paramJSON), string(headerJSON), string(tagsJSON), c.Remark, c.Enabled, c.Weight, c.Priority, c.HealthStatus, c.ConsecutiveFailures, nullableTime(c.CircuitOpenUntil), c.LastError, nullableTime(c.LastHealthCheck))
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateMarketplaceChannelRuntimeState(ctx context.Context, c shared.MarketplaceChannel) error {
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_channels SET health_status=$2,consecutive_failures=$3,circuit_open_until=$4,last_error=$5,last_health_check=$6,enabled=$7,updated_at=NOW() WHERE id=$1`,
		c.ID, c.HealthStatus, c.ConsecutiveFailures, nullableTime(c.CircuitOpenUntil), c.LastError, nullableTime(c.LastHealthCheck), c.Enabled)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if !c.Enabled {
		if err := s.SyncMarketplaceAbilities(ctx); err != nil {
			return err
		}
	}
	return nil
}

func marketplaceChannelAPIKeyStateByKey(c shared.MarketplaceChannel, apiKey string) (int, bool) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return -1, false
	}
	for idx, key := range c.APIKeys {
		if strings.TrimSpace(key) == apiKey {
			return idx, true
		}
	}
	return -1, false
}

func marketplaceUpdateChannelAPIKeyState(c *shared.MarketplaceChannel, apiKey string, success bool, reason string, now time.Time) bool {
	idx, ok := marketplaceChannelAPIKeyStateByKey(*c, apiKey)
	if !ok {
		return false
	}
	refreshStoredMarketplaceChannelAPIKeyInfo(c)
	if idx < 0 || idx >= len(c.APIKeyStates) {
		return false
	}
	state := c.APIKeyStates[idx]
	state.LastUsedAt = now
	if success {
		state.Enabled = true
		state.FailureCount = 0
		state.DisabledReason = ""
		state.DisabledAt = time.Time{}
	} else {
		state.FailureCount++
		if strings.Contains(strings.ToLower(reason), "401") || strings.Contains(strings.ToLower(reason), "403") || strings.Contains(strings.ToLower(reason), "unauthorized") || strings.Contains(strings.ToLower(reason), "forbidden") {
			state.Enabled = false
			state.DisabledReason = strings.TrimSpace(reason)
			state.DisabledAt = now
		}
	}
	c.APIKeyStates[idx] = state
	refreshStoredMarketplaceChannelAPIKeyInfo(c)
	return true
}

func (s *Store) RecordMarketplaceChannelCall(ctx context.Context, channelID string, latencyMs int64, success bool, errMessage string) error {
	if strings.TrimSpace(channelID) == "" {
		return nil
	}
	_, err := s.pg.ExecContext(ctx, `UPDATE marketplace_channels SET last_latency_ms=$2,success_count=success_count+$3,failure_count=failure_count+$4,last_error=$5,last_health_check=NOW(),updated_at=NOW() WHERE id=$1`,
		channelID, latencyMs, boolToInt64(success), boolToInt64(!success), strings.TrimSpace(errMessage))
	return err
}

func (s *Store) RecordMarketplaceChannelKeyCall(ctx context.Context, channelID, apiKey string, latencyMs int64, success bool, errMessage string) error {
	if strings.TrimSpace(channelID) == "" {
		return nil
	}
	if err := s.RecordMarketplaceChannelCall(ctx, channelID, latencyMs, success, errMessage); err != nil {
		return err
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil
	}
	ch, err := s.GetMarketplaceChannel(ctx, channelID)
	if err != nil {
		return nil
	}
	if !marketplaceUpdateChannelAPIKeyState(&ch, apiKey, success, errMessage, time.Now().UTC()) {
		return nil
	}
	apiKeysJSON := marshalMarketplaceStoredAPIKeys(ch)
	_, err = s.pg.ExecContext(ctx, `UPDATE marketplace_channels SET api_keys_json=$2,updated_at=NOW() WHERE id=$1`, channelID, apiKeysJSON)
	return err
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func (s *Store) UpdateMarketplaceChannelBalance(ctx context.Context, channelID string, balance float64) error {
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_channels SET last_balance=$2,last_balance_checked_at=NOW(),updated_at=NOW() WHERE id=$1`, channelID, balance)
	if err != nil {
		return err
	}
	return ensureMarketplaceRowsAffected(res)
}

func (s *Store) BulkUpdateMarketplaceChannelsEnabled(ctx context.Context, ids []string, enabled bool) error {
	ids = normalizeMarketplaceStringList(ids)
	if len(ids) == 0 {
		return nil
	}
	health := "manually_disabled"
	if enabled {
		health = "unknown"
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_channels SET enabled=$2,health_status=$3,consecutive_failures=0,circuit_open_until=NULL,last_error='',updated_at=NOW() WHERE id=ANY($1)`, pq.Array(ids), enabled, health)
	if err != nil {
		return err
	}
	rows, _ := res.RowsAffected()
	if int(rows) != len(ids) {
		return sql.ErrNoRows
	}
	_ = s.SyncMarketplaceAbilities(ctx)
	return nil
}

func (s *Store) DeleteMarketplaceChannel(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("channel id required")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deleted shared.MarketplaceChannel
	if err := scanMarketplaceChannel(tx.QueryRowContext(ctx, `SELECT `+marketplaceChannelColumns(false)+` FROM marketplace_channels WHERE id=$1`, id), &deleted, false); err != nil {
		return err
	}
	models, err := listMarketplaceModelsForCleanupTx(ctx, tx)
	if err != nil {
		return err
	}
	remaining, err := listMarketplaceChannelsForCleanupTx(ctx, tx, id)
	if err != nil {
		return err
	}
	orphaned := marketplaceOrphanedModelsAfterChannelDelete(models, deleted, remaining)
	removedRefs := []string{}
	removedIDs := []string{}
	for _, model := range orphaned {
		removedIDs = append(removedIDs, model.ID)
		removedRefs = append(removedRefs, marketplaceModelReferenceNames(model)...)
	}
	if err := cleanupMarketplaceModelReferencesTx(ctx, tx, orphaned, removedRefs); err != nil {
		return err
	}
	if len(removedIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_models WHERE id=ANY($1)`, pq.Array(removedIDs)); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_channels WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func listMarketplaceModelsForCleanupTx(ctx context.Context, tx *sql.Tx) ([]shared.MarketplaceModel, error) {
	// #nosec G202 -- marketplaceModelColumns returns a fixed internal column list; no user input is concatenated.
	rows, err := tx.QueryContext(ctx, `SELECT `+marketplaceModelColumns("")+` FROM marketplace_models`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	models := []shared.MarketplaceModel{}
	for rows.Next() {
		var model shared.MarketplaceModel
		if err := scanMarketplaceModel(rows, &model, false); err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, rows.Err()
}

func listMarketplaceChannelsForCleanupTx(ctx context.Context, tx *sql.Tx, excludeID string) ([]shared.MarketplaceChannel, error) {
	excludeID = strings.TrimSpace(excludeID)
	// #nosec G202 -- marketplaceChannelColumns returns a fixed internal column list; filters use parameters below.
	query := `SELECT ` + marketplaceChannelColumns(false) + ` FROM marketplace_channels`
	args := []any{}
	if excludeID != "" {
		query += ` WHERE id<>$1`
		args = append(args, excludeID)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	channels := []shared.MarketplaceChannel{}
	for rows.Next() {
		var ch shared.MarketplaceChannel
		if err := scanMarketplaceChannel(rows, &ch, false); err != nil {
			return nil, err
		}
		channels = append(channels, ch)
	}
	return channels, rows.Err()
}

func cleanupMarketplaceModelReferencesTx(ctx context.Context, tx *sql.Tx, removedModels []shared.MarketplaceModel, removedRefs []string) error {
	removedRefs = normalizeMarketplaceStringList(removedRefs)
	if len(removedModels) == 0 && len(removedRefs) == 0 {
		return nil
	}
	if err := cleanupMarketplaceModelAllowlistsTx(ctx, tx, removedRefs); err != nil {
		return err
	}
	removedIDs := make([]string, 0, len(removedModels))
	for _, model := range removedModels {
		if strings.TrimSpace(model.ID) != "" {
			removedIDs = append(removedIDs, strings.TrimSpace(model.ID))
		}
	}
	if len(removedIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_quotas WHERE model_id=ANY($1)`, pq.Array(removedIDs)); err != nil {
			return err
		}
	}
	return nil
}

func cleanupMarketplaceModelAllowlistsTx(ctx context.Context, tx *sql.Tx, removedRefs []string) error {
	removedRefs = normalizeMarketplaceStringList(removedRefs)
	if len(removedRefs) == 0 {
		return nil
	}
	groupRows, err := tx.QueryContext(ctx, `SELECT id,model_allowlist_json FROM marketplace_user_groups`)
	if err != nil {
		return err
	}
	type rowUpdate struct {
		id    string
		value string
	}
	groupUpdates := []rowUpdate{}
	for groupRows.Next() {
		var id, raw string
		if err := groupRows.Scan(&id, &raw); err != nil {
			groupRows.Close()
			return err
		}
		if cleaned, changed := marketplaceCleanStringAllowlistJSON(raw, removedRefs); changed {
			groupUpdates = append(groupUpdates, rowUpdate{id: id, value: cleaned})
		}
	}
	if err := groupRows.Err(); err != nil {
		groupRows.Close()
		return err
	}
	groupRows.Close()
	for _, update := range groupUpdates {
		if _, err := tx.ExecContext(ctx, `UPDATE marketplace_user_groups SET model_allowlist_json=$2 WHERE id=$1`, update.id, update.value); err != nil {
			return err
		}
	}

	keyRows, err := tx.QueryContext(ctx, `SELECT id,model_allowlist_json FROM marketplace_keys`)
	if err != nil {
		return err
	}
	keyUpdates := []rowUpdate{}
	for keyRows.Next() {
		var id, raw string
		if err := keyRows.Scan(&id, &raw); err != nil {
			keyRows.Close()
			return err
		}
		if cleaned, changed := marketplaceCleanStringAllowlistJSON(raw, removedRefs); changed {
			keyUpdates = append(keyUpdates, rowUpdate{id: id, value: cleaned})
		}
	}
	if err := keyRows.Err(); err != nil {
		keyRows.Close()
		return err
	}
	keyRows.Close()
	for _, update := range keyUpdates {
		if _, err := tx.ExecContext(ctx, `UPDATE marketplace_keys SET model_allowlist_json=$2 WHERE id=$1`, update.id, update.value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetMarketplaceChannel(ctx context.Context, id string) (shared.MarketplaceChannel, error) {
	var c shared.MarketplaceChannel
	err := scanMarketplaceChannel(s.pg.QueryRowContext(ctx, `SELECT `+marketplaceChannelColumns(true)+` FROM marketplace_channels WHERE id=$1`, id), &c, true)
	if err != nil {
		return c, err
	}
	return c, nil
}

func (s *Store) GetEnabledChannels(ctx context.Context, modelName string) ([]shared.MarketplaceChannel, error) {
	modelsJSON, err := marketplaceModelNameJSONArray(modelName)
	if err != nil {
		return nil, err
	}
	// #nosec G202 -- marketplaceChannelColumns returns a fixed internal column list; model JSON is parameterized.
	rows, err := s.pg.QueryContext(ctx, `SELECT `+marketplaceChannelColumns(true)+` FROM marketplace_channels WHERE enabled=true AND models_json::jsonb @> $1::jsonb ORDER BY priority DESC, weight DESC`,
		modelsJSON)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceChannel
	for rows.Next() {
		var c shared.MarketplaceChannel
		if err := scanMarketplaceChannel(rows, &c, true); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ListMarketplaceAbilityChannels(ctx context.Context, modelName, groupID string) ([]shared.MarketplaceChannel, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, nil
	}
	groupID = strings.TrimSpace(groupID)
	// #nosec G202 -- marketplaceChannelColumns returns a fixed internal column list; model/group values are parameterized.
	rows, err := s.pg.QueryContext(ctx, `SELECT `+marketplaceChannelColumns(true)+` FROM marketplace_abilities a JOIN marketplace_channels c ON c.id=a.channel_id WHERE a.enabled=true AND c.enabled=true AND a.model_name=$1 AND (a.group_id=$2 OR a.group_id='') ORDER BY CASE WHEN a.group_id=$2 THEN 0 ELSE 1 END,a.priority DESC,a.weight DESC`, modelName, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []shared.MarketplaceChannel{}
	seen := map[string]bool{}
	for rows.Next() {
		var c shared.MarketplaceChannel
		if err := scanMarketplaceChannel(rows, &c, true); err != nil {
			return nil, err
		}
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceRegistrationSettings(ctx context.Context) (shared.MarketplaceRegistrationSettings, error) {
	var settings shared.MarketplaceRegistrationSettings
	raw, err := s.GetRuntimeValue(ctx, "marketplace_register_enabled")
	if err != nil {
		return settings, fmt.Errorf("marketplace registration setting marketplace_register_enabled: %w", err)
	}
	if raw == "true" {
		settings.RegisterEnabled = true
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_invite_required")
	if err != nil {
		return settings, fmt.Errorf("marketplace registration setting marketplace_invite_required: %w", err)
	}
	if raw == "true" {
		settings.InviteRequired = true
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_default_balance")
	if err != nil {
		return settings, fmt.Errorf("marketplace registration setting marketplace_default_balance: %w", err)
	}
	if raw != "" {
		settings.DefaultBalance, err = strconv.ParseFloat(raw, 64)
		if err != nil {
			err = fmt.Errorf("marketplace registration setting marketplace_default_balance: %w", err)
			return settings, err
		}
	}
	settings.DefaultGroupID, err = s.GetRuntimeValue(ctx, "marketplace_default_group_id")
	if err != nil {
		return settings, fmt.Errorf("marketplace registration setting marketplace_default_group_id: %w", err)
	}
	if err := validateMarketplaceRegistrationSettings(settings); err != nil {
		return settings, err
	}
	return settings, nil
}

func validateMarketplaceRegistrationSettings(settings shared.MarketplaceRegistrationSettings) error {
	if math.IsNaN(settings.DefaultBalance) || math.IsInf(settings.DefaultBalance, 0) {
		return fmt.Errorf("注册默认余额必须是有效数字")
	}
	if settings.DefaultBalance < 0 {
		return fmt.Errorf("注册默认余额不能为负")
	}
	return nil
}

func (s *Store) PutMarketplaceRegistrationSettings(ctx context.Context, settings shared.MarketplaceRegistrationSettings) error {
	if err := validateMarketplaceRegistrationSettings(settings); err != nil {
		return err
	}
	values := map[string]string{
		"marketplace_register_enabled": strconv.FormatBool(settings.RegisterEnabled),
		"marketplace_invite_required":  strconv.FormatBool(settings.InviteRequired),
		"marketplace_default_balance":  fmt.Sprintf("%f", settings.DefaultBalance),
		"marketplace_default_group_id": strings.TrimSpace(settings.DefaultGroupID),
	}
	for key, value := range values {
		if err := s.SetRuntimeValue(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetMarketplaceRiskSettings(ctx context.Context) (shared.MarketplaceRiskSettings, error) {
	var settings shared.MarketplaceRiskSettings
	raw, err := s.GetRuntimeValue(ctx, "marketplace_risk_enabled")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.Enabled = true
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_ip_blacklist")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &settings.IPBlacklist); err != nil {
			return settings, err
		}
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_sensitive_words")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &settings.SensitiveWords); err != nil {
			return settings, err
		}
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_failure_window_minutes")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		settings.FailureWindowMinutes, err = strconv.Atoi(raw)
		if err != nil {
			return settings, err
		}
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_max_failures_per_window")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		settings.MaxFailuresPerWindow, err = strconv.Atoi(raw)
		if err != nil {
			return settings, err
		}
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_user_request_window_minutes")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		settings.UserRequestWindowMinutes, err = strconv.Atoi(raw)
		if err != nil {
			return settings, err
		}
	}
	raw, err = s.GetRuntimeValue(ctx, "marketplace_risk_max_user_requests_per_window")
	if err != nil {
		return settings, err
	}
	if raw != "" {
		settings.MaxUserRequestsPerWindow, err = strconv.Atoi(raw)
		if err != nil {
			return settings, err
		}
	}
	if err := validateMarketplaceRiskSettings(settings); err != nil {
		return settings, err
	}
	return settings, nil
}

func (s *Store) PutMarketplaceRiskSettings(ctx context.Context, settings shared.MarketplaceRiskSettings) error {
	if err := validateMarketplaceRiskSettings(settings); err != nil {
		return err
	}
	ips, _ := json.Marshal(normalizeMarketplaceStringList(settings.IPBlacklist))
	words, _ := json.Marshal(normalizeMarketplaceStringList(settings.SensitiveWords))
	values := map[string]string{
		"marketplace_risk_enabled":                      strconv.FormatBool(settings.Enabled),
		"marketplace_risk_ip_blacklist":                 string(ips),
		"marketplace_risk_sensitive_words":              string(words),
		"marketplace_risk_failure_window_minutes":       strconv.Itoa(settings.FailureWindowMinutes),
		"marketplace_risk_max_failures_per_window":      strconv.Itoa(settings.MaxFailuresPerWindow),
		"marketplace_risk_user_request_window_minutes":  strconv.Itoa(settings.UserRequestWindowMinutes),
		"marketplace_risk_max_user_requests_per_window": strconv.Itoa(settings.MaxUserRequestsPerWindow),
	}
	for key, value := range values {
		if err := s.SetRuntimeValue(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetMarketplaceSystemSettings(ctx context.Context) (shared.MarketplaceSystemSettings, error) {
	registration, err := s.GetMarketplaceRegistrationSettings(ctx)
	if err != nil {
		return shared.MarketplaceSystemSettings{}, err
	}
	settings := shared.MarketplaceSystemSettings{
		RegisterEnabled: registration.RegisterEnabled,
		InviteRequired:  registration.InviteRequired,
		DefaultBalance:  registration.DefaultBalance,
		DefaultGroupID:  registration.DefaultGroupID,
	}

	readRuntime := func(key string) (string, error) {
		raw, err := s.GetRuntimeValue(ctx, key)
		if err != nil {
			err = fmt.Errorf("marketplace system setting %s: %w", key, err)
			return "", err
		}
		return raw, nil
	}
	parseContentItems := func(key string) ([]shared.MarketplaceContentItem, error) {
		raw, err := readRuntime(key)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		var items []shared.MarketplaceContentItem
		if err := json.Unmarshal([]byte(raw), &items); err != nil {
			err = fmt.Errorf("marketplace system setting %s: %w", key, err)
			return nil, err
		}
		return items, nil
	}
	parsePriceTemplates := func(key string) ([]shared.MarketplacePriceTemplate, error) {
		raw, err := readRuntime(key)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		var templates []shared.MarketplacePriceTemplate
		if err := json.Unmarshal([]byte(raw), &templates); err != nil {
			err = fmt.Errorf("marketplace system setting %s: %w", key, err)
			return nil, err
		}
		return templates, nil
	}
	parseIntSetting := func(key string) (int, error) {
		raw, err := readRuntime(key)
		if err != nil {
			return 0, err
		}
		if strings.TrimSpace(raw) == "" {
			return 0, nil
		}
		value, err := strconv.Atoi(raw)
		if err != nil {
			err = fmt.Errorf("marketplace system setting %s: %w", key, err)
			return 0, err
		}
		return value, nil
	}

	if settings.PlatformName, err = readRuntime("marketplace_platform_name"); err != nil {
		return settings, err
	}
	if settings.LogoURL, err = readRuntime("marketplace_logo_url"); err != nil {
		return settings, err
	}
	if settings.Announcement, err = readRuntime("marketplace_announcement"); err != nil {
		return settings, err
	}
	if settings.FooterText, err = readRuntime("marketplace_footer_text"); err != nil {
		return settings, err
	}
	if settings.SupportURL, err = readRuntime("marketplace_support_url"); err != nil {
		return settings, err
	}
	if settings.HomeTitle, err = readRuntime("marketplace_home_title"); err != nil {
		return settings, err
	}
	if settings.HomeSubtitle, err = readRuntime("marketplace_home_subtitle"); err != nil {
		return settings, err
	}
	if settings.Announcements, err = parseContentItems("marketplace_announcements"); err != nil {
		return settings, err
	}
	rawAnnouncementsEnabled, err := readRuntime("marketplace_announcements_enabled")
	if err != nil {
		return settings, err
	}
	settings.AnnouncementsEnabled = rawAnnouncementsEnabled != "false"
	if settings.APIInfo, err = parseContentItems("marketplace_api_info"); err != nil {
		return settings, err
	}
	rawAPIInfoEnabled, err := readRuntime("marketplace_api_info_enabled")
	if err != nil {
		return settings, err
	}
	settings.APIInfoEnabled = rawAPIInfoEnabled != "false"
	if settings.FAQ, err = parseContentItems("marketplace_faq"); err != nil {
		return settings, err
	}
	rawFAQEnabled, err := readRuntime("marketplace_faq_enabled")
	if err != nil {
		return settings, err
	}
	settings.FAQEnabled = rawFAQEnabled != "false"
	raw, err := readRuntime("marketplace_email_login_enabled")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.EmailLoginEnabled = true
	}
	raw, err = readRuntime("marketplace_oidc_enabled")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.OIDCEnabled = true
	}
	raw, err = readRuntime("marketplace_payment_enabled")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.PaymentEnabled = true
	}
	if settings.PaymentProvider, err = readRuntime("marketplace_payment_provider"); err != nil {
		return settings, err
	}
	if settings.PaymentNotifyURL, err = readRuntime("marketplace_payment_notify_url"); err != nil {
		return settings, err
	}
	if settings.DefaultModelScope, err = readRuntime("marketplace_default_model_scope"); err != nil {
		return settings, err
	}
	raw, err = readRuntime("marketplace_route_fallback")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.RouteFallback = true
	}
	raw, err = readRuntime("marketplace_cross_group_retry")
	if err != nil {
		return settings, err
	}
	if raw == "true" {
		settings.CrossGroupRetry = true
	}
	if settings.DefaultRPM, err = parseIntSetting("marketplace_default_rpm"); err != nil {
		return settings, err
	}
	if settings.DefaultTPM, err = parseIntSetting("marketplace_default_tpm"); err != nil {
		return settings, err
	}
	if settings.ConsoleDocsURL, err = readRuntime("marketplace_console_docs_url"); err != nil {
		return settings, err
	}
	if settings.ChangelogURL, err = readRuntime("marketplace_changelog_url"); err != nil {
		return settings, err
	}
	if settings.GlobalTimeoutSecs, err = parseIntSetting("marketplace_global_timeout_seconds"); err != nil {
		return settings, err
	}
	if settings.GlobalRetryCount, err = parseIntSetting("marketplace_global_retry_count"); err != nil {
		return settings, err
	}
	if settings.ChannelCooldownSecs, err = parseIntSetting("marketplace_channel_cooldown_seconds"); err != nil {
		return settings, err
	}
	if settings.LogRetentionDays, err = parseIntSetting("marketplace_log_retention_days"); err != nil {
		return settings, err
	}
	if settings.PriceTemplates, err = parsePriceTemplates("marketplace_price_templates"); err != nil {
		return settings, err
	}
	return settings, nil
}

func (s *Store) PutMarketplaceSystemSettings(ctx context.Context, settings shared.MarketplaceSystemSettings) error {
	registration := shared.MarketplaceRegistrationSettings{
		RegisterEnabled: settings.RegisterEnabled,
		InviteRequired:  settings.InviteRequired,
		DefaultBalance:  settings.DefaultBalance,
		DefaultGroupID:  settings.DefaultGroupID,
	}
	if err := s.PutMarketplaceRegistrationSettings(ctx, registration); err != nil {
		return err
	}
	priceTemplatesJSON, _ := json.Marshal(settings.PriceTemplates)
	announcementsJSON, _ := json.Marshal(settings.Announcements)
	apiInfoJSON, _ := json.Marshal(settings.APIInfo)
	faqJSON, _ := json.Marshal(settings.FAQ)
	values := map[string]string{
		"marketplace_platform_name":            strings.TrimSpace(settings.PlatformName),
		"marketplace_logo_url":                 strings.TrimSpace(settings.LogoURL),
		"marketplace_announcement":             strings.TrimSpace(settings.Announcement),
		"marketplace_footer_text":              strings.TrimSpace(settings.FooterText),
		"marketplace_support_url":              strings.TrimSpace(settings.SupportURL),
		"marketplace_home_title":               strings.TrimSpace(settings.HomeTitle),
		"marketplace_home_subtitle":            strings.TrimSpace(settings.HomeSubtitle),
		"marketplace_announcements":            string(announcementsJSON),
		"marketplace_announcements_enabled":    strconv.FormatBool(settings.AnnouncementsEnabled),
		"marketplace_api_info":                 string(apiInfoJSON),
		"marketplace_api_info_enabled":         strconv.FormatBool(settings.APIInfoEnabled),
		"marketplace_faq":                      string(faqJSON),
		"marketplace_faq_enabled":              strconv.FormatBool(settings.FAQEnabled),
		"marketplace_email_login_enabled":      strconv.FormatBool(settings.EmailLoginEnabled),
		"marketplace_oidc_enabled":             strconv.FormatBool(settings.OIDCEnabled),
		"marketplace_payment_enabled":          strconv.FormatBool(settings.PaymentEnabled),
		"marketplace_payment_provider":         strings.TrimSpace(settings.PaymentProvider),
		"marketplace_payment_notify_url":       strings.TrimSpace(settings.PaymentNotifyURL),
		"marketplace_default_model_scope":      strings.TrimSpace(settings.DefaultModelScope),
		"marketplace_route_fallback":           strconv.FormatBool(settings.RouteFallback),
		"marketplace_cross_group_retry":        strconv.FormatBool(settings.CrossGroupRetry),
		"marketplace_default_rpm":              strconv.Itoa(settings.DefaultRPM),
		"marketplace_default_tpm":              strconv.Itoa(settings.DefaultTPM),
		"marketplace_console_docs_url":         strings.TrimSpace(settings.ConsoleDocsURL),
		"marketplace_changelog_url":            strings.TrimSpace(settings.ChangelogURL),
		"marketplace_global_timeout_seconds":   strconv.Itoa(settings.GlobalTimeoutSecs),
		"marketplace_global_retry_count":       strconv.Itoa(settings.GlobalRetryCount),
		"marketplace_channel_cooldown_seconds": strconv.Itoa(settings.ChannelCooldownSecs),
		"marketplace_log_retention_days":       strconv.Itoa(settings.LogRetentionDays),
		"marketplace_price_templates":          string(priceTemplatesJSON),
		"retention_days":                       strconv.Itoa(settings.LogRetentionDays),
	}
	for key, value := range values {
		if err := s.SetRuntimeValue(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateMarketplaceInviteCode(ctx context.Context, invite shared.MarketplaceInviteCode) (shared.MarketplaceInviteCode, error) {
	invite = normalizeMarketplaceStoreInviteCode(invite)
	if invite.ID == "" {
		invite.ID = "mkti-" + randomToken()[:12]
	}
	invite.CreatedAt = time.Now().UTC()
	var expiresAt any
	if !invite.ExpiresAt.IsZero() {
		expiresAt = invite.ExpiresAt
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return invite, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_invite_codes IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return invite, err
	}
	if err := ensureMarketplaceInviteCodeAvailable(ctx, tx, invite.Code, invite.ID); err != nil {
		return invite, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO marketplace_invite_codes (id,code,max_uses,used_count,enabled,expires_at,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, invite.ID, invite.Code, invite.MaxUses, invite.UsedCount, invite.Enabled, expiresAt, invite.CreatedAt); err != nil {
		return invite, err
	}
	return invite, tx.Commit()
}

func (s *Store) ListMarketplaceInviteCodes(ctx context.Context) ([]shared.MarketplaceInviteCode, error) {
	return s.ListMarketplaceInviteCodesPaged(ctx, 500, 0)
}

func (s *Store) ListMarketplaceInviteCodesPaged(ctx context.Context, limit, offset int) ([]shared.MarketplaceInviteCode, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.pg.QueryContext(ctx, `SELECT id,code,max_uses,used_count,enabled,expires_at,created_at FROM marketplace_invite_codes ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceInviteCode
	for rows.Next() {
		var item shared.MarketplaceInviteCode
		var expires sql.NullTime
		if err := rows.Scan(&item.ID, &item.Code, &item.MaxUses, &item.UsedCount, &item.Enabled, &expires, &item.CreatedAt); err != nil {
			return nil, err
		}
		if expires.Valid {
			item.ExpiresAt = expires.Time
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) UseMarketplaceInviteCode(ctx context.Context, code string) (shared.MarketplaceInviteCode, error) {
	code = strings.TrimSpace(code)
	var item shared.MarketplaceInviteCode
	var expires sql.NullTime
	err := s.pg.QueryRowContext(ctx, `UPDATE marketplace_invite_codes SET used_count=used_count+1 WHERE upper(btrim(code))=upper(btrim($1)) AND enabled=true AND used_count<max_uses AND (expires_at IS NULL OR expires_at>NOW()) RETURNING id,code,max_uses,used_count,enabled,expires_at,created_at`, code).Scan(&item.ID, &item.Code, &item.MaxUses, &item.UsedCount, &item.Enabled, &expires, &item.CreatedAt)
	if expires.Valid {
		item.ExpiresAt = expires.Time
	}
	return item, err
}

func (s *Store) DeleteMarketplaceInviteCode(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("invite id required")
	}
	res, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_invite_codes WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// User Groups
func (s *Store) ensureMarketplaceDefaultGroups(ctx context.Context) error {
	if _, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_rate_groups (id,name,description,input_ratio,output_ratio,cache_ratio,enabled,created_at) VALUES ('default','default','系统默认 1 倍率组',1,1,1,true,NOW()) ON CONFLICT (id) DO UPDATE SET name='default',input_ratio=1,output_ratio=1,cache_ratio=1,enabled=true`); err != nil {
		return err
	}
	if _, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_user_groups (id,name,description,price_ratio,model_allowlist_json,channel_allowlist_json,rate_limit_per_min,tokens_per_min,default_balance,enabled,created_at) VALUES ('default','default','系统默认包含全部模型','1','[]','[]',0,0,0,true,NOW()) ON CONFLICT (id) DO UPDATE SET name='default',price_ratio=1,model_allowlist_json='[]',enabled=true`); err != nil {
		return err
	}
	if _, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_rate_groups rg WHERE rg.id<>'default' AND rg.enabled=false AND rg.name IN ('默认','默认倍率组') AND NOT EXISTS (SELECT 1 FROM marketplace_users u WHERE u.rate_group_id=rg.id) AND NOT EXISTS (SELECT 1 FROM marketplace_models m WHERE m.rate_group_id=rg.id)`); err != nil {
		return err
	}
	if _, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_user_groups g WHERE g.id<>'default' AND g.enabled=false AND g.name IN ('默认','默认模型组') AND NOT EXISTS (SELECT 1 FROM marketplace_users u WHERE u.group_id=g.id OR u.model_group_ids_json LIKE '%' || g.id || '%')`); err != nil {
		return err
	}
	return nil
}

func scanMarketplaceUserGroup(rows interface{ Scan(dest ...any) error }, g *shared.MarketplaceUserGroup) error {
	if err := rows.Scan(&g.ID, &g.Name, &g.Description, &g.PriceRatio, &g.ModelAllowlistJSON, &g.ChannelAllowlistJSON, &g.RateLimitPerMin, &g.TPM, &g.DefaultBalance, &g.Enabled, &g.CreatedAt); err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(g.ModelAllowlistJSON), &g.ModelAllowlist)
	_ = json.Unmarshal([]byte(g.ChannelAllowlistJSON), &g.ChannelAllowlist)
	return nil
}

func (s *Store) ListMarketplaceUserGroups(ctx context.Context) ([]shared.MarketplaceUserGroup, error) {
	if err := s.ensureMarketplaceDefaultGroups(ctx); err != nil {
		return nil, err
	}
	rows, err := s.pg.QueryContext(ctx, `SELECT id,name,description,price_ratio,model_allowlist_json,channel_allowlist_json,rate_limit_per_min,tokens_per_min,default_balance,enabled,created_at FROM marketplace_user_groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceUserGroup
	for rows.Next() {
		var g shared.MarketplaceUserGroup
		if err := scanMarketplaceUserGroup(rows, &g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceUserGroup(ctx context.Context, id string) (shared.MarketplaceUserGroup, error) {
	var g shared.MarketplaceUserGroup
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,description,price_ratio,model_allowlist_json,channel_allowlist_json,rate_limit_per_min,tokens_per_min,default_balance,enabled,created_at FROM marketplace_user_groups WHERE id=$1`, id).Scan(&g.ID, &g.Name, &g.Description, &g.PriceRatio, &g.ModelAllowlistJSON, &g.ChannelAllowlistJSON, &g.RateLimitPerMin, &g.TPM, &g.DefaultBalance, &g.Enabled, &g.CreatedAt)
	if err != nil {
		return g, err
	}
	_ = json.Unmarshal([]byte(g.ModelAllowlistJSON), &g.ModelAllowlist)
	_ = json.Unmarshal([]byte(g.ChannelAllowlistJSON), &g.ChannelAllowlist)
	return g, nil
}

type marketplaceNameQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func ensureMarketplaceUserGroupNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("分组名称不能为空")
	}
	var existingID string
	err := q.QueryRowContext(ctx, `SELECT id FROM marketplace_user_groups WHERE lower(btrim(name))=lower(btrim($1)) AND id<>$2 LIMIT 1`, name, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("分组名称已存在")
}

func ensureMarketplaceRateGroupNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("倍率组名称不能为空")
	}
	var existingID string
	err := q.QueryRowContext(ctx, `SELECT id FROM marketplace_rate_groups WHERE lower(btrim(name))=lower(btrim($1)) AND id<>$2 LIMIT 1`, name, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("倍率组名称已存在")
}

func ensureMarketplaceEntityNameAvailable(ctx context.Context, q marketplaceNameQueryer, table, label, name, excludeID string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%s不能为空", label)
	}
	var existingID string
	err := q.QueryRowContext(ctx, fmt.Sprintf(`SELECT id FROM %s WHERE lower(btrim(name))=lower(btrim($1)) AND id<>$2 LIMIT 1`, table), name, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s已存在", label)
}

func ensureMarketplaceModelNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	return ensureMarketplaceEntityNameAvailable(ctx, q, "marketplace_models", "模型名称", name, excludeID)
}

func ensureMarketplaceChannelNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	return ensureMarketplaceEntityNameAvailable(ctx, q, "marketplace_channels", "渠道名称", name, excludeID)
}

func ensureMarketplaceProviderNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	return ensureMarketplaceEntityNameAvailable(ctx, q, "marketplace_providers", "供应商名称", name, excludeID)
}

func ensureMarketplaceRechargePlanNameAvailable(ctx context.Context, q marketplaceNameQueryer, name, excludeID string) error {
	return ensureMarketplaceEntityNameAvailable(ctx, q, "marketplace_recharge_plans", "充值套餐名称", name, excludeID)
}

func ensureMarketplaceKeyNameAvailable(ctx context.Context, q marketplaceNameQueryer, userID, name, excludeID string) error {
	userID = strings.TrimSpace(userID)
	name = strings.TrimSpace(name)
	if userID == "" {
		return fmt.Errorf("user id required")
	}
	if name == "" {
		return fmt.Errorf("密钥名称不能为空")
	}
	var existingID string
	err := q.QueryRowContext(ctx, `SELECT id FROM marketplace_keys WHERE user_id=$1 AND lower(btrim(name))=lower(btrim($2)) AND id<>$3 LIMIT 1`, userID, name, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("密钥名称已存在")
}

func ensureMarketplaceInviteCodeAvailable(ctx context.Context, q marketplaceNameQueryer, code, excludeID string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("邀请码不能为空")
	}
	var existingID string
	err := q.QueryRowContext(ctx, `SELECT id FROM marketplace_invite_codes WHERE upper(btrim(code))=upper(btrim($1)) AND id<>$2 LIMIT 1`, code, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("邀请码已存在")
}

func ensureMarketplaceRedeemCodeAvailable(ctx context.Context, q marketplaceNameQueryer, code, excludeID string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("兑换码不能为空")
	}
	var existingID string
	err := q.QueryRowContext(ctx, `SELECT id FROM marketplace_redeem_codes WHERE upper(btrim(code))=upper(btrim($1)) AND id<>$2 LIMIT 1`, code, strings.TrimSpace(excludeID)).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("兑换码已存在")
}

func (s *Store) CreateMarketplaceUserGroup(ctx context.Context, g shared.MarketplaceUserGroup) (shared.MarketplaceUserGroup, error) {
	if g.ID == "" {
		g.ID = "mktg-" + randomToken()[:12]
	}
	g.Name = strings.TrimSpace(g.Name)
	if err := validateMarketplaceUserGroupLimits(g); err != nil {
		return g, err
	}
	if g.PriceRatio <= 0 {
		g.PriceRatio = 1.0
	}
	g.ModelAllowlist = normalizeMarketplaceStringList(g.ModelAllowlist)
	g.ChannelAllowlist = normalizeMarketplaceStringList(g.ChannelAllowlist)
	modelJSON, _ := json.Marshal(g.ModelAllowlist)
	channelJSON, _ := json.Marshal(g.ChannelAllowlist)
	g.ModelAllowlistJSON = string(modelJSON)
	g.ChannelAllowlistJSON = string(channelJSON)
	if !g.Enabled {
		g.Enabled = true
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return g, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_user_groups IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return g, err
	}
	if err := ensureMarketplaceUserGroupNameAvailable(ctx, tx, g.Name, g.ID); err != nil {
		return g, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_user_groups (id,name,description,price_ratio,model_allowlist_json,channel_allowlist_json,rate_limit_per_min,tokens_per_min,default_balance,enabled,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NOW())`, g.ID, g.Name, g.Description, g.PriceRatio, g.ModelAllowlistJSON, g.ChannelAllowlistJSON, g.RateLimitPerMin, g.TPM, g.DefaultBalance, g.Enabled)
	if err != nil {
		return g, err
	}
	return g, tx.Commit()
}

func (s *Store) UpdateMarketplaceUserGroup(ctx context.Context, g shared.MarketplaceUserGroup) error {
	g.Name = strings.TrimSpace(g.Name)
	if err := validateMarketplaceUserGroupLimits(g); err != nil {
		return err
	}
	if g.PriceRatio <= 0 {
		g.PriceRatio = 1.0
	}
	g.ModelAllowlist = normalizeMarketplaceStringList(g.ModelAllowlist)
	g.ChannelAllowlist = normalizeMarketplaceStringList(g.ChannelAllowlist)
	modelJSON, _ := json.Marshal(g.ModelAllowlist)
	channelJSON, _ := json.Marshal(g.ChannelAllowlist)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_user_groups IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceUserGroupNameAvailable(ctx, tx, g.Name, g.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_user_groups SET name=$2,description=$3,price_ratio=$4,model_allowlist_json=$5,channel_allowlist_json=$6,rate_limit_per_min=$7,tokens_per_min=$8,default_balance=$9,enabled=$10 WHERE id=$1`, g.ID, g.Name, g.Description, g.PriceRatio, string(modelJSON), string(channelJSON), g.RateLimitPerMin, g.TPM, g.DefaultBalance, g.Enabled)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteMarketplaceUserGroup(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("group id required")
	}
	if id == "default" {
		return fmt.Errorf("default group cannot be deleted")
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET group_id='default' WHERE group_id=$1`, id); err != nil {
		return err
	}
	if err := cleanupMarketplaceUserModelGroupRefsTx(ctx, tx, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_user_groups WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func cleanupMarketplaceUserModelGroupRefsTx(ctx context.Context, tx *sql.Tx, removedID string) error {
	removedID = strings.TrimSpace(removedID)
	if removedID == "" {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,model_group_ids_json FROM marketplace_users`)
	if err != nil {
		return err
	}
	type rowUpdate struct {
		id    string
		value string
	}
	updates := []rowUpdate{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		if cleaned, changed := marketplaceCleanStringAllowlistJSON(raw, []string{removedID}); changed {
			updates = append(updates, rowUpdate{id: id, value: cleaned})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, update := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET model_group_ids_json=$2 WHERE id=$1`, update.id, update.value); err != nil {
			return err
		}
	}
	return nil
}

// Rate Groups
func (s *Store) ListMarketplaceRateGroups(ctx context.Context) ([]shared.MarketplaceRateGroup, error) {
	if err := s.ensureMarketplaceDefaultGroups(ctx); err != nil {
		return nil, err
	}
	rows, err := s.pg.QueryContext(ctx, `SELECT id,name,description,input_ratio,output_ratio,cache_ratio,enabled,created_at FROM marketplace_rate_groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceRateGroup
	for rows.Next() {
		var rg shared.MarketplaceRateGroup
		if err := rows.Scan(&rg.ID, &rg.Name, &rg.Description, &rg.InputRatio, &rg.OutputRatio, &rg.CacheRatio, &rg.Enabled, &rg.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rg)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceRateGroup(ctx context.Context, id string) (shared.MarketplaceRateGroup, error) {
	var rg shared.MarketplaceRateGroup
	err := s.pg.QueryRowContext(ctx, `SELECT id,name,description,input_ratio,output_ratio,cache_ratio,enabled,created_at FROM marketplace_rate_groups WHERE id=$1`, id).
		Scan(&rg.ID, &rg.Name, &rg.Description, &rg.InputRatio, &rg.OutputRatio, &rg.CacheRatio, &rg.Enabled, &rg.CreatedAt)
	return rg, err
}

func (s *Store) CreateMarketplaceRateGroup(ctx context.Context, rg shared.MarketplaceRateGroup) (shared.MarketplaceRateGroup, error) {
	if rg.ID == "" {
		rg.ID = "mktr-" + randomToken()[:12]
	}
	if err := validateMarketplaceRateGroupValues(rg); err != nil {
		return rg, err
	}
	rg = normalizeMarketplaceStoreRateGroup(rg)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return rg, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_rate_groups IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return rg, err
	}
	if err := ensureMarketplaceRateGroupNameAvailable(ctx, tx, rg.Name, rg.ID); err != nil {
		return rg, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_rate_groups (id,name,description,input_ratio,output_ratio,cache_ratio,enabled,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,NOW())`,
		rg.ID, rg.Name, rg.Description, rg.InputRatio, rg.OutputRatio, rg.CacheRatio, rg.Enabled)
	if err != nil {
		return rg, err
	}
	return rg, tx.Commit()
}

func (s *Store) UpdateMarketplaceRateGroup(ctx context.Context, rg shared.MarketplaceRateGroup) error {
	if err := validateMarketplaceRateGroupValues(rg); err != nil {
		return err
	}
	rg = normalizeMarketplaceStoreRateGroup(rg)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_rate_groups IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceRateGroupNameAvailable(ctx, tx, rg.Name, rg.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_rate_groups SET name=$2,description=$3,input_ratio=$4,output_ratio=$5,cache_ratio=$6,enabled=$7 WHERE id=$1`,
		rg.ID, rg.Name, rg.Description, rg.InputRatio, rg.OutputRatio, rg.CacheRatio, rg.Enabled)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteMarketplaceRateGroup(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("rate group id required")
	}
	if id == "default" {
		return fmt.Errorf("default rate group cannot be deleted")
	}
	if err := s.ensureMarketplaceDefaultGroups(ctx); err != nil {
		return err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE marketplace_users SET rate_group_id='default' WHERE rate_group_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE marketplace_models SET rate_group_id='default',updated_at=NOW() WHERE rate_group_id=$1`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM marketplace_rate_groups WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := syncMarketplaceAbilitiesTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Quotas
func (s *Store) ListMarketplaceQuotas(ctx context.Context, userID string) ([]shared.MarketplaceQuota, error) {
	q := `SELECT q.id,q.user_id,q.model_id,q.token_limit,q.token_used,q.enabled,q.created_at,COALESCE(m.name,''),COALESCE(mu.username,'') FROM marketplace_quotas q LEFT JOIN marketplace_models m ON q.model_id=m.id LEFT JOIN marketplace_users mu ON q.user_id=mu.id`
	var rows *sql.Rows
	var err error
	if userID != "" {
		rows, err = s.pg.QueryContext(ctx, q+` WHERE q.user_id=$1 ORDER BY m.name`, userID)
	} else {
		rows, err = s.pg.QueryContext(ctx, q+` ORDER BY m.name`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceQuota
	for rows.Next() {
		var q shared.MarketplaceQuota
		if err := rows.Scan(&q.ID, &q.UserID, &q.ModelID, &q.TokenLimit, &q.TokenUsed, &q.Enabled, &q.CreatedAt, &q.ModelName, &q.Username); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) UpsertMarketplaceQuota(ctx context.Context, q shared.MarketplaceQuota) (shared.MarketplaceQuota, error) {
	q.ID = "mktq-" + randomToken()[:12]
	q.UserID = strings.TrimSpace(q.UserID)
	q.ModelID = strings.TrimSpace(q.ModelID)
	if err := validateMarketplaceQuotaValues(q); err != nil {
		return q, err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return q, err
	}
	defer tx.Rollback()
	if err := ensureMarketplaceActiveUserTx(ctx, tx, q.UserID); err != nil {
		return q, err
	}
	if err := ensureMarketplaceModelExistsTx(ctx, tx, q.ModelID); err != nil {
		return q, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO marketplace_quotas (id,user_id,model_id,token_limit,token_used,enabled,created_at) VALUES ($1,$2,$3,$4,0,$5,NOW()) ON CONFLICT (user_id,model_id) DO UPDATE SET token_limit=EXCLUDED.token_limit,enabled=EXCLUDED.enabled`,
		q.ID, q.UserID, q.ModelID, q.TokenLimit, q.Enabled)
	if err != nil {
		return q, err
	}
	return q, tx.Commit()
}

func (s *Store) DeleteMarketplaceQuota(ctx context.Context, id string) error {
	res, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_quotas WHERE id=$1`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	return ensureMarketplaceRowsAffected(res)
}

func marketplaceQuotaAllows(tokenLimit, tokenUsed int64, enabled bool, tokens int) bool {
	if !enabled {
		return false
	}
	if tokenLimit <= 0 {
		return true
	}
	return tokenUsed+int64(tokens) <= tokenLimit
}

func marketplaceQuotaDeductConditionSQL() string {
	return `enabled=true AND (token_limit<=0 OR token_used+$1<=token_limit)`
}

func marketplaceQuotaPositiveDeltaConditionSQL() string {
	return marketplaceQuotaDeductConditionSQL()
}

func marketplaceQuotaReleaseExpressionSQL() string {
	return `token_used=GREATEST(token_used-$1,0)`
}

func (s *Store) CheckMarketplaceQuotaAvailable(ctx context.Context, userID, modelName string, tokens int) (bool, error) {
	var modelID string
	err := s.pg.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE name=$1 AND enabled=true`, modelName).Scan(&modelID)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, fmt.Errorf("model not found: %s", modelName)
		}
		return false, err
	}
	var tokenLimit, tokenUsed int64
	var enabled bool
	err = s.pg.QueryRowContext(ctx, `SELECT token_limit,token_used,enabled FROM marketplace_quotas WHERE user_id=$1 AND model_id=$2`, userID, modelID).Scan(&tokenLimit, &tokenUsed, &enabled)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return marketplaceQuotaAllows(tokenLimit, tokenUsed, enabled, tokens), nil
}

func (s *Store) CheckAndDeductQuota(ctx context.Context, userID, modelName string, tokens int) (bool, error) {
	return s.ReserveMarketplaceQuota(ctx, userID, modelName, tokens)
}

func (s *Store) ReserveMarketplaceQuota(ctx context.Context, userID, modelName string, tokens int) (bool, error) {
	var modelID string
	err := s.pg.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE name=$1 AND enabled=true`, modelName).Scan(&modelID)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, fmt.Errorf("model not found: %s", modelName)
		}
		return false, err
	}
	var exists bool
	err = s.pg.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM marketplace_quotas WHERE user_id=$1 AND model_id=$2)`, userID, modelID).Scan(&exists)
	if err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	// #nosec G202 -- marketplaceQuotaDeductConditionSQL returns a fixed predicate; quota values are parameterized.
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_quotas SET token_used=token_used+$1 WHERE user_id=$2 AND model_id=$3 AND `+marketplaceQuotaDeductConditionSQL(), tokens, userID, modelID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) ReleaseMarketplaceQuotaReservation(ctx context.Context, userID, modelName string, tokens int) error {
	if tokens <= 0 {
		return nil
	}
	var modelID string
	err := s.pg.QueryRowContext(ctx, `SELECT id FROM marketplace_models WHERE name=$1 AND enabled=true`, modelName).Scan(&modelID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	// #nosec G202 -- marketplaceQuotaReleaseExpressionSQL returns a fixed SET expression; quota values are parameterized.
	_, err = s.pg.ExecContext(ctx, `UPDATE marketplace_quotas SET `+marketplaceQuotaReleaseExpressionSQL()+` WHERE user_id=$2 AND model_id=$3`, tokens, userID, modelID)
	return err
}

func (s *Store) SettleMarketplaceQuotaReservation(ctx context.Context, userID, modelName string, reservedTokens, actualTokens int) (bool, error) {
	if reservedTokens < 0 {
		reservedTokens = 0
	}
	if actualTokens < 0 {
		actualTokens = 0
	}
	delta := actualTokens - reservedTokens
	if delta == 0 {
		return true, nil
	}
	if delta < 0 {
		return true, s.ReleaseMarketplaceQuotaReservation(ctx, userID, modelName, -delta)
	}
	return s.ReserveMarketplaceQuota(ctx, userID, modelName, delta)
}

// Bills
func (s *Store) GetMarketplaceBill(ctx context.Context, userID string, year, month int) (shared.MarketplaceBill, error) {
	var b shared.MarketplaceBill
	err := s.pg.QueryRowContext(ctx, `SELECT id,user_id,year,month,total_requests,total_tokens,total_cost,detail_json,created_at,updated_at FROM marketplace_bills WHERE user_id=$1 AND year=$2 AND month=$3`, userID, year, month).
		Scan(&b.ID, &b.UserID, &b.Year, &b.Month, &b.TotalRequests, &b.TotalTokens, &b.TotalCost, &b.DetailJSON, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return b, err
	}
	return b, nil
}

func (s *Store) UpsertMarketplaceBill(ctx context.Context, b shared.MarketplaceBill) error {
	if b.ID == "" {
		b.ID = "mktb-" + randomToken()[:12]
	}
	_, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_bills (id,user_id,year,month,total_requests,total_tokens,total_cost,detail_json,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NOW(),NOW()) ON CONFLICT (user_id,year,month) DO UPDATE SET total_requests=$5,total_tokens=$6,total_cost=$7,detail_json=$8,updated_at=NOW()`,
		b.ID, b.UserID, b.Year, b.Month, b.TotalRequests, b.TotalTokens, b.TotalCost, b.DetailJSON)
	return err
}

func (s *Store) ListMarketplaceBills(ctx context.Context, userID string, year, month int) ([]shared.MarketplaceBill, error) {
	return s.ListMarketplaceBillsPaged(ctx, userID, year, month, 200, 0)
}

func (s *Store) ListMarketplaceBillsPaged(ctx context.Context, userID string, year, month, limit, offset int) ([]shared.MarketplaceBill, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	q := `SELECT b.id,b.user_id,b.year,b.month,b.total_requests,b.total_tokens,b.total_cost,b.detail_json,b.created_at,b.updated_at,COALESCE(mu.username,'') FROM marketplace_bills b LEFT JOIN marketplace_users mu ON b.user_id=mu.id`
	var args []any
	var conds []string
	if userID != "" {
		conds = append(conds, fmt.Sprintf("b.user_id=$%d", len(args)+1))
		args = append(args, userID)
	}
	if year > 0 {
		conds = append(conds, fmt.Sprintf("b.year=$%d", len(args)+1))
		args = append(args, year)
	}
	if month > 0 {
		conds = append(conds, fmt.Sprintf("b.month=$%d", len(args)+1))
		args = append(args, month)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit, offset)
	// #nosec G202 -- placeholder indexes are generated from local args length; request values are parameterized.
	q += fmt.Sprintf(" ORDER BY b.year DESC, b.month DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.pg.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceBill
	for rows.Next() {
		var b shared.MarketplaceBill
		if err := rows.Scan(&b.ID, &b.UserID, &b.Year, &b.Month, &b.TotalRequests, &b.TotalTokens, &b.TotalCost, &b.DetailJSON, &b.CreatedAt, &b.UpdatedAt, &b.Username); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func marketplaceBillDetailsSelectSQL(groupBy string) (string, string) {
	switch strings.TrimSpace(strings.ToLower(groupBy)) {
	case "key":
		return `SELECT TO_CHAR(DATE_TRUNC('day', u.created_at), 'YYYY-MM-DD') AS usage_date,u.user_id,COALESCE(mu.username,''),u.key_id,COALESCE(MAX(mk.name),''),'' AS model,'' AS channel_id,COUNT(*) AS requests,COALESCE(SUM(u.total_tokens),0),COALESCE(SUM(u.total_cost),0),COALESCE(SUM(u.total_revenue),0),COALESCE(SUM(u.total_revenue),0)-COALESCE(SUM(u.total_cost),0) FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id LEFT JOIN marketplace_keys mk ON u.key_id=mk.id`, `usage_date,u.user_id,mu.username,u.key_id`
	case "model":
		return `SELECT TO_CHAR(DATE_TRUNC('day', u.created_at), 'YYYY-MM-DD') AS usage_date,u.user_id,COALESCE(mu.username,''),'' AS key_id,'' AS key_name,u.model,'' AS channel_id,COUNT(*) AS requests,COALESCE(SUM(u.total_tokens),0),COALESCE(SUM(u.total_cost),0),COALESCE(SUM(u.total_revenue),0),COALESCE(SUM(u.total_revenue),0)-COALESCE(SUM(u.total_cost),0) FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id`, `usage_date,u.user_id,mu.username,u.model`
	default:
		return `SELECT TO_CHAR(DATE_TRUNC('day', u.created_at), 'YYYY-MM-DD') AS usage_date,u.user_id,COALESCE(mu.username,''),u.key_id,COALESCE(MAX(mk.name),''),u.model,u.channel_id,COUNT(*) AS requests,COALESCE(SUM(u.total_tokens),0),COALESCE(SUM(u.total_cost),0),COALESCE(SUM(u.total_revenue),0),COALESCE(SUM(u.total_revenue),0)-COALESCE(SUM(u.total_cost),0) FROM marketplace_usage u LEFT JOIN marketplace_users mu ON u.user_id=mu.id LEFT JOIN marketplace_keys mk ON u.key_id=mk.id`, `usage_date,u.user_id,mu.username,u.key_id,u.model,u.channel_id`
	}
}

func (s *Store) ListMarketplaceBillDetails(ctx context.Context, userID string, year, month int) ([]shared.MarketplaceBillDetail, error) {
	return s.ListMarketplaceBillDetailsPaged(ctx, userID, year, month, "", 200, 0)
}

func (s *Store) ListMarketplaceBillDetailsPaged(ctx context.Context, userID string, year, month int, groupBy string, limit, offset int) ([]shared.MarketplaceBillDetail, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	q, groupExpr := marketplaceBillDetailsSelectSQL(groupBy)
	orderExpr := `usage_date DESC,u.user_id,u.model,u.channel_id,u.key_id`
	switch strings.TrimSpace(strings.ToLower(groupBy)) {
	case "key":
		orderExpr = `usage_date DESC,u.user_id,u.key_id`
	case "model":
		orderExpr = `usage_date DESC,u.user_id,u.model`
	}
	var args []any
	var conds []string
	if strings.TrimSpace(userID) != "" {
		conds = append(conds, fmt.Sprintf("u.user_id=$%d", len(args)+1))
		args = append(args, userID)
	}
	if year > 0 {
		conds = append(conds, fmt.Sprintf("EXTRACT(YEAR FROM u.created_at)=$%d", len(args)+1))
		args = append(args, year)
	}
	if month > 0 {
		conds = append(conds, fmt.Sprintf("EXTRACT(MONTH FROM u.created_at)=$%d", len(args)+1))
		args = append(args, month)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit, offset)
	q += fmt.Sprintf(` GROUP BY %s ORDER BY %s LIMIT $%d OFFSET $%d`, groupExpr, orderExpr, len(args)-1, len(args))
	rows, err := s.pg.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceBillDetail
	for rows.Next() {
		var item shared.MarketplaceBillDetail
		if err := rows.Scan(&item.Date, &item.UserID, &item.Username, &item.KeyID, &item.KeyName, &item.Model, &item.ChannelID, &item.Requests, &item.TotalTokens, &item.TotalCost, &item.TotalRevenue, &item.Profit); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketplaceBillsForMonth(ctx context.Context, year, month int) ([]shared.MarketplaceBill, error) {
	rows, err := s.pg.QueryContext(ctx, `SELECT b.id,b.user_id,b.year,b.month,b.total_requests,b.total_tokens,b.total_cost,b.detail_json,b.created_at,b.updated_at,COALESCE(mu.username,'') FROM marketplace_bills b LEFT JOIN marketplace_users mu ON b.user_id=mu.id WHERE b.year=$1 AND b.month=$2 ORDER BY b.total_cost DESC`, year, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shared.MarketplaceBill
	for rows.Next() {
		var b shared.MarketplaceBill
		if err := rows.Scan(&b.ID, &b.UserID, &b.Year, &b.Month, &b.TotalRequests, &b.TotalTokens, &b.TotalCost, &b.DetailJSON, &b.CreatedAt, &b.UpdatedAt, &b.Username); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Additional Model methods
func (s *Store) UpdateMarketplaceModel(ctx context.Context, m shared.MarketplaceModel) error {
	m = prepareMarketplaceModelForStore(m)
	if err := validateMarketplaceModelCommercialValues(m); err != nil {
		return err
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_models IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceModelNameAvailable(ctx, tx, m.Name, m.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_models SET name=$2,display_name=$3,provider_id=$4,rate_group_id=$5,upstream_model_name=$6,aliases_json=$7,capability_tags_json=$8,input_modalities_json=$9,output_modalities_json=$10,visibility_scope=$11,default_params_json=$12,type=$13,context_length=$14,max_output_tokens=$15,supports_vision=$16,supports_function_call=$17,supports_json_mode=$18,supports_stream=$19,price_per_1k=$20,input_price_per_1k=$21,cache_write_price_per_1k=$22,cache_read_price_per_1k=$23,output_price_per_1k=$24,input_cost_per_1k=$25,cache_write_cost_per_1k=$26,cache_read_cost_per_1k=$27,output_cost_per_1k=$28,billing_unit=$29,unit_price=$30,unit_cost=$31,enabled=$32,updated_at=NOW() WHERE id=$1`,
		m.ID, m.Name, m.DisplayName, m.ProviderID, m.RateGroupID, m.UpstreamModelName, m.AliasesJSON, m.CapabilityTagsJSON, m.InputModalitiesJSON, m.OutputModalitiesJSON, m.VisibilityScope, m.DefaultParamsJSON, m.Type, m.ContextLength, m.MaxOutputTokens, m.SupportsVision, m.SupportsFunctionCall, m.SupportsJSONMode, m.SupportsStream, m.PricePer1K, m.InputPricePer1K, m.CacheWritePricePer1K, m.CacheReadPricePer1K, m.OutputPricePer1K, m.InputCostPer1K, m.CacheWriteCostPer1K, m.CacheReadCostPer1K, m.OutputCostPer1K, m.BillingUnit, m.UnitPrice, m.UnitCost, m.Enabled)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = s.SyncMarketplaceAbilities(ctx)
	return nil
}

func (s *Store) BulkUpdateMarketplaceModelsEnabled(ctx context.Context, ids []string, enabled bool) error {
	return s.BulkUpdateMarketplaceModels(ctx, ids, shared.MarketplaceModelBatchUpdate{Enabled: &enabled})
}

func (s *Store) BulkUpdateMarketplaceModels(ctx context.Context, ids []string, patch shared.MarketplaceModelBatchUpdate) error {
	if err := validateMarketplaceModelBatchCommercialValues(patch); err != nil {
		return err
	}
	ids = normalizeMarketplaceStringList(ids)
	if len(ids) == 0 {
		return nil
	}
	sets := []string{}
	args := []any{pq.Array(ids)}
	add := func(expr string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf(expr, len(args)))
	}
	if patch.Enabled != nil {
		add("enabled=$%d", *patch.Enabled)
	}
	if patch.InputPricePer1K != nil {
		add("input_price_per_1k=$%d", *patch.InputPricePer1K)
	}
	if patch.CacheWritePricePer1K != nil {
		add("cache_write_price_per_1k=$%d", *patch.CacheWritePricePer1K)
	}
	if patch.CacheReadPricePer1K != nil {
		add("cache_read_price_per_1k=$%d", *patch.CacheReadPricePer1K)
	}
	if patch.OutputPricePer1K != nil {
		add("output_price_per_1k=$%d", *patch.OutputPricePer1K)
	}
	if patch.InputCostPer1K != nil {
		add("input_cost_per_1k=$%d", *patch.InputCostPer1K)
	}
	if patch.CacheWriteCostPer1K != nil {
		add("cache_write_cost_per_1k=$%d", *patch.CacheWriteCostPer1K)
	}
	if patch.CacheReadCostPer1K != nil {
		add("cache_read_cost_per_1k=$%d", *patch.CacheReadCostPer1K)
	}
	if patch.OutputCostPer1K != nil {
		add("output_cost_per_1k=$%d", *patch.OutputCostPer1K)
	}
	if patch.UnitPrice != nil {
		add("unit_price=$%d", *patch.UnitPrice)
	}
	if patch.UnitCost != nil {
		add("unit_cost=$%d", *patch.UnitCost)
	}
	if strings.TrimSpace(patch.BillingUnit) != "" {
		add("billing_unit=$%d", normalizeMarketplaceStoreBillingUnit("", patch.BillingUnit))
	}
	if strings.TrimSpace(patch.RateGroupID) != "" {
		add("rate_group_id=$%d", strings.TrimSpace(patch.RateGroupID))
	}
	if strings.TrimSpace(patch.VisibilityScope) != "" {
		add("visibility_scope=$%d", normalizeMarketplaceStoreVisibility(patch.VisibilityScope))
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at=NOW()")
	// #nosec G202 -- sets is built only from fixed column assignments in this function; values are parameterized.
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_models SET `+strings.Join(sets, ",")+` WHERE id=ANY($1)`, args...)
	if err != nil {
		return err
	}
	rows, _ := res.RowsAffected()
	if int(rows) != len(ids) {
		return sql.ErrNoRows
	}
	_ = s.SyncMarketplaceAbilities(ctx)
	return nil
}

func (s *Store) GetMarketplaceModelByID(ctx context.Context, id string) (shared.MarketplaceModel, error) {
	var m shared.MarketplaceModel
	err := scanMarketplaceModel(s.pg.QueryRowContext(ctx, `SELECT `+marketplaceModelColumns("")+` FROM marketplace_models WHERE id=$1`, id), &m, false)
	return m, err
}

// Additional Key methods
func (s *Store) UpdateMarketplaceKey(ctx context.Context, k shared.MarketplaceKey) error {
	k.ID = strings.TrimSpace(k.ID)
	k.UserID = strings.TrimSpace(k.UserID)
	k.Name = strings.TrimSpace(k.Name)
	if k.ID == "" || k.UserID == "" {
		return fmt.Errorf("key id and user id required")
	}
	if k.Name == "" {
		return fmt.Errorf("密钥名称不能为空")
	}
	if err := validateMarketplaceKeyLimits(k); err != nil {
		return err
	}
	k.ModelAllowlist = normalizeMarketplaceStringList(k.ModelAllowlist)
	modelAllowlist, modelAllowlistJSON, err := marketplaceStringListJSONFromPayload(k.ModelAllowlist, k.ModelAllowlistJSON, "模型权限")
	if err != nil {
		return err
	}
	k.ModelAllowlist = modelAllowlist
	ipAllowlist, ipAllowlistJSON, err := marketplaceStringListJSONFromPayload(k.IPAllowlist, k.IPAllowlistJSON, "IP 白名单")
	if err != nil {
		return err
	}
	k.IPAllowlist = ipAllowlist
	var expiresAt any
	if !k.ExpiresAt.IsZero() {
		expiresAt = k.ExpiresAt
	}
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceKeyNameAvailable(ctx, tx, k.UserID, k.Name, k.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_keys SET name=$3,model_allowlist_json=$4,ip_allowlist_json=$5,token_quota=$6,rate_limit_per_min=$7,tokens_per_min=$8,expires_at=$9,enabled=$10,money_quota=$11 WHERE id=$1 AND user_id=$2`,
		k.ID, k.UserID, k.Name, modelAllowlistJSON, ipAllowlistJSON, k.TokenQuota, k.RateLimitPerMin, k.TPM, expiresAt, k.Enabled, k.MoneyQuota)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *Store) IncrementMarketplaceKeyMoneyUsed(ctx context.Context, keyID string, amount float64) error {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || amount <= 0 {
		return nil
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_keys SET money_used=money_used+$2 WHERE id=$1`, keyID, amount)
	if err != nil {
		return err
	}
	return ensureMarketplaceRowsAffected(res)
}

func (s *Store) IncrementKeyTokenUsed(ctx context.Context, keyID string, tokens int) error {
	return s.MarkMarketplaceKeyUsed(ctx, keyID, tokens, "")
}

func (s *Store) MarkMarketplaceKeyUsed(ctx context.Context, keyID string, tokens int, ip string) error {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return nil
	}
	res, err := s.pg.ExecContext(ctx, `UPDATE marketplace_keys SET token_used=token_used+$2,last_used_at=NOW(),last_used_ip=CASE WHEN $3<>'' THEN $3 ELSE last_used_ip END WHERE id=$1`, keyID, tokens, strings.TrimSpace(ip))
	if err != nil {
		return err
	}
	return ensureMarketplaceRowsAffected(res)
}

func (s *Store) CreateMarketplaceSession(ctx context.Context, session MarketplaceSession) error {
	session.TokenHash = strings.TrimSpace(session.TokenHash)
	if session.TokenHash == "" || strings.TrimSpace(session.UserID) == "" || session.ExpiresAt.IsZero() {
		return fmt.Errorf("invalid marketplace session")
	}
	_, err := s.pg.ExecContext(ctx, `INSERT INTO marketplace_sessions (token_hash,user_id,username,is_admin,expires_at,created_at) VALUES ($1,$2,$3,$4,$5,NOW()) ON CONFLICT(token_hash) DO UPDATE SET user_id=$2,username=$3,is_admin=$4,expires_at=$5`, session.TokenHash, session.UserID, session.Username, session.IsAdmin, session.ExpiresAt.UTC())
	return err
}

func (s *Store) GetMarketplaceSession(ctx context.Context, tokenHash string) (MarketplaceSession, error) {
	var session MarketplaceSession
	now := time.Now().UTC()
	err := s.pg.QueryRowContext(ctx, `SELECT token_hash,user_id,username,is_admin,expires_at,created_at FROM marketplace_sessions WHERE token_hash=$1 AND expires_at>$2`, strings.TrimSpace(tokenHash), now).Scan(&session.TokenHash, &session.UserID, &session.Username, &session.IsAdmin, &session.ExpiresAt, &session.CreatedAt)
	return session, err
}

func (s *Store) DeleteMarketplaceSession(ctx context.Context, tokenHash string) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_sessions WHERE token_hash=$1`, strings.TrimSpace(tokenHash))
	return err
}

func (s *Store) CleanupMarketplaceSessions(ctx context.Context, olderThan time.Time) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_sessions WHERE expires_at < $1`, olderThan.UTC())
	return err
}

func (s *Store) MarketplaceKeyTokensUsedSince(ctx context.Context, keyID string, since time.Time) (int64, error) {
	var used int64
	err := s.pg.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_tokens),0) FROM marketplace_usage WHERE key_id=$1 AND created_at >= $2`, keyID, since).Scan(&used)
	return used, err
}

func marketplaceRateWindowStart(now time.Time) time.Time {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.UTC().Truncate(time.Minute)
}

func MarketplaceRateWindowScope(kind, id string) string {
	kind = strings.TrimSpace(kind)
	id = strings.TrimSpace(id)
	if kind == "" || id == "" {
		return ""
	}
	return kind + ":" + id
}

func (s *Store) ReserveMarketplaceRateLimit(ctx context.Context, scope string, perMin int, now time.Time) (bool, error) {
	scope = strings.TrimSpace(scope)
	if perMin <= 0 {
		return true, nil
	}
	if scope == "" {
		return false, fmt.Errorf("rate limit scope required")
	}
	windowStart := marketplaceRateWindowStart(now)
	var requests int
	err := s.pg.QueryRowContext(ctx, `WITH reserved AS (
		INSERT INTO marketplace_rate_windows (scope,window_start,requests,updated_at)
		VALUES ($1,$2,1,NOW())
		ON CONFLICT (scope,window_start) DO UPDATE
		SET requests=marketplace_rate_windows.requests+1,updated_at=NOW()
		WHERE marketplace_rate_windows.requests < $3
		RETURNING requests
	)
	SELECT requests FROM reserved`, scope, windowStart, perMin).Scan(&requests)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return requests <= perMin, nil
}

func (s *Store) CleanupMarketplaceRateWindows(ctx context.Context, olderThan time.Time) error {
	_, err := s.pg.ExecContext(ctx, `DELETE FROM marketplace_rate_windows WHERE window_start < $1`, olderThan.UTC())
	return err
}

func (s *Store) GetMarketplaceKeyWithQuota(ctx context.Context, keyValue string) (shared.MarketplaceKey, error) {
	return s.GetMarketplaceKeyByValue(ctx, keyValue)
}

// Additional Provider method
func (s *Store) UpdateMarketplaceProvider(ctx context.Context, p shared.MarketplaceProvider) error {
	p.Name = strings.TrimSpace(p.Name)
	tx, err := s.pg.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE marketplace_providers IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := ensureMarketplaceProviderNameAvailable(ctx, tx, p.Name, p.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE marketplace_providers SET name=$2,type=$3,base_url=$4,api_key=$5,enabled=$6 WHERE id=$1`,
		p.ID, p.Name, p.Type, p.BaseURL, p.APIKey, p.Enabled)
	if err != nil {
		return err
	}
	if err := ensureMarketplaceRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}
