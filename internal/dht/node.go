package dht

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
)

// DefaultQueryTimeout bounds one RPC round trip. UDP has no
// delivery guarantee; a silent node is treated as gone and the
// lookup moves on to the next-closest contact.
const DefaultQueryTimeout = 5 * time.Second

// Node is one DHT participant: a UDP socket, a routing table and a
// peer store. The zero value is not usable; construct with Listen.
type Node struct {
	id      ID
	conn    *net.UDPConn
	routing *RoutingTable
	peers   *PeerStore
	secret  []byte // token HMAC key, per-process

	queryTimeout time.Duration

	mu      sync.Mutex
	pending map[uint32]chan *Message
	closed  bool
	done    chan struct{}
}

// Listen starts a DHT node on addr ("127.0.0.1:0" picks a free
// port). The read loop runs in the background; Close stops it.
// Serve exists for callers that want to block until interrupted.
func Listen(addr string) (*Node, error) {
	id, err := RandomID()
	if err != nil {
		return nil, err
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("dht listen %q: %w", addr, err)
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("dht listen %q: %w", addr, err)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		conn.Close()
		return nil, fmt.Errorf("dht token secret: %w", err)
	}
	n := &Node{
		id:           id,
		conn:         conn,
		routing:      NewRoutingTable(id),
		peers:        NewPeerStore(DefaultPeerTTL),
		secret:       secret,
		queryTimeout: DefaultQueryTimeout,
		pending:      make(map[uint32]chan *Message),
		done:         make(chan struct{}),
	}
	go n.readLoop()
	return n, nil
}

// ID returns the node's ID.
func (n *Node) ID() ID { return n.id }

// Addr returns the UDP address the node answers on.
func (n *Node) Addr() string { return n.conn.LocalAddr().String() }

// Routing exposes the routing table (contact counts, tests).
func (n *Node) Routing() *RoutingTable { return n.routing }

// Peers exposes the peer store (swarm counts, tests).
func (n *Node) Peers() *PeerStore { return n.peers }

// Serve blocks until ctx is cancelled or the node is closed.
func (n *Node) Serve(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-n.done:
		return nil
	}
}

// Close stops the node and fails any in-flight queries.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	n.mu.Unlock()
	err := n.conn.Close()
	<-n.done
	return err
}

func (n *Node) readLoop() {
	defer close(n.done)
	buf := make([]byte, MaxDatagram+1)
	for {
		count, src, err := n.conn.ReadFromUDP(buf)
		if err != nil {
			return // closed, or a fatal socket error
		}
		msg, err := DecodeMessage(buf[:count])
		if err != nil {
			continue // malformed datagrams are dropped, never answered
		}
		// Every valid sender is a routing-table candidate: this
		// is how tables fill without explicit joins.
		n.routing.Add(Contact{ID: msg.SenderID(), Addr: src.String()})
		if msg.Type == MsgResponse {
			n.mu.Lock()
			ch, ok := n.pending[msg.TxID]
			if ok {
				delete(n.pending, msg.TxID)
			}
			n.mu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		if resp := n.handle(msg, src); resp != nil {
			n.send(src, resp)
		}
	}
}

// handle answers one query. The response always echoes the
// transaction ID and carries this node's ID.
func (n *Node) handle(msg *Message, src *net.UDPAddr) *Message {
	resp := &Message{Type: MsgResponse, TxID: msg.TxID, ID: n.id.String()}
	switch msg.Type {
	case MsgPing:
		// Liveness only; the sender was already learned.
	case MsgFindNode:
		target, _ := ParseID(msg.Target)
		resp.SetContacts(n.routing.Closest(target, BucketSize))
	case MsgGetPeers:
		root, _ := ParseID(msg.Root)
		resp.Token = n.issueToken(src.IP, root)
		if peers := n.peers.Get(root); len(peers) > 0 {
			if len(peers) > MaxPeersReturned {
				peers = peers[:MaxPeersReturned]
			}
			resp.Peers = peers
		} else {
			// No peers here: point the asker at nodes closer
			// to the key, which is where announces land.
			resp.SetContacts(n.routing.Closest(root, BucketSize))
		}
	case MsgAnnouncePeer:
		root, _ := ParseID(msg.Root)
		if !n.validToken(src.IP, root, msg.Token) {
			resp.Error = "invalid token: ask get_peers first"
			break
		}
		// The host is the datagram's source IP, never a claim in
		// the message, so a node can only announce itself.
		addr := net.JoinHostPort(src.IP.String(), strconv.Itoa(msg.Port))
		if !n.peers.Add(root, addr) {
			resp.Error = "peer store full for this swarm"
		}
	}
	return resp
}

// issueToken mints the announce token for one source IP and root.
// Tokens are HMACs under a per-process secret, so they cannot be
// forged or transferred to another IP or swarm, and they die with
// the node — a restarted node simply issues fresh ones.
func (n *Node) issueToken(ip net.IP, root ID) string {
	mac := hmac.New(sha256.New, n.secret)
	mac.Write([]byte(ip.String()))
	mac.Write([]byte("|"))
	mac.Write(root[:])
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (n *Node) validToken(ip net.IP, root ID, token string) bool {
	want := n.issueToken(ip, root)
	return subtle.ConstantTimeCompare([]byte(want), []byte(token)) == 1
}

func (n *Node) send(dst *net.UDPAddr, msg *Message) {
	raw, err := msg.Encode()
	if err != nil {
		return
	}
	_, _ = n.conn.WriteToUDP(raw, dst)
}

// query sends one RPC to addr and waits for its response. The
// sender ID and a fresh random transaction ID are filled in.
func (n *Node) query(ctx context.Context, addr string, msg *Message) (*Message, error) {
	dst, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("dht query %q: %w", addr, err)
	}
	msg.ID = n.id.String()
	ch := make(chan *Message, 1)
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil, errors.New("dht node is closed")
	}
	for {
		var raw [4]byte
		if _, err := rand.Read(raw[:]); err != nil {
			n.mu.Unlock()
			return nil, err
		}
		msg.TxID = binary.BigEndian.Uint32(raw[:])
		if _, taken := n.pending[msg.TxID]; !taken {
			break
		}
	}
	n.pending[msg.TxID] = ch
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pending, msg.TxID)
		n.mu.Unlock()
	}()

	raw, err := msg.Encode()
	if err != nil {
		return nil, err
	}
	if _, err := n.conn.WriteToUDP(raw, dst); err != nil {
		return nil, fmt.Errorf("dht query %s: %w", addr, err)
	}
	timeout := n.queryTimeout
	if timeout <= 0 {
		timeout = DefaultQueryTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.Error != "" {
			return resp, fmt.Errorf("dht node %s: %s", addr, resp.Error)
		}
		return resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("dht node %s did not answer in %s", addr, timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-n.done:
		return nil, errors.New("dht node is closed")
	}
}

// Ping checks that the node at addr answers, learning its ID into
// the routing table. It is how bootstrap nodes are first met,
// before their IDs are known. If the address answers under a
// different ID than a contact already claiming it (the node
// restarted, or the address was reused), the old contact is a
// ghost and is evicted, so it is never saved or retried.
func (n *Node) Ping(ctx context.Context, addr string) (Contact, error) {
	resp, err := n.query(ctx, addr, &Message{Type: MsgPing})
	if err != nil {
		return Contact{}, err
	}
	contact := Contact{ID: resp.SenderID(), Addr: addr}
	for _, existing := range n.routing.Contacts() {
		if existing.Addr == addr && existing.ID != contact.ID {
			n.routing.Remove(existing.ID)
		}
	}
	n.routing.Add(contact)
	return contact, nil
}
