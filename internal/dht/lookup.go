package dht

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"sync"
)

// Alpha is how many nodes an iterative lookup queries in parallel
// (Kademlia's α). Three balances latency against load on a small
// swarm.
const Alpha = 3

// maxLookupRounds bounds one iterative lookup. Each round queries
// up to Alpha fresh nodes; a healthy lookup converges in
// O(log n) rounds, so 32 is generous and still finite against
// hostile nodes that keep inventing closer contacts.
const maxLookupRounds = 32

// Bootstrap joins the DHT through known node addresses: ping each
// one, then look up this node's own ID so routing tables along
// the path learn about the newcomer and it learns them. At least
// one bootstrap node must answer.
//
// Pings run in parallel (bounded): the address list may be a
// known-nodes file full of nodes that have since died, and
// serialising a query timeout per dead entry would make rejoin
// take minutes. An address that does not answer has any contact
// claiming it evicted, so dead entries are pruned from the table
// — and therefore from the next saved known-nodes file — instead
// of being retried on every restart. Cancellation evicts nothing.
func (n *Node) Bootstrap(ctx context.Context, addrs []string) error {
	if len(addrs) == 0 {
		return fmt.Errorf("dht bootstrap: no addresses given")
	}
	type result struct {
		addr string
		err  error
	}
	results := make(chan result, len(addrs))
	sem := make(chan struct{}, refreshPingParallel)
	var wg sync.WaitGroup
	for _, addr := range addrs {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results <- result{addr, ctx.Err()}
				return
			}
			_, err := n.Ping(ctx, addr)
			results <- result{addr, err}
		}(addr)
	}
	wg.Wait()
	close(results)
	answered := 0
	var lastErr error
	for r := range results {
		if r.err != nil {
			lastErr = r.err
			if ctx.Err() == nil {
				n.routing.RemoveAddr(r.addr)
			}
			continue
		}
		answered++
	}
	if answered == 0 {
		return fmt.Errorf("dht bootstrap: no node answered: %w", lastErr)
	}
	// Populate buckets near our own ID; failure here is not fatal
	// (the pinged nodes are already usable for lookups).
	_, _ = n.lookupNodes(ctx, n.id)
	return nil
}

// lookupState is the shortlist one iterative lookup converges on:
// the BucketSize closest known contacts to the target, which of
// them have been queried, and the best peers/token seen so far.
type lookupState struct {
	target  ID
	closest []Contact
	queried map[ID]bool
	peers   map[string]bool
	tokens  map[ID]string
}

func (s *lookupState) addContacts(contacts []Contact, self ID) {
	seen := make(map[ID]bool, len(s.closest))
	for _, c := range s.closest {
		seen[c.ID] = true
	}
	for _, c := range contacts {
		if c.ID == self || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		s.closest = append(s.closest, c)
	}
	sort.Slice(s.closest, func(i, j int) bool {
		return Closer(s.target, s.closest[i].ID, s.closest[j].ID)
	})
	if len(s.closest) > BucketSize {
		s.closest = s.closest[:BucketSize]
	}
}

// next returns up to Alpha closest contacts not yet queried.
func (s *lookupState) next() []Contact {
	var out []Contact
	for _, c := range s.closest {
		if s.queried[c.ID] {
			continue
		}
		out = append(out, c)
		if len(out) == Alpha {
			break
		}
	}
	return out
}

// lookup runs the iterative Kademlia walk toward target, sending
// makeQuery to each newly-closest batch of nodes in parallel.
// Every contact learned is folded into the routing table; nodes
// that do not answer are evicted from it. The walk ends when the
// BucketSize closest known nodes have all been queried (or the
// round cap hits), and returns the final shortlist plus whatever
// peers and tokens the responses carried.
func (n *Node) lookup(ctx context.Context, target ID, makeQuery func() *Message) (*lookupState, error) {
	state := &lookupState{
		target:  target,
		queried: make(map[ID]bool),
		peers:   make(map[string]bool),
		tokens:  make(map[ID]string),
	}
	state.addContacts(n.routing.Closest(target, BucketSize), n.id)
	if len(state.closest) == 0 {
		return state, fmt.Errorf("dht lookup: routing table is empty (bootstrap first)")
	}
	for round := 0; round < maxLookupRounds; round++ {
		batch := state.next()
		if len(batch) == 0 {
			break
		}
		type result struct {
			contact Contact
			resp    *Message
			err     error
		}
		results := make(chan result, len(batch))
		var wg sync.WaitGroup
		for _, c := range batch {
			state.queried[c.ID] = true
			wg.Add(1)
			go func(c Contact) {
				defer wg.Done()
				resp, err := n.query(ctx, c.Addr, makeQuery())
				results <- result{c, resp, err}
			}(c)
		}
		wg.Wait()
		close(results)
		for r := range results {
			if r.err != nil {
				if ctx.Err() != nil {
					return state, ctx.Err()
				}
				// Silent or rejecting node: forget it so later
				// lookups do not pay its timeout again.
				n.routing.Remove(r.contact.ID)
				continue
			}
			n.routing.Add(r.contact)
			state.addContacts(r.resp.Contacts(), n.id)
			for _, p := range r.resp.Peers {
				state.peers[p] = true
			}
			if r.resp.Token != "" {
				state.tokens[r.contact.ID] = r.resp.Token
			}
		}
	}
	return state, nil
}

// lookupNodes finds the contacts closest to target (find_node).
func (n *Node) lookupNodes(ctx context.Context, target ID) ([]Contact, error) {
	state, err := n.lookup(ctx, target, func() *Message {
		return &Message{Type: MsgFindNode, Target: target.String()}
	})
	if err != nil {
		return nil, err
	}
	return state.closest, nil
}

// LookupPeers finds piece-serving peers for a manifest root hash:
// an iterative get_peers walk toward the root, collecting every
// peer address the closest nodes have stored. Peers this node
// itself stored (announced to it directly) are included. The
// result is sorted and deduplicated; an empty result with no
// error means the DHT answered but nobody has announced.
func (n *Node) LookupPeers(ctx context.Context, root ID) ([]string, error) {
	found := make(map[string]bool)
	for _, p := range n.peers.Get(root) {
		found[p] = true
	}
	state, err := n.lookup(ctx, root, func() *Message {
		return &Message{Type: MsgGetPeers, Root: root.String()}
	})
	if err != nil {
		if len(found) > 0 {
			// Local knowledge still counts when the walk cannot
			// run (e.g. a lone bootstrap node that seeders
			// announced to directly).
			return sortedKeys(found), nil
		}
		return nil, err
	}
	for p := range state.peers {
		found[p] = true
	}
	return sortedKeys(found), nil
}

// Announce registers this node's piece-serving TCP port for root
// with the nodes closest to the root, and in its own peer store.
// It first walks get_peers toward the root to collect each close
// node's token, then presents the token back in announce_peer —
// the token dance that keeps third parties from announcing
// addresses they do not control. It returns how many remote nodes
// accepted the announce.
func (n *Node) Announce(ctx context.Context, root ID, tcpPort int) (int, error) {
	if tcpPort < 1 || tcpPort > 65535 {
		return 0, fmt.Errorf("announce port %d is invalid", tcpPort)
	}
	// Self-store: peers who ask this node directly (a bootstrap
	// node that also seeds) still find the swarm.
	if host, _, err := net.SplitHostPort(n.Addr()); err == nil {
		if ip := net.ParseIP(host); ip != nil && !ip.IsUnspecified() {
			n.peers.Add(root, net.JoinHostPort(host, strconv.Itoa(tcpPort)))
		}
	}
	state, err := n.lookup(ctx, root, func() *Message {
		return &Message{Type: MsgGetPeers, Root: root.String()}
	})
	if err != nil {
		return 0, err
	}
	accepted := 0
	var lastErr error
	for _, c := range state.closest {
		token, ok := state.tokens[c.ID]
		if !ok {
			continue // never answered get_peers; no token, no announce
		}
		if _, err := n.query(ctx, c.Addr, &Message{
			Type: MsgAnnouncePeer, Root: root.String(), Port: tcpPort, Token: token,
		}); err != nil {
			lastErr = err
			continue
		}
		accepted++
	}
	if accepted == 0 && lastErr != nil {
		return 0, fmt.Errorf("dht announce: %w", lastErr)
	}
	return accepted, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
