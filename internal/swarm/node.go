package swarm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// HandshakeTimeout bounds the handshake exchange on a fresh
// connection, in either direction, so a silent or hostile peer cannot
// hold a goroutine (or a dial) open forever.
const HandshakeTimeout = 10 * time.Second

// Node is one participant in one swarm: a manifest, the store of
// pieces held for it, and the set of live peer connections. The same
// Node both serves pieces to peers that connect to it (Serve /
// HandleConn) and downloads missing pieces from peers it dials
// (Download); every piece it acquires, by either route, is announced
// with a have to all other connected peers.
//
// Choking policy is deliberately simple for now: every peer is
// unchoked as soon as it connects and stays unchoked. Tit-for-tat
// choking only matters once peers both upload and download at scale;
// the session state already tracks choke/interest, so the policy can
// tighten later without a protocol change.
type Node struct {
	m    *manifest.Manifest
	st   *store.Store
	id   peer.PeerID
	root [peer.RootHashLength]byte

	mu    sync.Mutex
	peers map[*peer.Conn]struct{}

	// acquired is signalled (non-blocking) whenever a new piece is
	// stored, so a running Download can notice completion arriving
	// over an inbound connection instead of its own dialled peers.
	acquired chan struct{}
}

// New creates a Node for manifest m backed by store st, which must
// hold pieces for the same manifest. The node gets a fresh random
// peer ID.
func New(m *manifest.Manifest, st *store.Store) (*Node, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if st.Manifest().RootHash != m.RootHash {
		return nil, errors.New("store and manifest describe different files")
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		return nil, err
	}
	id, err := peer.NewPeerID()
	if err != nil {
		return nil, err
	}
	return &Node{m: m, st: st, id: id, root: root,
		peers: make(map[*peer.Conn]struct{}), acquired: make(chan struct{}, 1)}, nil
}

// ID is this node's peer ID for the session.
func (n *Node) ID() peer.PeerID { return n.id }

// Manifest is the file this node is sharing.
func (n *Node) Manifest() *manifest.Manifest { return n.m }

// Store is where this node's pieces live.
func (n *Node) Store() *store.Store { return n.st }

// PeerCount is how many peer connections are live right now.
func (n *Node) PeerCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.peers)
}

func (n *Node) register(c *peer.Conn) {
	n.mu.Lock()
	n.peers[c] = struct{}{}
	n.mu.Unlock()
}

func (n *Node) unregister(c *peer.Conn) {
	n.mu.Lock()
	delete(n.peers, c)
	n.mu.Unlock()
}

// broadcastHave tells every connected peer except `except` (the peer
// the piece came from, which obviously has it) that we now hold piece
// index. Send failures are ignored: a dead peer's own receive loop
// will notice and unregister it.
func (n *Node) broadcastHave(index int, except *peer.Conn) {
	n.mu.Lock()
	targets := make([]*peer.Conn, 0, len(n.peers))
	for c := range n.peers {
		if c != except {
			targets = append(targets, c)
		}
	}
	n.mu.Unlock()
	for _, c := range targets {
		_ = c.SendHave(index)
	}
}

// Serve accepts peer connections on ln until ctx is cancelled or the
// listener fails. Each connection is handled in its own goroutine; a
// misbehaving peer only ever loses its own connection. Serve returns
// ctx.Err() on a clean shutdown.
func (n *Node) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		raw, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("accept: %w", err)
		}
		go func() { _ = n.HandleConn(ctx, raw) }()
	}
}

// HandleConn runs one inbound peer connection to completion: handshake,
// bitfield, unchoke, then a receive loop serving piece requests and
// accepting pieces the peer sends us. It returns when the peer
// disconnects, violates the protocol, or ctx is cancelled (which
// closes the connection). The connection is always closed on return.
func (n *Node) HandleConn(ctx context.Context, raw net.Conn) error {
	c, err := peer.ExchangeHandshake(raw, n.root, n.id, HandshakeTimeout)
	if err != nil {
		return err
	}
	defer c.Close()
	// Cancelling ctx must unblock Recv, which has no deadline of its
	// own on the serving side.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	n.register(c)
	defer n.unregister(c)

	if err := c.SendBitfield(n.st.Bitfield()); err != nil {
		return err
	}
	if err := c.SendUnchoke(); err != nil {
		return err
	}

	session := peer.NewSession(len(n.m.Pieces))
	for {
		msg, err := c.Recv()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch msg.Type {
		case peer.MsgBitfield, peer.MsgHave, peer.MsgChoke, peer.MsgUnchoke,
			peer.MsgInterested, peer.MsgNotInterested:
			if _, err := session.Apply(msg); err != nil {
				return err
			}
		case peer.MsgRequest:
			index, err := msg.Index()
			if err != nil {
				return err
			}
			if err := n.servePiece(c, index); err != nil {
				return err
			}
		case peer.MsgPiece:
			index, data, err := msg.PieceData()
			if err != nil {
				return err
			}
			if err := n.acceptPiece(c, index, data); err != nil {
				return err
			}
		case peer.MsgCancel:
			// Requests are served synchronously in this loop, so by
			// the time a cancel arrives the piece is already sent
			// (or was never held). Validate the shape and move on;
			// the receiver discards a piece it no longer needs.
			if _, err := msg.Index(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected %s message", msg.Type)
		}
	}
}

// servePiece answers one request. Asking for a piece we do not hold —
// or outside the manifest — is not a protocol violation worth
// disconnecting over (the requester's view of our bitfield may be
// stale); the request is simply not answered, and the requester's
// peer timeout eventually frees it to ask someone else. A stored
// piece that fails re-verification is never served.
func (n *Node) servePiece(c *peer.Conn, index int) error {
	if index < 0 || index >= len(n.m.Pieces) || !n.st.Has(index) {
		return nil
	}
	data, err := n.st.Get(index)
	if err != nil {
		return nil // corrupt on disk: behave as if not held
	}
	return c.SendPiece(index, data)
}

// acceptPiece stores a piece a peer sent us, solicited or not. The
// store hash-verifies before writing, so a corrupt piece is never
// stored; the sender is disconnected, since it either does not hold
// what it claims or is not speaking for this manifest. A newly
// acquired piece is announced to every other peer.
func (n *Node) acceptPiece(from *peer.Conn, index int, data []byte) error {
	had := n.st.Has(index)
	if err := n.st.Put(index, data); err != nil {
		return fmt.Errorf("reject piece %d from %s: %w", index, from.RemoteAddr(), err)
	}
	if !had {
		n.broadcastHave(index, from)
		n.notifyAcquired()
	}
	return nil
}

// notifyAcquired wakes a running Download, if any, without blocking
// when nobody is listening.
func (n *Node) notifyAcquired() {
	select {
	case n.acquired <- struct{}{}:
	default:
	}
}
