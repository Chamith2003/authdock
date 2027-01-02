package config

import (
	"errors"
	"os"
	"strings"
	"time"
)

// Routing is opt-in. Only a routing consumer calls LoadRouting.
// Never log configuration structs.
type Routing struct {
	Name, User                                   string
	Password                                     string `json:"-"`
	Port                                         int
	MaxConns                                     int32
	ConnectTimeout, AcquireTimeout, QueryTimeout time.Duration
}

func LoadRouting() (Routing, error) { return loadRouting(os.LookupEnv) }

func loadRouting(lookup func(string) (string, bool)) (Routing, error) {
	get := func(name, fallback string) string {
		if v, ok := lookup(name); ok {
			return v
		}
		return fallback
	}
	cfg := Routing{Name: get("DB_NAME", ""), User: get("ROUTING_DB_USER", ""), Password: get("ROUTING_DB_PASSWORD", "")}
	if cfg.Password != "" && cfg.Password == get("DB_PASSWORD", "") {
		return Routing{}, errors.New("ROUTING_DB_PASSWORD must differ from DB_PASSWORD")
	}
	var err error
	cfg.Port, err = positiveInt("DB_PORT", get("DB_PORT", ""), 65535)
	if err != nil {
		return Routing{}, err
	}
	n, err := positiveInt("ROUTING_DB_MAX_CONNS", get("ROUTING_DB_MAX_CONNS", "2"), 10)
	if err != nil {
		return Routing{}, err
	}
	cfg.MaxConns = int32(n)
	// A parse error yields zero, rejected by Validate along with non-positive values.
	cfg.ConnectTimeout, _ = time.ParseDuration(get("ROUTING_DB_CONNECT_TIMEOUT", "3s"))
	cfg.AcquireTimeout, _ = time.ParseDuration(get("ROUTING_DB_ACQUIRE_TIMEOUT", "1s"))
	cfg.QueryTimeout, _ = time.ParseDuration(get("ROUTING_DB_QUERY_TIMEOUT", "2s"))
	if err := cfg.Validate(); err != nil {
		return Routing{}, err
	}
	return cfg, nil
}

// Validate also guards configurations supplied directly by a composition root.
func (c Routing) Validate() error {
	switch {
	case !databaseName.MatchString(c.Name):
		return errors.New("invalid routing DB_NAME")
	case c.Port < 1 || c.Port > 65535:
		return errors.New("invalid routing DB_PORT")
	case !databaseName.MatchString(c.User) || c.User == "postgres" || c.User == "authdock_runtime" || c.User == "authdock_router" ||
		(strings.HasPrefix(c.User, "authdock_test_") && (c.User != "authdock_test_router" || c.Name != "authdock_tx_test")):
		return errors.New("a dedicated ROUTING_DB_USER is required")
	case strings.TrimSpace(c.Password) == "":
		return errors.New("ROUTING_DB_PASSWORD is required")
	case c.MaxConns < 1 || c.MaxConns > 10:
		return errors.New("ROUTING_DB_MAX_CONNS must be 1 to 10")
	case c.ConnectTimeout <= 0 || c.ConnectTimeout > 10*time.Second:
		return errors.New("invalid ROUTING_DB_CONNECT_TIMEOUT")
	case c.AcquireTimeout <= 0 || c.AcquireTimeout > 10*time.Second:
		return errors.New("invalid ROUTING_DB_ACQUIRE_TIMEOUT")
	case c.QueryTimeout <= 0 || c.QueryTimeout > 10*time.Second:
		return errors.New("invalid ROUTING_DB_QUERY_TIMEOUT")
	}
	return nil
}

func (Routing) String() string                 { return "[routing configuration]" }
func (v Routing) GoString() string             { return v.String() }
func (v Routing) MarshalText() ([]byte, error) { return []byte(v.String()), nil }
