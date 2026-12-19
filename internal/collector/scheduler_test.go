package collector

import (
	"context"
	"testing"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/model"
	"github.com/ChinoKou/easytier-monitor/internal/probe"
	"github.com/ChinoKou/easytier-monitor/internal/storage"
)

type stubProber struct {
	fn func(ctx context.Context, target probe.Target, tracker *probe.Tracker) (model.Sample, error)
}

func (s stubProber) Probe(ctx context.Context, target probe.Target, tracker *probe.Tracker) (model.Sample, error) {
	return s.fn(ctx, target, tracker)
}

func TestShutdownDoesNotPersistAbortedUnknownSample(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	runCtx, cancel := context.WithCancel(ctx)

	engine := New(Options{
		Targets: []probe.Target{{ID: "n1", Name: "Node 1"}},
		Prober: stubProber{fn: func(pctx context.Context, target probe.Target, _ *probe.Tracker) (model.Sample, error) {
			cancel() // Simulate SIGTERM arriving mid-probe.
			return model.Sample{At: now, State: model.StateUnknown, TCPOK: model.Ptr(false)}, context.Canceled
		}},
		Repo:     st,
		Interval: 15 * time.Second,
		Timeout:  5 * time.Second,
		Now:      func() time.Time { return now },
	})

	var tr probe.Tracker
	engine.collectOnce(runCtx, probe.Target{ID: "n1", Name: "Node 1"}, &tr)

	h, err := st.History(ctx, "n1", model.Range1h, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Points) != 0 || len(h.Events) != 0 {
		t.Fatalf("aborted shutdown probe polluted database: points=%d events=%d", len(h.Points), len(h.Events))
	}
}

func TestWarmPreloadsAvailabilityAndStaleDetection(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if err := st.SaveSample(ctx, "n1", model.Sample{
		At:     t0,
		State:  model.StateOnline,
		Online: model.Ptr(true),
	}); err != nil {
		t.Fatal(err)
	}

	current := t0.Add(10 * time.Second)
	engine := New(Options{
		Targets:  []probe.Target{{ID: "n1", Name: "Node 1"}},
		Repo:     st,
		Interval: 15 * time.Second,
		Timeout:  5 * time.Second,
		Now:      func() time.Time { return current },
	})
	engine.Warm(ctx)

	got, ok := engine.GetNode("n1")
	if !ok {
		t.Fatal("expected node n1")
	}
	if got.State != model.StateStarting {
		t.Fatalf("expected starting state after Warm, got %s", got.State)
	}
	if got.Last24h.Known != 1 || got.Last24h.Percent == nil || *got.Last24h.Percent != 100 {
		t.Fatalf("expected preloaded 24h availability, got %+v", got.Last24h)
	}

	// Simulate an overdue latest snapshot turning stale.
	engine.mu.Lock()
	engine.latest["n1"] = model.NodeStatus{
		ID:     "n1",
		Name:   "Node 1",
		Sample: model.Sample{At: t0, State: model.StateOnline, Online: model.Ptr(true)},
	}
	engine.mu.Unlock()

	current = t0.Add(time.Minute)
	stale, _ := engine.GetNode("n1")
	if stale.State != model.StateStale {
		t.Fatalf("expected stale state, got %s", stale.State)
	}
}
