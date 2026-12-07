package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sidimam/unraid-gateway/internal/auth"
	"github.com/sidimam/unraid-gateway/internal/config"
)

func summaryServer(token string) *Server {
	s := &Server{cfg: config.Config{PostureToken: token, UserAuth: "optional", MaxLoginAttempts: 2, LoginLockout: time.Minute, SessionTTL: time.Hour},
		sessions: auth.NewStore(nil, time.Hour, 2, time.Minute)}
	s.handler = http.NewServeMux()
	return s
}

func summary(s *Server, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/sicurezza/riepilogo", nil)
	req.RemoteAddr = "192.168.0.50:1234"
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	s.handlePostureSummary(rec, req)
	return rec
}

func TestPostureSummaryOffWithoutToken(t *testing.T) {
	if rec := summary(summaryServer(""), "Bearer x"); rec.Code != http.StatusNotFound {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestPostureSummaryNumbersOnly(t *testing.T) {
	rec := summary(summaryServer("tok"), "Bearer tok")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %v", rec.Code, rec.Header())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := []string{"app", "versione", "punteggio", "livello", "ok", "attenzione", "problemi", "quando"}
	if len(body) != len(want) {
		t.Fatalf("unexpected fields: %v", body)
	}
	for _, k := range want {
		if _, ok := body[k]; !ok {
			t.Fatalf("missing %s: %v", k, body)
		}
	}
	if l := body["livello"]; l != "alto" && l != "medio" && l != "basso" {
		t.Fatalf("livello %v", l)
	}
}

func TestPostureSummaryWrongTokenLocksOut(t *testing.T) {
	s := summaryServer("tok")
	for _, h := range []string{"Bearer nope", ""} {
		if rec := summary(s, h); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%q: got %d", h, rec.Code)
		}
	}
	if rec := summary(s, "Bearer tok"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after 2 failures: got %d", rec.Code)
	}
}
