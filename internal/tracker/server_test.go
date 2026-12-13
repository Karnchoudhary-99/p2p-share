package tracker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func postAnnounce(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/announce", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAnnounceOverHTTP(t *testing.T) {
	h := Handler(NewRegistry(time.Minute, 10*time.Second))
	rec := postAnnounce(t, h, `{"root_hash":"`+rootA+`","addr":"127.0.0.1:6881","event":"started","complete":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("seeder announce status %d: %s", rec.Code, rec.Body)
	}
	rec = postAnnounce(t, h, `{"root_hash":"`+rootA+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("query announce status %d: %s", rec.Code, rec.Body)
	}
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" || resp.Complete != 1 {
		t.Fatalf("query response = %+v", resp)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
}

func TestAnnounceRejectsBadRequests(t *testing.T) {
	h := Handler(NewRegistry(time.Minute, 10*time.Second))
	cases := map[string]string{
		"not json":        `{`,
		"unknown field":   `{"root_hash":"` + rootA + `","surprise":1}`,
		"two objects":     `{"root_hash":"` + rootA + `"} {"root_hash":"` + rootA + `"}`,
		"bad root":        `{"root_hash":"nope"}`,
		"bad addr":        `{"root_hash":"` + rootA + `","addr":"x"}`,
		"bad event":       `{"root_hash":"` + rootA + `","event":"paused"}`,
		"oversized body":  `{"root_hash":"` + rootA + `","addr":"` + strings.Repeat("a", 9000) + `:6881"}`,
		"wrong json type": `{"root_hash":42}`,
	}
	for name, body := range cases {
		rec := postAnnounce(t, h, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, rec.Code, rec.Body)
		}
		var e map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e["error"] == "" {
			t.Errorf("%s: body %q is not an error object", name, rec.Body)
		}
	}
}

func TestMethodAndHealth(t *testing.T) {
	h := Handler(NewRegistry(time.Minute, 10*time.Second))
	req := httptest.NewRequest(http.MethodGet, "/announce", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET /announce = %d allow %q", rec.Code, rec.Header().Get("Allow"))
	}

	postAnnounce(t, h, `{"root_hash":"`+rootA+`","addr":"127.0.0.1:6881","complete":true}`)
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status %d", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health["status"] != "ok" || health["swarms"] != float64(1) || health["peers"] != float64(1) {
		t.Fatalf("healthz = %v", health)
	}
}
