package config

import (
	"strings"
	"testing"
	"time"
)

type environment map[string]string

func (e environment) lookup(key string) (string, bool) {
	value, ok := e[key]
	return value, ok
}

func TestDefaultsAndOverrides(t *testing.T) {
	env := environment{"DB_PASSWORD": " test @:/ ' "}
	cfg, err := load(env.lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OwnerInvitationTTL != 24*time.Hour || cfg.HTTPPort != 8080 || cfg.DB.Name != "authdock_dev" || cfg.DB.Port != 5432 ||
		cfg.DB.Password != env["DB_PASSWORD"] || cfg.DB.MaxConns != 5 ||
		cfg.DB.ConnectTimeout != 3*time.Second || cfg.DB.PingTimeout != 2*time.Second {
		t.Fatal("unexpected defaults or password changed")
	}
	env = environment{
		"OWNER_INVITATION_TTL": "30m",
		"DB_PASSWORD":          "test", "DB_NAME": "authdock_test", "DB_MAX_CONNS": "1",
		"HTTP_PORT": "8081", "DB_PORT": "55432", "DB_CONNECT_TIMEOUT": "5s", "DB_PING_TIMEOUT": "250ms",
	}
	cfg, err = load(env.lookup)
	if err != nil || cfg.OwnerInvitationTTL != 30*time.Minute || cfg.HTTPPort != 8081 || cfg.DB.Name != "authdock_test" || cfg.DB.Port != 55432 ||
		cfg.DB.MaxConns != 1 || cfg.DB.ConnectTimeout != 5*time.Second || cfg.DB.PingTimeout != 250*time.Millisecond {
		t.Fatal("valid overrides failed")
	}
}

func TestInvalidEnvironment(t *testing.T) {
	if _, err := load(environment{}.lookup); err == nil || !strings.Contains(err.Error(), "DB_PASSWORD") {
		t.Fatal("missing password must prevent startup")
	}
	for _, tt := range []struct{ key, value string }{
		{"DB_PASSWORD", "  "}, {"DB_NAME", ""}, {"DB_NAME", "name other=secret"},
		{"HTTP_PORT", "0"}, {"HTTP_PORT", "5432"}, {"DB_PORT", "65536"}, {"DB_PORT", "secret"},
		{"DB_MAX_CONNS", "-1"}, {"DB_MAX_CONNS", "101"}, {"DB_MAX_CONNS", ""},
		{"DB_CONNECT_TIMEOUT", "0s"}, {"DB_CONNECT_TIMEOUT", "11s"}, {"DB_CONNECT_TIMEOUT", "secret"},
		{"DB_PING_TIMEOUT", "-1s"}, {"DB_PING_TIMEOUT", "6s"}, {"DB_PING_TIMEOUT", "1"},
		{"OWNER_INVITATION_TTL", "secret"}, {"OWNER_INVITATION_TTL", "0s"},
		{"OWNER_INVITATION_TTL", "1.5s"}, {"OWNER_INVITATION_TTL", "169h"},
	} {
		env := environment{"DB_PASSWORD": "secret"}
		env[tt.key] = tt.value
		_, err := load(env.lookup)
		if err == nil || !strings.Contains(err.Error(), tt.key) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s must return a safe validation error", tt.key)
		}
	}
}
