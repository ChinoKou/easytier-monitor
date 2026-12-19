package probe

import (
	"errors"
	"testing"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/easytier"
	"github.com/ChinoKou/easytier-monitor/internal/model"
)

func TestTrackerIdleZeroLoadAfterWarmup(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	obs := easytier.Observation{
		Connected:    true,
		RouteFound:   true,
		ConnectionID: "c1",
		Version:      "2.7.1",
		Protocol:     "tcp",
		LatencyUS:    0, // sub-microsecond or unmeasured latency
		Loss:         0.25,
		Counts:       &easytier.Counts{NetworkCount: 0, PeerCount: 0},
	}

	s0 := tr.Observe(t0, model.ModeFull, obs, nil, nil)
	if s0.State != model.StateOnline || s0.Online == nil || !*s0.Online {
		t.Fatalf("expected online, got %+v", s0)
	}
	if s0.Loss == nil || *s0.Loss != 0.25 {
		t.Fatalf("expected loss_rate even when LatencyUS==0, got %+v", s0.Loss)
	}
	if s0.Load != nil {
		t.Fatalf("expected load nil during 10s warmup, got %+v", s0.Load)
	}

	s1 := tr.Observe(t0.Add(10*time.Second), model.ModeFull, obs, nil, nil)
	if s1.Load == nil || s1.Load.Cached != 0 || s1.Load.Active != 0 || s1.Load.Peers != 0 {
		t.Fatalf("expected zero LoadStats after warmup, got %+v", s1.Load)
	}
}

func TestTrackerBasicModeKeepsLoadNil(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	obs := easytier.Observation{
		Connected:    true,
		ConnectionID: "c-basic",
		Protocol:     "tcp",
		LatencyUS:    42000,
		Loss:         0.01,
		Counts:       &easytier.Counts{NetworkCount: 0, PeerCount: 0},
	}
	_ = tr.Observe(t0, model.ModeBasic, obs, nil, nil)
	s := tr.Observe(t0.Add(30*time.Second), model.ModeBasic, obs, nil, nil)
	if s.State != model.StateOnline || s.Latency == nil || *s.Latency != 42 || s.Load != nil {
		t.Fatalf("unexpected basic mode sample: %+v", s)
	}
}

func TestTrackerOfflineDoesNotFlapAfterTransientRPCError(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	if s := tr.Observe(t0, model.ModeFull, easytier.Observation{}, nil, nil); s.State != model.StateConnecting {
		t.Fatalf("1st miss should be connecting, got %s", s.State)
	}
	if s := tr.Observe(t0.Add(15*time.Second), model.ModeFull, easytier.Observation{}, nil, nil); s.State != model.StateOffline {
		t.Fatalf("2nd miss should be offline, got %s", s.State)
	}
	if s := tr.Observe(t0.Add(30*time.Second), model.ModeFull, easytier.Observation{}, errors.New("rpc timeout"), nil); s.State != model.StateUnknown {
		t.Fatalf("RPC error should be unknown, got %s", s.State)
	}
	// Next clean disconnected poll must remain offline instead of flapping back to connecting.
	if s := tr.Observe(t0.Add(45*time.Second), model.ModeFull, easytier.Observation{}, nil, nil); s.State != model.StateOffline {
		t.Fatalf("expected offline after transient unknown, got %s", s.State)
	}
}

func TestTrackerLoadClassificationAndTornSnapshot(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	rules := map[string]string{
		"app-":      "generic",
		"app-game-": "game",
	}

	base := easytier.Observation{
		Connected:    true,
		ConnectionID: "c1",
		Counts:       &easytier.Counts{NetworkCount: 4, PeerCount: 4},
		Networks: []*easytier.Network{
			{NetworkName: "app-game-room1", PeerIds: []uint32{1, 2}},
			{NetworkName: "app-other", PeerIds: []uint32{3}},
			{NetworkName: "random-net", PeerIds: []uint32{4}},
		},
	}

	_ = tr.Observe(t0, model.ModeFull, base, nil, rules)
	s := tr.Observe(t0.Add(15*time.Second), model.ModeFull, base, nil, rules)
	if s.Load == nil {
		t.Fatalf("expected non-nil load")
	}
	if s.Load.Cached != 4 || s.Load.Active != 3 || s.Load.Peers != 4 || s.Load.Single != 2 || s.Load.Multi != 1 {
		t.Fatalf("unexpected load counts: %+v", s.Load)
	}
	if s.Load.Sources["game"] != 1 || s.Load.Sources["generic"] != 1 || s.Load.Sources["其他"] != 1 {
		t.Fatalf("unexpected source classification: %+v", s.Load.Sources)
	}

	// Torn snapshot: PeerCount mismatch must drop load to nil.
	torn := base
	torn.Counts = &easytier.Counts{NetworkCount: 4, PeerCount: 99}
	sTorn := tr.Observe(t0.Add(30*time.Second), model.ModeFull, torn, nil, rules)
	if sTorn.Load != nil {
		t.Fatalf("expected torn snapshot to return nil load, got %+v", sTorn.Load)
	}
}
