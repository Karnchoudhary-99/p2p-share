package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one tracker over HTTP.
type Client struct {
	// BaseURL is the tracker origin, e.g. http://127.0.0.1:6969.
	// A trailing /announce is accepted and trimmed.
	BaseURL string
	// HTTP is the transport; nil takes a client with a 10s timeout.
	HTTP *http.Client
}

// NewClient validates baseURL and returns a client for it.
func NewClient(baseURL string) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, fmt.Errorf("tracker URL %q: %w", baseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("tracker URL %q must start with http:// or https://", baseURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("tracker URL %q has no host", baseURL)
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/announce")
	u.RawQuery = ""
	u.Fragment = ""
	return &Client{BaseURL: u.String()}, nil
}

// Announce sends one announce and returns the tracker's response.
// A non-200 answer surfaces the tracker's error message.
func (c *Client) Announce(ctx context.Context, a Announce) (Response, error) {
	if _, err := ValidateRootHash(a.RootHash); err != nil {
		return Response{}, err
	}
	body, err := json.Marshal(a)
	if err != nil {
		return Response{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.BaseURL+"/announce", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return Response{}, fmt.Errorf("tracker announce: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Response{}, fmt.Errorf("tracker announce: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return Response{}, fmt.Errorf("tracker announce: %s (%s)", e.Error, resp.Status)
		}
		return Response{}, fmt.Errorf("tracker announce: %s", resp.Status)
	}
	var out Response
	if err := json.Unmarshal(data, &out); err != nil {
		return Response{}, fmt.Errorf("tracker announce: invalid response: %w", err)
	}
	// A tracker is untrusted input: drop anything that is not a
	// dialable host:port rather than handing it to the swarm.
	peers := out.Peers[:0]
	for _, p := range out.Peers {
		if ValidateAddr(p) == nil {
			peers = append(peers, p)
		}
	}
	out.Peers = peers
	return out, nil
}
