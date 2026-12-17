package tracker

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// FuzzAnnounceHandler posts arbitrary bodies to the tracker's
// /announce endpoint — the one HTTP surface any internet peer can
// reach. It must never panic, must always answer with a JSON body
// and a sane status, and a 200 response must decode as a Response
// whose peer list never contains duplicates.
func FuzzAnnounceHandler(f *testing.F) {
	root := strings.Repeat("ab", 32)
	f.Add([]byte(`{"root_hash":"` + root + `","addr":"127.0.0.1:6881","event":"started","complete":true}`))
	f.Add([]byte(`{"root_hash":"` + root + `"}`))
	f.Add([]byte(`{"root_hash":"nope"}`))
	f.Add([]byte(`{"root_hash":"` + root + `","addr":"bad addr","event":"exploded"}`))
	f.Add([]byte(`{"unknown":1}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, body []byte) {
		reg := NewRegistry(time.Minute, 30*time.Second)
		req := httptest.NewRequest(http.MethodPost, "/announce", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		Handler(reg).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest &&
			rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unexpected status %d for body %q", rec.Code, body)
		}
		if !json.Valid(rec.Body.Bytes()) {
			t.Fatalf("status %d with non-JSON body %q", rec.Code, rec.Body.String())
		}
		if rec.Code == http.StatusOK {
			var resp Response
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("200 body does not decode as Response: %v", err)
			}
			seen := map[string]bool{}
			for _, p := range resp.Peers {
				if seen[p] {
					t.Fatalf("duplicate peer %q in response", p)
				}
				seen[p] = true
			}
		}
	})
}
