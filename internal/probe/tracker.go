package probe

import (
	"math"
	"strings"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/easytier"
	"github.com/ChinoKou/easytier-monitor/internal/model"
)

const (
	offlineMissThreshold = 2
	ospfWarmupDuration   = 10 * time.Second
	defaultSourceLabel   = "其他"
)

// Tracker is a pure per-node state machine that turns raw EasyTier observations
// into normalized Samples without side effects.
type Tracker struct {
	misses         int
	connectedSince time.Time
	connectionID   string
}

// Observe updates the tracker with a new observation at timestamp at.
func (t *Tracker) Observe(at time.Time, mode model.ProbeMode, o easytier.Observation, err error, sourceRules map[string]string) model.Sample {
	s := model.Sample{
		At:    at,
		State: model.StateUnknown,
	}

	if !o.Connected {
		t.connectedSince = time.Time{}
		t.connectionID = ""
	}

	// Local RPC failure while disconnected: report unknown without resetting misses,
	// so an already-offline node does not flap back through connecting.
	if err != nil && !o.Connected {
		return s
	}

	if !o.Connected {
		t.misses++
		if t.misses >= offlineMissThreshold {
			s.State = model.StateOffline
			s.Online = model.Ptr(false)
		} else {
			s.State = model.StateConnecting
		}
		return s
	}

	t.misses = 0
	if t.connectedSince.IsZero() || t.connectionID != o.ConnectionID {
		t.connectedSince = at
		t.connectionID = o.ConnectionID
	}

	s.State = model.StateOnline
	s.Online = model.Ptr(true)
	s.Version = o.Version
	s.Protocol = o.Protocol

	if o.LatencyUS > 0 {
		s.Latency = model.Ptr(float64(o.LatencyUS) / 1000)
	}
	loss := float64(o.Loss)
	if !math.IsNaN(loss) && loss >= 0 && loss <= 1 {
		s.Loss = &loss
	}

	// Large OSPF foreign-network snapshots arrive incrementally after reconnect;
	// only ModeFull queries and reports load after the initial warmup window.
	if mode == model.ModeFull && err == nil && at.Sub(t.connectedSince) >= ospfWarmupDuration {
		s.Load = computeLoad(o, sourceRules)
	}
	return s
}

func computeLoad(o easytier.Observation, rules map[string]string) *model.LoadStats {
	if o.Counts == nil {
		return nil
	}
	stats := &model.LoadStats{
		Cached:  int(o.Counts.NetworkCount),
		Sources: make(map[string]int),
	}
	for _, netInfo := range o.Networks {
		size := len(netInfo.PeerIds)
		if size == 0 {
			continue
		}
		stats.Active++
		stats.Peers += size
		if size == 1 {
			stats.Single++
		} else {
			stats.Multi++
		}
		label := classifySource(netInfo.NetworkName, rules)
		stats.Sources[label]++
	}

	// Summary and global list are fetched in two RPCs; discard torn snapshots.
	if stats.Cached < stats.Active || int(o.Counts.PeerCount) != stats.Peers {
		return nil
	}
	return stats
}

func classifySource(networkName string, rules map[string]string) string {
	label := defaultSourceLabel
	bestLen := 0
	for prefix, candidate := range rules {
		if len(prefix) > bestLen && strings.HasPrefix(networkName, prefix) {
			label = candidate
			bestLen = len(prefix)
		}
	}
	return label
}
