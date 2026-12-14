package peer

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// pipePair handshakes both ends of a net.Pipe. net.Pipe is unbuffered,
// so this also proves the handshake cannot deadlock when both sides
// write before reading.
func pipePair(t *testing.T) (*Conn, *Conn) {
	t.Helper()
	root := testRoot(t)
	idA, _ := NewPeerID()
	idB, _ := NewPeerID()
	endA, endB := net.Pipe()
	type result struct {
		conn *Conn
		err  error
	}
	results := make(chan result, 2)
	go func() {
		c, err := ExchangeHandshake(endA, root, idA, 5*time.Second)
		results <- result{c, err}
	}()
	go func() {
		c, err := ExchangeHandshake(endB, root, idB, 5*time.Second)
		results <- result{c, err}
	}()
	var conns []*Conn
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("handshake: %v", r.err)
		}
		conns = append(conns, r.conn)
	}
	// Identify sides by remote ID rather than completion order.
	if conns[0].RemoteID == idB {
		return conns[0], conns[1]
	}
	return conns[1], conns[0]
}

func TestConnFullExchange(t *testing.T) {
	a, b := pipePair(t)
	defer a.Close()
	defer b.Close()
	if a.RootHash != testRoot(t) || b.RootHash != testRoot(t) {
		t.Fatal("root hash not recorded")
	}

	// A announces its bitfield; B reads it back validated.
	done := make(chan error, 1)
	go func() { done <- a.SendBitfield([]byte{0b1100_0000}) }()
	msg, err := b.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	bf, err := msg.Bitfield(2)
	if err != nil || !bytes.Equal(bf, []byte{0b1100_0000}) {
		t.Fatalf("bitfield = %08b, %v", bf, err)
	}

	// B requests piece 1, A serves it, B parses it.
	go func() { done <- b.SendRequest(1) }()
	msg, err = a.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if index, err := msg.Index(); err != nil || index != 1 || msg.Type != MsgRequest {
		t.Fatalf("request = %s %d %v", msg.Type, index, err)
	}
	go func() { done <- a.SendPiece(1, []byte("piece-one")) }()
	msg, err = b.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	index, data, err := msg.PieceData()
	if err != nil || index != 1 || string(data) != "piece-one" {
		t.Fatalf("piece = %d %q %v", index, data, err)
	}

	// B withdraws a request it no longer needs; A reads the cancel.
	go func() { done <- b.SendCancel(1) }()
	msg, err = a.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if index, err := msg.Index(); err != nil || index != 1 || msg.Type != MsgCancel {
		t.Fatalf("cancel = %s %d %v", msg.Type, index, err)
	}
	if err := b.SendCancel(-1); err == nil {
		t.Fatal("SendCancel(-1) succeeded, want error")
	}
}

func TestConnRecvSkipsKeepAlives(t *testing.T) {
	a, b := pipePair(t)
	defer a.Close()
	defer b.Close()
	go func() {
		a.SendKeepAlive()
		a.SendKeepAlive()
		a.SendHave(5)
	}()
	msg, err := b.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if index, err := msg.Index(); err != nil || msg.Type != MsgHave || index != 5 {
		t.Fatalf("got %s %d %v, want have 5", msg.Type, index, err)
	}
}

func TestConnConcurrentSendsDoNotInterleave(t *testing.T) {
	a, b := pipePair(t)
	defer a.Close()
	defer b.Close()
	const senders, perSender = 8, 25
	var wg sync.WaitGroup
	for s := 0; s < senders; s++ {
		wg.Add(1)
		go func(s int) {
			defer wg.Done()
			for i := 0; i < perSender; i++ {
				if err := a.SendHave(s*perSender + i); err != nil {
					t.Errorf("send: %v", err)
					return
				}
			}
		}(s)
	}
	seen := make(map[int]bool)
	for n := 0; n < senders*perSender; n++ {
		msg, err := b.Recv()
		if err != nil {
			t.Fatalf("recv %d: %v (frames interleaved?)", n, err)
		}
		index, err := msg.Index()
		if err != nil {
			t.Fatalf("recv %d: %v", n, err)
		}
		seen[index] = true
	}
	wg.Wait()
	if len(seen) != senders*perSender {
		t.Fatalf("saw %d distinct indexes, want %d", len(seen), senders*perSender)
	}
}

func TestExchangeHandshakeRejectsWrongSwarmAndSelf(t *testing.T) {
	root := testRoot(t)
	other, _ := RootHashFromHex(fmt.Sprintf("%064x", 7))
	idA, _ := NewPeerID()
	idB, _ := NewPeerID()

	// Different swarms: both sides must fail and close.
	endA, endB := net.Pipe()
	errs := make(chan error, 2)
	go func() { _, err := ExchangeHandshake(endA, root, idA, 5*time.Second); errs <- err }()
	go func() { _, err := ExchangeHandshake(endB, other, idB, 5*time.Second); errs <- err }()
	for i := 0; i < 2; i++ {
		if err := <-errs; !errors.Is(err, ErrRootHashMismatch) {
			t.Fatalf("wrong swarm: err = %v", err)
		}
	}

	// Same peer ID on both ends: self-connection.
	endA, endB = net.Pipe()
	go func() { _, err := ExchangeHandshake(endA, root, idA, 5*time.Second); errs <- err }()
	go func() { _, err := ExchangeHandshake(endB, root, idA, 5*time.Second); errs <- err }()
	for i := 0; i < 2; i++ {
		if err := <-errs; !errors.Is(err, ErrSelfConnection) {
			t.Fatalf("self connection: err = %v", err)
		}
	}

	// Zero own ID is refused before anything is written.
	endA, endB = net.Pipe()
	defer endB.Close()
	if _, err := ExchangeHandshake(endA, root, PeerID{}, 0); !errors.Is(err, ErrZeroPeerID) {
		t.Fatalf("zero ID: err = %v", err)
	}
}

func TestExchangeHandshakeTimesOutOnSilentPeer(t *testing.T) {
	endA, endB := net.Pipe()
	defer endB.Close()
	id, _ := NewPeerID()
	start := time.Now()
	// The silent end never reads, so even our handshake write blocks;
	// the deadline must still fire and close the connection.
	if _, err := ExchangeHandshake(endA, testRoot(t), id, 100*time.Millisecond); err == nil {
		t.Fatal("silent peer accepted")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
}
