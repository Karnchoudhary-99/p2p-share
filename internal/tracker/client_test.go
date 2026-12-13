package tracker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientRoundTrip(t *testing.T) {
	srv := httptest.NewServer(Handler(NewRegistry(time.Minute, 10*time.Second)))
	defer srv.Close()

	seeder, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seeder.Announce(context.Background(), Announce{
		RootHash: rootA, Addr: "127.0.0.1:6881", Event: EventStarted, Complete: true,
	}); err != nil {
		t.Fatal(err)
	}

	// A trailing /announce on the base URL is accepted.
	leecher, err := NewClient(srv.URL + "/announce")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := leecher.Announce(context.Background(), Announce{RootHash: rootA})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("discovered peers = %v", resp.Peers)
	}
}

func TestClientRejectsBadURLs(t *testing.T) {
	for _, u := range []string{"", "127.0.0.1:6969", "ftp://example.com", "http://", "://x"} {
		if _, err := NewClient(u); err == nil {
			t.Errorf("NewClient(%q) succeeded, want error", u)
		}
	}
}

func TestClientSurfacesTrackerError(t *testing.T) {
	srv := httptest.NewServer(Handler(NewRegistry(time.Minute, 10*time.Second)))
	defer srv.Close()
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Announce(context.Background(), Announce{RootHash: rootA, Addr: "not-an-addr"})
	if err == nil || !strings.Contains(err.Error(), "addr") {
		t.Fatalf("err = %v, want tracker addr error", err)
	}
	if _, err := c.Announce(context.Background(), Announce{RootHash: "nope"}); err == nil {
		t.Fatal("bad root hash accepted client-side")
	}
}

func TestClientFiltersUndialablePeers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"peers":["127.0.0.1:6881","evil","10.0.0.1:99999",":6881"],"interval_seconds":30,"complete":1,"incomplete":0}`))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Announce(context.Background(), Announce{RootHash: rootA})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("filtered peers = %v, want only the dialable one", resp.Peers)
	}
}
