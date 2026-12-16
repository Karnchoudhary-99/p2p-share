package swarm

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// waitInbound polls until the node's live inbound count is want.
func waitInbound(t *testing.T, n *Node, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if live, _, _ := n.inbound.snapshot(); live == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	live, _, _ := n.inbound.snapshot()
	t.Fatalf("live inbound = %d, want %d", live, want)
}

// readSome reads one chunk with a deadline: a served connection
// sends its handshake at once, a refused one is simply closed.
func readSome(t *testing.T, c net.Conn) error {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	_, err := c.Read(buf)
	return err
}

func TestInboundCapRefusesBeforeHandshakeAndFreesSlot(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})
	addr := serve(t, node)

	// A silent client occupies the only slot: the reservation is
	// taken before the handshake, so saying nothing still counts.
	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := readSome(t, first); err != nil {
		t.Fatalf("first connection got no handshake bytes: %v", err)
	}
	waitInbound(t, node, 1)

	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := readSome(t, second); !errors.Is(err, io.EOF) {
		t.Fatalf("over-cap connection read err = %v, want EOF (closed unhandshaken)", err)
	}
	if _, _, refused := node.inbound.snapshot(); refused != 1 {
		t.Fatalf("refused = %d, want 1", refused)
	}

	// When the occupant leaves, the slot frees for the next peer.
	first.Close()
	waitInbound(t, node, 0)
	third, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	if err := readSome(t, third); err != nil {
		t.Fatalf("connection after slot freed got no handshake bytes: %v", err)
	}
}

func TestInboundPerIPCapRefusesSameHostOnly(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 10, MaxInboundPerIP: 1})
	addr := serve(t, node)

	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := readSome(t, first); err != nil {
		t.Fatalf("first connection got no handshake bytes: %v", err)
	}
	waitInbound(t, node, 1)

	// Same host, new source port: the per-IP budget is spent even
	// though the total cap has room.
	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := readSome(t, second); !errors.Is(err, io.EOF) {
		t.Fatalf("over-per-IP-cap connection read err = %v, want EOF", err)
	}
}

func TestHandleConnReturnsRefusalError(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverSide, clientSide := net.Pipe()
	defer clientSide.Close()
	done := make(chan error, 1)
	go func() { done <- node.HandleConn(ctx, serverSide) }()
	waitInbound(t, node, 1)

	extraServer, extraClient := net.Pipe()
	defer extraClient.Close()
	if err := node.HandleConn(ctx, extraServer); !errors.Is(err, ErrTooManyInboundConnections) {
		t.Fatalf("HandleConn over cap err = %v, want ErrTooManyInboundConnections", err)
	}
	cancel()
	clientSide.Close()
	<-done
}

func TestOutboundConnectNotCountedAgainstInboundCap(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	peerNode := fixtureNode(t, m, src, nil)
	peerAddr := serve(t, peerNode)

	// Fill the only inbound slot with a silent client.
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})
	addr := serve(t, node)
	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	waitInbound(t, node, 1)

	// Dialling out is our own choice and must still work.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = node.Connect(ctx, peerAddr) }()
	deadline := time.Now().Add(3 * time.Second)
	for peerNode.PeerCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if peerNode.PeerCount() == 0 {
		t.Fatal("outbound Connect never landed while inbound cap was full")
	}
}

func TestStatsReportInboundLimits(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)

	// Defaults are in force before any configuration.
	s := node.Stats()
	if s.MaxInbound != DefaultMaxInbound || s.MaxInboundPerIP != DefaultMaxInboundPerIP {
		t.Fatalf("default stats caps = %d/%d, want %d/%d",
			s.MaxInbound, s.MaxInboundPerIP, DefaultMaxInbound, DefaultMaxInboundPerIP)
	}
	if s.InboundConnections != 0 || s.InboundRefused != 0 {
		t.Fatalf("fresh stats inbound=%d refused=%d, want 0/0", s.InboundConnections, s.InboundRefused)
	}

	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})
	addr := serve(t, node)
	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	waitInbound(t, node, 1)
	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = readSome(t, second) // refused: EOF

	s = node.Stats()
	if s.InboundConnections != 1 || s.MaxInbound != 1 || s.MaxInboundPerIP != 0 || s.InboundRefused != 1 {
		t.Fatalf("stats inbound=%d caps=%d/%d refused=%d, want 1, 1/0, 1",
			s.InboundConnections, s.MaxInbound, s.MaxInboundPerIP, s.InboundRefused)
	}
}

func TestReconfiguringLimitsWhileServing(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})
	addr := serve(t, node)

	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := readSome(t, first); err != nil {
		t.Fatalf("first connection got no handshake bytes: %v", err)
	}
	waitInbound(t, node, 1)

	// Raising the cap mid-flight admits the next arrival without
	// disturbing the connection already held.
	node.ConfigureConnectionLimits(ConnectionLimits{MaxInbound: 2, MaxInboundPerIP: -1})
	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := readSome(t, second); err != nil {
		t.Fatalf("connection after raising cap got no handshake bytes: %v", err)
	}
	waitInbound(t, node, 2)
	if err := readSome(t, first); err != nil {
		// first may have more handshake/bitfield bytes queued; a
		// timeout here only means nothing new arrived, which is
		// fine — EOF would mean it was dropped.
		if errors.Is(err, io.EOF) {
			t.Fatal("existing connection dropped by reconfiguration")
		}
	}
}
