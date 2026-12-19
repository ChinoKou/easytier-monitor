package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

// ReadService is the narrow read-only interface consumed by the HTTP API,
// keeping the HTTP layer fully decoupled from EasyTier, probing, and SQLite.
type ReadService interface {
	ListNodes() []model.NodeStatus
	GetNode(id string) (model.NodeStatus, bool)
	GetHistory(ctx context.Context, id string, rng model.HistoryRange) (model.History, bool, error)
}

// Options configures the HTTP API handler and server.
type Options struct {
	AllowOrigin string
}

// NewHandler constructs the HTTP API handler with CORS and gzip middleware.
func NewHandler(svc ReadService, opts Options) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("GET /api/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"nodes": svc.ListNodes()})
	})

	mux.HandleFunc("GET /api/nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		st, ok := svc.GetNode(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("GET /api/nodes/{id}/history", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		rng := model.HistoryRange(r.URL.Query().Get("range"))
		if _, _, ok := rng.Spec(); !ok {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "range must be 1h, 24h, 7d or 30d"})
			return
		}
		h, found, err := svc.GetHistory(r.Context(), id, rng)
		if !found {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
			return
		}
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "history unavailable"})
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=10")
		writeJSON(w, http.StatusOK, h)
	})

	return withCORS(opts.AllowOrigin, withGzip(mux))
}

// NewServer wraps NewHandler in a hardened *http.Server with sensible timeouts.
func NewServer(svc ReadService, opts Options) *http.Server {
	return &http.Server{
		Handler:           NewHandler(svc, opts),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
