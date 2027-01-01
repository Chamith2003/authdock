// Package config validates the API's process environment before startup.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	OwnerInvitationTTL time.Duration
	HTTPPort           int
	DB                 Database
}

type Database struct {
	Name           string
	Password       string
	Port           int
	MaxConns       int32
	ConnectTimeout time.Duration
	PingTimeout    time.Duration
}

var databaseName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// Load returns errors safe to log. Never include supplied values in errors.
func Load() (Config, error) {
	return load(os.LookupEnv)
}

func load(lookup func(string) (string, bool)) (Config, error) {
	value := func(key, fallback string) string {
		if v, ok := lookup(key); ok {
			return v
		}
		return fallback
	}
	var cfg Config
	cfg.DB.Password = value("DB_PASSWORD", "")
	if strings.TrimSpace(cfg.DB.Password) == "" {
		return Config{}, errors.New("DB_PASSWORD is required for authdock_runtime")
	}
	cfg.DB.Name = value("DB_NAME", "authdock_dev")
	if !databaseName.MatchString(cfg.DB.Name) {
		return Config{}, errors.New("DB_NAME must be a simple database identifier of 1 to 63 characters")
	}
	var err error
	cfg.HTTPPort, err = positiveInt("HTTP_PORT", value("HTTP_PORT", "8080"), 65535)
	if err != nil {
		return Config{}, err
	}
	cfg.DB.Port, err = positiveInt("DB_PORT", value("DB_PORT", "5432"), 65535)
	if err != nil {
		return Config{}, err
	}
	if cfg.HTTPPort == cfg.DB.Port {
		return Config{}, errors.New("HTTP_PORT and DB_PORT must be different")
	}
	maxConns, err := positiveInt("DB_MAX_CONNS", value("DB_MAX_CONNS", "5"), 100)
	if err != nil {
		return Config{}, err
	}
	cfg.DB.MaxConns = int32(maxConns)
	cfg.DB.ConnectTimeout, err = time.ParseDuration(value("DB_CONNECT_TIMEOUT", "3s"))
	if err != nil || cfg.DB.ConnectTimeout <= 0 || cfg.DB.ConnectTimeout > 10*time.Second {
		return Config{}, errors.New("DB_CONNECT_TIMEOUT must be a positive duration up to 10s")
	}
	// Keep readiness within the HTTP server's write deadline.
	cfg.DB.PingTimeout, err = time.ParseDuration(value("DB_PING_TIMEOUT", "2s"))
	if err != nil || cfg.DB.PingTimeout <= 0 || cfg.DB.PingTimeout > 5*time.Second {
		return Config{}, errors.New("DB_PING_TIMEOUT must be a positive duration up to 5s")
	}
	cfg.OwnerInvitationTTL, err = time.ParseDuration(value("OWNER_INVITATION_TTL", "24h"))
	if err != nil || cfg.OwnerInvitationTTL < time.Second || cfg.OwnerInvitationTTL > 7*24*time.Hour || cfg.OwnerInvitationTTL%time.Second != 0 {
		return Config{}, errors.New("OWNER_INVITATION_TTL must be whole seconds from 1s through 168h")
	}
	return cfg, nil
}

func positiveInt(key, raw string, max int) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max {
		return 0, fmt.Errorf("%s must be an integer from 1 to %d", key, max)
	}
	return n, nil
}
