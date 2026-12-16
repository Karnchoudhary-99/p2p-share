package swarm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/blocklist"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// DefaultMetadataTimeout bounds one peer's manifest fetch (dial,
// handshake and answer) when the caller passes no timeout.
const DefaultMetadataTimeout = 15 * time.Second

// FetchManifest asks peers, in order, for the manifest of the swarm
// named by rootHash — how a magnet-link leecher bootstraps without a
// manifest file. The first manifest that decodes, validates and
// actually hashes to rootHash wins; a peer that is unreachable,
// speaks for another swarm, or answers with a manifest for different
// content is skipped, never trusted. The root hash is the whole
// trust anchor: whoever wrote the link pinned exactly one manifest,
// and no peer can substitute another.
//
// Peers are tried sequentially: metadata is one small message, and
// the common case is the first hint answering. ctx cancellation and
// the per-peer timeout both bound the wait, so a silent peer cannot
// stall bootstrap past timeout.
func FetchManifest(ctx context.Context, rootHash string, peers []string, timeout time.Duration) (*manifest.Manifest, error) {
	return FetchManifestWithBlocklist(ctx, rootHash, peers, timeout, nil)
}

// FetchManifestWithBlocklist is FetchManifest honouring the
// operator's IP blocklist: a blocked peer is never asked — an IP
// literal is skipped before dialling, and a hostname that resolves
// into a blocked network is closed before the handshake. Skipped
// peers are named in the joined error like any other failure, so
// "every hint was blocklisted" reads differently from "no peer
// answered".
func FetchManifestWithBlocklist(ctx context.Context, rootHash string, peers []string, timeout time.Duration, blocked *blocklist.List) (*manifest.Manifest, error) {
	if len(peers) == 0 {
		return nil, errors.New("fetch manifest: no peers to ask")
	}
	root, err := peer.RootHashFromHex(rootHash)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	if timeout <= 0 {
		timeout = DefaultMetadataTimeout
	}
	var errs []error
	for _, addr := range peers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if blocked.ContainsHostPort(addr) {
			errs = append(errs, fmt.Errorf("%s: %w", addr, ErrPeerBlocked))
			continue
		}
		m, err := fetchManifestFrom(ctx, root, rootHash, addr, timeout, blocked)
		if err == nil {
			return m, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", addr, err))
	}
	return nil, fmt.Errorf("fetch manifest: no peer served it: %w", errors.Join(errs...))
}

func fetchManifestFrom(ctx context.Context, root [peer.RootHashLength]byte, rootHash, addr string, timeout time.Duration, blocked *blocklist.List) (*manifest.Manifest, error) {
	dialer := net.Dialer{Timeout: timeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if blocked.ContainsAddr(raw.RemoteAddr()) {
		raw.Close()
		return nil, ErrPeerBlocked
	}
	// One deadline for handshake + answer; ctx cancellation closes
	// the connection outright so a blocked Recv cannot outlive it.
	raw.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	id, err := peer.NewPeerID()
	if err != nil {
		raw.Close()
		return nil, err
	}
	c, err := peer.ExchangeHandshake(raw, root, id, timeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	// ExchangeHandshake cleared its deadline; restore ours for the
	// answer phase.
	c.SetReadDeadline(time.Now().Add(timeout))
	if err := c.SendMetadataRequest(); err != nil {
		return nil, err
	}
	for {
		msg, err := c.Recv()
		if err != nil {
			return nil, err
		}
		switch msg.Type {
		case peer.MsgMetadata:
			data, err := msg.Metadata()
			if err != nil {
				return nil, err
			}
			m, err := manifest.Decode(data)
			if err != nil {
				return nil, fmt.Errorf("served manifest does not validate: %w", err)
			}
			if m.RootHash != rootHash {
				return nil, fmt.Errorf("served manifest root %s, want %s", m.RootHash, rootHash)
			}
			return m, nil
		case peer.MsgBitfield, peer.MsgChoke, peer.MsgUnchoke, peer.MsgHave:
			// Normal session traffic that can race the answer:
			// the serving node sends its bitfield on connect and
			// the choker may speak before the metadata does.
			continue
		case peer.MsgPeerExchange:
			// The serving node also gossips known peers on
			// connect. Validate the shape, but a manifest fetch
			// has no registry to learn into yet — the download
			// that follows re-learns from its own connections.
			if _, err := msg.PeerExchange(); err != nil {
				return nil, err
			}
			continue
		default:
			return nil, fmt.Errorf("unexpected %s message while fetching manifest", msg.Type)
		}
	}
}
