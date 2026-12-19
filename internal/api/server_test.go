package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

type fakeService struct {
	nodes map[string]model.NodeStatus
}

func (f fakeService) ListNodes() []model.NodeStatus {
	out := make([]model.NodeStatus, 0, len(f.nodes))
	for _, v := range f.nodes {
		out = append(out, v)
	}
	return out
}

func (f fakeService) GetNode(id string) (model.NodeStatus, bool) {
	v, ok := f.nodes[id]
	return v, ok
}

func (f fakeService) GetHistory(_ context.Context, id string, rng model.HistoryRange) (model.History, bool, error) {
	if _, ok := f.nodes[id]; !ok {
		return model.History{}, false, nil
	}
	return model.History{
		ID:          id,
		Range:       string(rng),
		StepSeconds: 60,
		From:        time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC),
		Points:      []any{},
		Events:      []model.Event{},
	}, true, nil
}

func TestAPIEndpointsCORSAndGzip(t *testing.T) {
	h := NewHandler(fakeService{
		nodes: map[string]model.NodeStatus{
			"n1": {ID: "n1", Name: "Node 1", Sample: model.Sample{State: model.StateOnline}},
		},
	}, Options{AllowOrigin: "https://status.example.org"})

	// 1. CORS OPTIONS preflight must return 204 with allow headers + Vary: Origin.
	req := httptest.NewRequest(http.MethodOptions, "/api/nodes", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://status.example.org" {
		t.Fatalf("missing Access-Control-Allow-Origin")
	}
	if rec.Header().Get("Vary") != "Origin" {
		t.Fatalf("missing Vary: Origin, got %q", rec.Header().Get("Vary"))
	}

	// 2. /healthz
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d", rec.Code)
	}

	// 3. /api/nodes/{id}/history with gzip compression
	req = httptest.NewRequest(http.MethodGet, "/api/nodes/n1/history?range=24h", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzipped 200, got code=%d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	raw, _ := io.ReadAll(gzr)
	_ = gzr.Close()
	var hist model.History
	if err := json.Unmarshal(raw, &hist); err != nil || hist.ID != "n1" {
		t.Fatalf("invalid gzipped history JSON: err=%v body=%s", err, string(raw))
	}

	// 4. Invalid range returns 400; unknown node returns 404.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nodes/n1/history?range=99y", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid range status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nodes/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing node status = %d, want 404", rec.Code)
	}
}
