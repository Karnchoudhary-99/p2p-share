package tracker

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const rootA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const rootB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func announce(t *testing.T, r *Registry, a Announce) Response {
	t.Helper()
	resp, err := r.Announce(a)
	if err != nil {
		t.Fatalf("Announce(%+v): %v", a, err)
	}
	return resp
}

func TestAnnounceDiscoversOtherPeers(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	resp := announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Event: EventStarted, Complete: true})
	if len(resp.Peers) != 0 || resp.Complete != 1 || resp.Incomplete != 0 {
		t.Fatalf("first announce = %+v, want no peers, 1 complete", resp)
	}
	if resp.IntervalSeconds != 10 {
		t.Fatalf("interval = %d, want 10", resp.IntervalSeconds)
	}
	resp = announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6882", Event: EventStarted})
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("second announce peers = %v, want [127.0.0.1:6881]", resp.Peers)
	}
	if resp.Complete != 1 || resp.Incomplete != 1 {
		t.Fatalf("counts = %d/%d, want 1/1", resp.Complete, resp.Incomplete)
	}
	// A refresh never returns the announcer itself.
	resp = announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true})
	for _, p := range resp.Peers {
		if p == "127.0.0.1:6881" {
			t.Fatalf("announcer received itself in %v", resp.Peers)
		}
	}
}

func TestQueryOnlyAnnounceRegistersNothing(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true})
	resp := announce(t, r, Announce{RootHash: rootA}) // leecher query
	if len(resp.Peers) != 1 {
		t.Fatalf("query peers = %v, want the seeder", resp.Peers)
	}
	if swarms, peers := r.Stats(); swarms != 1 || peers != 1 {
		t.Fatalf("stats = %d swarms %d peers, want 1/1", swarms, peers)
	}
	// Querying an unknown swarm creates no state.
	resp = announce(t, r, Announce{RootHash: rootB})
	if len(resp.Peers) != 0 {
		t.Fatalf("unknown swarm peers = %v, want none", resp.Peers)
	}
	if swarms, _ := r.Stats(); swarms != 1 {
		t.Fatalf("swarms = %d after unknown query, want 1", swarms)
	}
}

func TestSwarmsAreIsolatedByRootHash(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true})
	resp := announce(t, r, Announce{RootHash: rootB, Addr: "127.0.0.1:6882", Complete: true})
	if len(resp.Peers) != 0 {
		t.Fatalf("root B saw root A peers: %v", resp.Peers)
	}
	// Upper-case root hashes normalise into the same swarm.
	resp = announce(t, r, Announce{RootHash: strings.ToUpper(rootA)})
	if len(resp.Peers) != 1 {
		t.Fatalf("upper-case root query peers = %v, want 1", resp.Peers)
	}
}

func TestStoppedRemovesPeer(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true})
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Event: EventStopped})
	resp := announce(t, r, Announce{RootHash: rootA})
	if len(resp.Peers) != 0 || resp.Complete != 0 {
		t.Fatalf("after stopped: %+v, want empty swarm", resp)
	}
	if swarms, peers := r.Stats(); swarms != 0 || peers != 0 {
		t.Fatalf("stats = %d/%d, want 0/0", swarms, peers)
	}
	// Stopping twice (or never starting) is not an error.
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Event: EventStopped})
}

func TestEntriesExpireWithoutRefresh(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	now := time.Unix(1_700_000_000, 0)
	r.now = func() time.Time { return now }
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true})
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6882", Complete: true})

	now = now.Add(50 * time.Second)
	announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:6881", Complete: true}) // refresh one
	now = now.Add(30 * time.Second)                                                   // 6882 now past TTL, 6881 fresh
	resp := announce(t, r, Announce{RootHash: rootA})
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("peers after expiry = %v, want only the refreshed peer", resp.Peers)
	}
}

func TestAnnounceValidation(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	bad := []Announce{
		{RootHash: "xyz"},
		{RootHash: strings.Repeat("a", 63)},
		{RootHash: rootA, Addr: "no-port"},
		{RootHash: rootA, Addr: ":6881"},
		{RootHash: rootA, Addr: "127.0.0.1:0"},
		{RootHash: rootA, Addr: "127.0.0.1:70000"},
		{RootHash: rootA, Addr: "127.0.0.1:http"},
		{RootHash: rootA, Addr: "bad host:6881"},
		{RootHash: rootA, Addr: "127.0.0.1:6881", Event: Event("paused")},
	}
	for _, a := range bad {
		if _, err := r.Announce(a); err == nil {
			t.Errorf("Announce(%+v) succeeded, want error", a)
		}
	}
	if swarms, peers := r.Stats(); swarms != 0 || peers != 0 {
		t.Fatalf("invalid announces created state: %d/%d", swarms, peers)
	}
}

func TestSwarmCapAndResponseCap(t *testing.T) {
	r := NewRegistry(time.Minute, 10*time.Second)
	for i := 0; i < MaxPeersPerSwarm; i++ {
		announce(t, r, Announce{RootHash: rootA, Addr: fmt.Sprintf("127.0.0.1:%d", 10000+i), Complete: true})
	}
	if _, err := r.Announce(Announce{RootHash: rootA, Addr: "127.0.0.1:40000"}); err == nil {
		t.Fatal("announce beyond swarm cap succeeded")
	}
	// An existing peer may still refresh while the swarm is full.
	resp := announce(t, r, Announce{RootHash: rootA, Addr: "127.0.0.1:10000", Complete: true})
	if len(resp.Peers) != MaxPeersReturned {
		t.Fatalf("returned %d peers, want cap %d", len(resp.Peers), MaxPeersReturned)
	}
}
