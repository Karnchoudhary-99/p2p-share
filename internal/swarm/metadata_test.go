package swarm

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// recvMetadata reads past bitfield/state messages until the metadata
// answer arrives.
func recvMetadata(t *testing.T, c *peer.Conn) []byte {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		msg, err := c.Recv()
		if err != nil {
			t.Fatalf("waiting for metadata: %v", err)
		}
		if msg.Type == peer.MsgMetadata {
			data, err := msg.Metadata()
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
	}
}

func TestNodeServesManifestOnMetadataRequest(t *testing.T) {
	data := fixtureData(5000)
	m, src := fixtureManifest(t, data, 1024)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	c := dialRaw(t, addr, m)
	if err := c.SendMetadataRequest(); err != nil {
		t.Fatal(err)
	}
	got, err := manifest.Decode(recvMetadata(t, c))
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash || len(got.Pieces) != len(m.Pieces) {
		t.Fatalf("served manifest root %s, want %s", got.RootHash, m.RootHash)
	}
}

func TestMetadataRequestsAreBoundedPerConnection(t *testing.T) {
	data := fixtureData(2000)
	m, src := fixtureManifest(t, data, 1024)
	addr := serve(t, fixtureNode(t, m, src, nil))

	c := dialRaw(t, addr, m)
	for i := 0; i < maxMetadataPerConn; i++ {
		if err := c.SendMetadataRequest(); err != nil {
			t.Fatal(err)
		}
		recvMetadata(t, c)
	}
	// One past the bound: the node hangs up instead of serving again.
	if err := c.SendMetadataRequest(); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		msg, err := c.Recv()
		if err != nil {
			return // disconnected, as required
		}
		if msg.Type == peer.MsgMetadata {
			t.Fatal("metadata served past the per-connection bound")
		}
	}
}

func TestFetchManifestFromSeeder(t *testing.T) {
	data := fixtureData(5000)
	m, src := fixtureManifest(t, data, 1024)
	addr := serve(t, fixtureNode(t, m, src, nil))

	got, err := FetchManifest(context.Background(), m.RootHash, []string{addr}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash || len(got.Pieces) != len(m.Pieces) || got.Name != m.Name {
		t.Fatalf("fetched %+v, want root %s", got, m.RootHash)
	}
}

func TestFetchManifestSkipsDeadAndWrongSwarmPeers(t *testing.T) {
	data := fixtureData(3000)
	m, src := fixtureManifest(t, data, 1024)
	other, otherSrc := fixtureManifest(t, fixtureData(1111), 1024)
	good := serve(t, fixtureNode(t, m, src, nil))
	wrongSwarm := serve(t, fixtureNode(t, other, otherSrc, nil))

	// A dead address and a peer for another swarm come first; the
	// fetch must fall through both to the real seeder.
	got, err := FetchManifest(context.Background(), m.RootHash,
		[]string{"127.0.0.1:1", wrongSwarm, good}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash {
		t.Fatalf("fetched root %s, want %s", got.RootHash, m.RootHash)
	}

	if _, err := FetchManifest(context.Background(), m.RootHash, nil, time.Second); err == nil {
		t.Fatal("fetch with no peers succeeded")
	}
	if _, err := FetchManifest(context.Background(), "not-hex", []string{good}, time.Second); err == nil {
		t.Fatal("fetch with bad root hash succeeded")
	}
}

// lyingMetadataPeer handshakes for rootHash but answers the metadata
// request with a different manifest — the substitution a magnet
// leecher must never accept.
func lyingMetadataPeer(t *testing.T, rootHash string, serve *manifest.Manifest) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				root, _ := peer.RootHashFromHex(rootHash)
				id, _ := peer.NewPeerID()
				c, err := peer.ExchangeHandshake(raw, root, id, 5*time.Second)
				if err != nil {
					return
				}
				defer c.Close()
				msg, err := c.Recv()
				if err != nil || msg.Type != peer.MsgMetadataRequest {
					return
				}
				data, _ := serve.Encode()
				_ = c.SendMetadata(data)
				time.Sleep(100 * time.Millisecond)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestFetchManifestRejectsSubstitutedManifest(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(3000), 1024)
	other, _ := fixtureManifest(t, fixtureData(2222), 1024)
	liar := lyingMetadataPeer(t, m.RootHash, other)
	good := serve(t, fixtureNode(t, m, src, nil))

	if _, err := FetchManifest(context.Background(), m.RootHash, []string{liar}, 5*time.Second); err == nil {
		t.Fatal("substituted manifest accepted")
	}
	got, err := FetchManifest(context.Background(), m.RootHash, []string{liar, good}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash {
		t.Fatalf("fetched root %s, want %s", got.RootHash, m.RootHash)
	}
}
