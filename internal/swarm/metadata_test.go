package swarm

import (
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
