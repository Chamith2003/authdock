package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestRoutingConfig(t *testing.T) {
	env := environment{"DB_NAME": "example", "DB_PORT": "49151", "ROUTING_DB_USER": "sample_router", "ROUTING_DB_PASSWORD": "synthetic"}
	c, err := loadRouting(env.lookup)
	if err != nil || c.MaxConns != 2 || c.ConnectTimeout != 3*time.Second || c.AcquireTimeout != time.Second || c.QueryTimeout != 2*time.Second {
		t.Fatal("unexpected defaults")
	}
	for _, tc := range []struct{ k, v string }{
		{"DB_NAME", ""}, {"DB_PORT", "0"}, {"DB_PORT", "65536"}, {"ROUTING_DB_USER", ""},
		{"ROUTING_DB_USER", "authdock_runtime"}, {"ROUTING_DB_USER", "postgres"}, {"ROUTING_DB_USER", "authdock_test_router"},
		{"ROUTING_DB_USER", "invalid role"}, {"ROUTING_DB_PASSWORD", " "}, {"DB_PASSWORD", "synthetic"},
		{"ROUTING_DB_MAX_CONNS", "0"}, {"ROUTING_DB_MAX_CONNS", "11"},
		{"ROUTING_DB_CONNECT_TIMEOUT", "-1s"}, {"ROUTING_DB_CONNECT_TIMEOUT", "11s"},
		{"ROUTING_DB_ACQUIRE_TIMEOUT", "0s"}, {"ROUTING_DB_ACQUIRE_TIMEOUT", "11s"},
		{"ROUTING_DB_QUERY_TIMEOUT", "bad"}, {"ROUTING_DB_QUERY_TIMEOUT", "11s"},
	} {
		before, ok := env[tc.k]
		env[tc.k] = tc.v
		if c, err := loadRouting(env.lookup); err == nil || strings.Contains(err.Error(), "synthetic") || c != (Routing{}) {
			t.Fatalf("unsafe configuration for %s", tc.k)
		}
		if ok {
			env[tc.k] = before
		} else {
			delete(env, tc.k)
		}
	}
	env["ROUTING_DB_MAX_CONNS"] = "10"
	env["ROUTING_DB_QUERY_TIMEOUT"] = "10s"
	env["ROUTING_DB_ACQUIRE_TIMEOUT"] = "10ms"
	if c, err := loadRouting(env.lookup); err != nil || c.MaxConns != 10 || c.AcquireTimeout != 10*time.Millisecond || c.QueryTimeout != 10*time.Second {
		t.Fatal("valid overrides rejected")
	}
}

func TestRoutingRedaction(t *testing.T) {
	c := Routing{Name: "sample", User: "test_router", Password: "synthetic-" + t.Name()}
	for _, v := range []any{c, &c} {
		var out bytes.Buffer
		fmt.Fprintf(&out, "%v %+v %#v %v", v, v, v, fmt.Errorf("context %v", v))
		for _, h := range []slog.Handler{slog.NewTextHandler(&out, nil), slog.NewJSONHandler(&out, nil)} {
			slog.New(h).Info("configuration", "value", v)
		}
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal("marshal failed")
		}
		out.Write(data)
		if strings.Contains(out.String(), c.Password) {
			t.Fatal("routing credential disclosed")
		}
	}
}
