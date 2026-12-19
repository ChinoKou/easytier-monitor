package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

func TestStoreLifecycleWALAndBunQueries(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monitor.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	base := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	samples := []model.Sample{
		{
			At:      base,
			State:   model.StateOnline,
			Online:  model.Ptr(true),
			Latency: model.Ptr(12.5),
			Loss:    model.Ptr(0.0),
			TCP:     model.Ptr(10.0),
			TCPOK:   model.Ptr(true),
			Load: &model.LoadStats{
				Cached:  3,
				Active:  2,
				Peers:   5,
				Single:  1,
				Multi:   1,
				Sources: map[string]int{"group-a": 2},
			},
		},
		{
			At:     base.Add(15 * time.Second),
			State:  model.StateOnline,
			Online: model.Ptr(true),
			TCPOK:  model.Ptr(false),
		},
		{
			At:     base.Add(30 * time.Second),
			State:  model.StateOffline,
			Online: model.Ptr(false),
		},
	}

	for _, s := range samples {
		if err := st.SaveSample(ctx, "node1", s); err != nil {
			t.Fatalf("SaveSample failed: %v", err)
		}
	}
	// Duplicate timestamp must be idempotent and not double-count buckets.
	if err := st.SaveSample(ctx, "node1", samples[0]); err != nil {
		t.Fatalf("duplicate SaveSample failed: %v", err)
	}

	day, err := st.Availability(ctx, "node1", base.Add(time.Minute), 24*time.Hour)
	if err != nil {
		t.Fatalf("Availability(24h) failed: %v", err)
	}
	if day.Known != 3 || day.Percent == nil || *day.Percent < 66.6 || *day.Percent > 66.7 {
		t.Fatalf("unexpected 24h availability: %+v", day)
	}

	month, err := st.Availability(ctx, "node1", base.Add(time.Minute), 30*24*time.Hour)
	if err != nil {
		t.Fatalf("Availability(30d) failed: %v", err)
	}
	if month.Known != 3 || month.Percent == nil {
		t.Fatalf("unexpected 30d availability: %+v", month)
	}

	h1h, err := st.History(ctx, "node1", model.Range1h, base.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("History(1h) failed: %v", err)
	}
	if len(h1h.Points) != 3 {
		t.Fatalf("expected 3 raw points, got %d", len(h1h.Points))
	}
	// Only 2 state transitions: initial online + offline.
	if len(h1h.Events) != 2 || h1h.Events[0].State != model.StateOffline || h1h.Events[1].State != model.StateOnline {
		t.Fatalf("unexpected events: %+v", h1h.Events)
	}

	h24h, err := st.History(ctx, "node1", model.Range24h, base.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("History(24h) failed: %v", err)
	}
	if len(h24h.Points) != 1 {
		t.Fatalf("expected 1 minute bucket, got %d", len(h24h.Points))
	}
	pt := h24h.Points[0].(model.HistoryPoint)
	if pt.Samples != 3 || pt.OnlineSamples != 2 || pt.KnownSamples != 3 || pt.TCPUp != 1 || pt.TCPKnown != 2 || pt.Single.Count != 1 {
		t.Fatalf("unexpected bucket metrics: %+v", pt)
	}

	// Prune with a timestamp 400 days in the future must clean all tables cleanly.
	if err := st.Prune(ctx, base.AddDate(0, 0, 400)); err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	after, err := st.Availability(ctx, "node1", base.AddDate(0, 0, 400), 30*24*time.Hour)
	if err != nil {
		t.Fatalf("Availability after prune failed: %v", err)
	}
	if after.Known != 0 || after.Percent != nil {
		t.Fatalf("expected empty store after prune, got %+v", after)
	}
}
