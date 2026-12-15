package peer

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// ErrSelfConnection means the handshake came back with our own peer ID:
// we dialled ourselves (or a peer is echoing our handshake).
var ErrSelfConnection = errors.New("peer handshake returned our own peer ID")

// Conn is one handshaken peer connection. Sends are serialised with a
// mutex so concurrent goroutines (a request loop and a have-announcer,
// say) cannot interleave frame bytes; receives must come from a single
// goroutine, as with any stream protocol.
type Conn struct {
	conn   net.Conn
	reader *bufio.Reader

	writeMu sync.Mutex

	// RemoteID is the peer ID from the remote handshake.
	RemoteID PeerID
	// RootHash is the swarm both sides agreed on.
	RootHash [RootHashLength]byte
	// RemoteSupportsBlocks is whether the remote peer advertised
	// block-level requests in its handshake. Block messages must
	// only be sent when it is true; whole-piece requests work
	// either way.
	RemoteSupportsBlocks bool
}

// ExchangeHandshake performs the symmetric handshake on an established
// stream connection: both sides send their handshake and validate the
// other's. It is used identically by the dialling and accepting side.
//
// The write runs in its own goroutine because an unbuffered transport
// (net.Pipe in tests, some proxies) would otherwise deadlock two peers
// that both write before reading. A positive timeout bounds the whole
// exchange; the deadline is cleared before returning so it cannot leak
// into the message phase. On failure the connection is closed — a peer
// that fails the handshake gets no second chance on this stream.
func ExchangeHandshake(conn net.Conn, root [RootHashLength]byte, ownID PeerID, timeout time.Duration) (*Conn, error) {
	if ownID.IsZero() {
		conn.Close()
		return nil, ErrZeroPeerID
	}
	if timeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			conn.Close()
			return nil, fmt.Errorf("set handshake deadline: %w", err)
		}
		defer conn.SetDeadline(time.Time{})
	}

	own := &Handshake{RootHash: root, PeerID: ownID}
	own.SetSupportsBlocks()
	writeErr := make(chan error, 1)
	go func() {
		writeErr <- WriteHandshake(conn, own)
	}()

	remote, readErr := ReadHandshake(conn)
	if err := <-writeErr; err != nil && readErr == nil {
		readErr = fmt.Errorf("write handshake: %w", err)
	}
	if readErr != nil {
		conn.Close()
		return nil, readErr
	}
	if err := remote.CheckRoot(root); err != nil {
		conn.Close()
		return nil, err
	}
	if remote.PeerID == ownID {
		conn.Close()
		return nil, ErrSelfConnection
	}
	return &Conn{
		conn:                 conn,
		reader:               bufio.NewReader(conn),
		RemoteID:             remote.PeerID,
		RootHash:             root,
		RemoteSupportsBlocks: remote.SupportsBlocks(),
	}, nil
}

// Send writes one message, serialised against concurrent sends.
func (c *Conn) Send(msg *Message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteMessage(c.conn, msg)
}

// SendKeepAlive writes a keep-alive frame. Peers should send one when
// the connection has been idle long enough that a middlebox might
// otherwise drop it; receivers skip them transparently in Recv.
func (c *Conn) SendKeepAlive() error { return c.Send(nil) }

// Recv reads the next real message, skipping keep-alives. It must be
// called from a single goroutine per connection.
func (c *Conn) Recv() (*Message, error) {
	for {
		msg, err := ReadMessage(c.reader)
		if err != nil {
			return nil, err
		}
		if msg != nil {
			return msg, nil
		}
		// keep-alive: peer is alive, nothing to report
	}
}

// Convenience senders for the common messages, so call sites read as
// protocol actions instead of constructor plumbing.

func (c *Conn) SendBitfield(bitfield []byte) error { return c.Send(NewBitfield(bitfield)) }
func (c *Conn) SendHave(index int) error {
	msg, err := NewHave(index)
	if err != nil {
		return err
	}
	return c.Send(msg)
}
func (c *Conn) SendRequest(index int) error {
	msg, err := NewRequest(index)
	if err != nil {
		return err
	}
	return c.Send(msg)
}

// SendCancel withdraws a previous request for piece index — the
// piece arrived from another peer (endgame), or the request timed
// out and is being re-issued elsewhere.
func (c *Conn) SendCancel(index int) error {
	msg, err := NewCancel(index)
	if err != nil {
		return err
	}
	return c.Send(msg)
}
func (c *Conn) SendPiece(index int, data []byte) error {
	msg, err := NewPiece(index, data)
	if err != nil {
		return err
	}
	return c.Send(msg)
}
func (c *Conn) SendMetadataRequest() error { return c.Send(NewMetadataRequest()) }

// SendBlockRequest asks for one block of a piece. Only send it to a
// peer whose handshake advertised the capability
// (RemoteSupportsBlocks); older peers treat the type as unknown.
func (c *Conn) SendBlockRequest(r BlockRequest) error {
	msg, err := NewBlockRequest(r)
	if err != nil {
		return err
	}
	return c.Send(msg)
}

// SendBlockCancel withdraws one block request.
func (c *Conn) SendBlockCancel(r BlockRequest) error {
	msg, err := NewBlockCancel(r)
	if err != nil {
		return err
	}
	return c.Send(msg)
}

// SendBlock sends one block of a piece we hold.
func (c *Conn) SendBlock(index, begin int, data []byte) error {
	msg, err := NewBlock(index, begin, data)
	if err != nil {
		return err
	}
	return c.Send(msg)
}

// SendPeerExchange gossips listen addresses of other swarm members
// to this peer (see NewPeerExchange for the shape and bounds).
func (c *Conn) SendPeerExchange(addrs []string) error {
	msg, err := NewPeerExchange(addrs)
	if err != nil {
		return err
	}
	return c.Send(msg)
}
func (c *Conn) SendMetadata(manifestJSON []byte) error {
	msg, err := NewMetadata(manifestJSON)
	if err != nil {
		return err
	}
	return c.Send(msg)
}
func (c *Conn) SendInterested() error    { return c.Send(NewInterested()) }
func (c *Conn) SendNotInterested() error { return c.Send(NewNotInterested()) }
func (c *Conn) SendChoke() error         { return c.Send(NewChoke()) }
func (c *Conn) SendUnchoke() error       { return c.Send(NewUnchoke()) }

// Close ends the connection.
func (c *Conn) Close() error { return c.conn.Close() }

// RemoteAddr is the underlying connection's remote address, for logs.
func (c *Conn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// SetReadDeadline passes through to the stream, for idle-peer timeouts
// in the session loop.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }
