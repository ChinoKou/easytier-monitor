package model

import "time"

// ProbeMode defines how a monitored node is observed through EasyTier.
type ProbeMode string

const (
	// ModeBasic probes reachability, tunnel latency/loss, and protocol as an
	// isolated foreign client without target network credentials.
	ModeBasic ProbeMode = "basic"

	// ModeFull joins the target's own network (private_mode=true) to verify
	// network membership and collect version and foreign-network load metrics.
	ModeFull ProbeMode = "full"
)

// State represents the observed lifecycle state of a monitored EasyTier node.
type State string

const (
	StateStarting   State = "starting"
	StateConnecting State = "connecting"
	StateOnline     State = "online"
	StateOffline    State = "offline"
	StateUnknown    State = "unknown"
	StateStale      State = "stale"
)

// LoadStats captures foreign-network load served by an online node.
type LoadStats struct {
	Cached  int            `json:"cached_networks"`
	Active  int            `json:"active_networks"`
	Peers   int            `json:"active_peers"`
	Single  int            `json:"single_peer_networks"`
	Multi   int            `json:"multi_peer_networks"`
	Sources map[string]int `json:"network_sources"`
}

// Sample is a single point-in-time observation of a monitored node.
type Sample struct {
	At       time.Time  `json:"checked_at"`
	State    State      `json:"state"`
	Online   *bool      `json:"online"`
	Version  string     `json:"version,omitempty"`
	Protocol string     `json:"tunnel_protocol,omitempty"`
	Latency  *float64   `json:"latency_ms"`
	Loss     *float64   `json:"loss_rate"`
	TCP      *float64   `json:"tcp_latency_ms"`
	TCPOK    *bool      `json:"tcp_online"`
	Load     *LoadStats `json:"load"`
}

// Availability summarizes uptime over a lookback window.
type Availability struct {
	Percent *float64 `json:"uptime_pct"`
	Known   int      `json:"known_samples"`
}

// NodeStatus is the current status snapshot served by the HTTP API.
type NodeStatus struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Mode ProbeMode `json:"mode"`
	Sample
	Last24h Availability `json:"last_24h"`
	Last30d Availability `json:"last_30d"`
}

// Stat accumulates numeric samples without turning missing values into zeros.
type Stat struct {
	Count int     `json:"n"`
	Sum   float64 `json:"sum"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

// Add records a non-nil measurement into the aggregate.
func (s *Stat) Add(v *float64) {
	if v == nil {
		return
	}
	if s.Count == 0 || *v < s.Min {
		s.Min = *v
	}
	if s.Count == 0 || *v > s.Max {
		s.Max = *v
	}
	s.Sum += *v
	s.Count++
}

// BucketMetrics holds rolled-up metrics for a fixed time bucket.
type BucketMetrics struct {
	Samples     int            `json:"samples"`
	LoadSamples int            `json:"load_samples"`
	TCPUp       int            `json:"tcp_online_samples"`
	TCPKnown    int            `json:"tcp_known_samples"`
	Latency     Stat           `json:"latency_ms"`
	TCP         Stat           `json:"tcp_latency_ms"`
	Loss        Stat           `json:"loss_rate"`
	Networks    Stat           `json:"active_networks"`
	Cached      Stat           `json:"cached_networks"`
	Peers       Stat           `json:"active_peers"`
	Single      Stat           `json:"single_peer_networks"`
	Multi       Stat           `json:"multi_peer_networks"`
	Sources     map[string]int `json:"source_sums,omitempty"`
}

// Add folds a single sample into the bucket.
func (b *BucketMetrics) Add(s Sample) {
	b.Samples++
	b.Latency.Add(s.Latency)
	b.TCP.Add(s.TCP)
	b.Loss.Add(s.Loss)
	if s.TCPOK != nil {
		b.TCPKnown++
		if *s.TCPOK {
			b.TCPUp++
		}
	}
	if l := s.Load; l != nil {
		b.LoadSamples++
		active := float64(l.Active)
		cached := float64(l.Cached)
		peers := float64(l.Peers)
		single := float64(l.Single)
		multi := float64(l.Multi)
		b.Networks.Add(&active)
		b.Cached.Add(&cached)
		b.Peers.Add(&peers)
		b.Single.Add(&single)
		b.Multi.Add(&multi)
		if len(l.Sources) > 0 {
			if b.Sources == nil {
				b.Sources = make(map[string]int, len(l.Sources))
			}
			for k, v := range l.Sources {
				b.Sources[k] += v
			}
		}
	}
}

// HistoryPoint is an aggregated point in a bucketed time series.
type HistoryPoint struct {
	At            time.Time `json:"at"`
	OnlineSamples int       `json:"online_samples"`
	KnownSamples  int       `json:"known_samples"`
	BucketMetrics
}

// Event records a node state transition.
type Event struct {
	At    time.Time `json:"at"`
	State State     `json:"state"`
}

// HistoryRange enumerates supported history query windows.
type HistoryRange string

const (
	Range1h  HistoryRange = "1h"
	Range24h HistoryRange = "24h"
	Range7d  HistoryRange = "7d"
	Range30d HistoryRange = "30d"
)

// HistorySpec maps a HistoryRange to its lookback duration and bucket step.
func (r HistoryRange) Spec() (duration time.Duration, stepSeconds int64, ok bool) {
	switch r {
	case Range1h:
		return time.Hour, 0, true
	case Range24h, "":
		return 24 * time.Hour, 60, true
	case Range7d:
		return 7 * 24 * time.Hour, 3600, true
	case Range30d:
		return 30 * 24 * time.Hour, 3600, true
	default:
		return 0, 0, false
	}
}

// History is the payload returned by GET /api/nodes/{id}/history.
type History struct {
	ID              string    `json:"id"`
	Range           string    `json:"range"`
	StepSeconds     int64     `json:"step_seconds"`
	From            time.Time `json:"from"`
	Points          []any     `json:"points"`
	Events          []Event   `json:"events"`
	EventsTruncated bool      `json:"events_truncated,omitempty"`
}

// Ptr returns a pointer to a copy of v.
func Ptr[T any](v T) *T { return &v }
