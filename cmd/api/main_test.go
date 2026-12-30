package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLiveness(t *testing.T) {
	mux := routes(func(context.Context) error {
		t.Fatal("liveness or unknown route contacted PostgreSQL")
		return nil
	}, time.Second, slog.Default())
	for _, tt := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/healthz", 200}, {"POST", "/healthz", 405}, {"GET", "/v1/tenants/t1/me", 404}, {"GET", "/v1/me", 404},
		{"POST", "/v1/tenants", 404},
		{"GET", "/v1/tenants/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 404},
		{"PATCH", "/v1/tenants/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 404},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.status {
			t.Fatalf("%s %s: got %d", tt.method, tt.path, w.Code)
		}
		if tt.status == 200 && w.Body.String() != "{\"status\":\"ok\"}\n" {
			t.Fatal("unexpected body")
		}
	}
}

func TestReadinessRecovery(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	calls := 0
	mux := routes(func(ctx context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("driver details: sensitive-value")
		}
		return nil
	}, time.Second, log)
	for _, tt := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/readyz", 503, "{\"status\":\"unavailable\"}\n"},
		{"GET", "/healthz", 200, "{\"status\":\"ok\"}\n"},
		{"GET", "/readyz", 200, "{\"status\":\"ready\"}\n"},
		{"POST", "/readyz", 405, ""},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.status || (tt.body != "" && (w.Body.String() != tt.body || w.Header().Get("Content-Type") != "application/json")) {
			t.Fatalf("%s %s returned unexpected status or body", tt.method, tt.path)
		}
	}
	if calls != 2 || strings.Contains(logs.String(), "sensitive-value") {
		t.Fatal("unexpected ping count or driver error leaked")
	}
}

func TestReadinessDeadline(t *testing.T) {
	mux := routes(func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		<-ctx.Done()
		return ctx.Err()
	}, 10*time.Millisecond, slog.New(slog.DiscardHandler))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal("timeout must return 503")
	}
}

func TestGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // Trigger shutdown during this request.
		_, _ = io.WriteString(w, "complete")
	})
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, handler, slog.New(slog.DiscardHandler)) }()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "complete" {
		t.Fatal("response interrupted during shutdown")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop")
	}
}
