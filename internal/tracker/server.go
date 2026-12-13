package tracker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// maxAnnounceBody bounds one announce request; a real announce is a
// few hundred bytes of JSON.
const maxAnnounceBody = 8 << 10

// Handler returns the tracker's HTTP routes:
//
//	POST /announce  register / refresh / stop, returns swarm peers
//	GET  /healthz   liveness plus swarm/peer counts
func Handler(reg *Registry) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/announce", func(w http.ResponseWriter, req *http.Request) {
		serveAnnounce(reg, w, req)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		swarms, peers := reg.Stats()
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok",
			"swarms": swarms,
			"peers":  peers,
		})
	})
	return mux
}

func serveAnnounce(reg *Registry, w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxAnnounceBody))
	dec.DisallowUnknownFields()
	var a Announce
	if err := dec.Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid announce JSON: %v", err))
		return
	}
	if dec.More() {
		writeError(w, http.StatusBadRequest, "announce body must be a single JSON object")
		return
	}
	resp, err := reg.Announce(a)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errSwarmFull) || errors.Is(err, errTooManySwarms) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Server builds an http.Server for a tracker with timeouts that keep
// a slow or idle client from holding connections open indefinitely.
func Server(addr string, reg *Registry) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           Handler(reg),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
