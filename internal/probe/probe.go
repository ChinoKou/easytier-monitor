package probe

import (
	"context"
	"net"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/easytier"
	"github.com/ChinoKou/easytier-monitor/internal/model"
)

// CoreReader abstracts reading live state for a single EasyTier instance.
type CoreReader interface {
	Read(ctx context.Context, instanceID string, mode model.ProbeMode) (easytier.Observation, error)
}

// TCPProber measures TCP handshake reachability and latency.
type TCPProber interface {
	Measure(ctx context.Context, addr string) (latencyMS *float64, ok bool)
}

// NetTCPProber implements TCPProber using standard net.Dialer.
type NetTCPProber struct {
	Dialer net.Dialer
}

// Measure dials addr over TCP and reports round-trip handshake time in milliseconds.
func (p NetTCPProber) Measure(ctx context.Context, addr string) (*float64, bool) {
	start := time.Now()
	conn, err := p.Dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, false
	}
	ms := float64(time.Since(start).Microseconds()) / 1000
	_ = conn.Close()
	return &ms, true
}

// Target describes a single node to probe.
type Target struct {
	ID      string
	Name    string
	Mode    model.ProbeMode
	TCPPing string
}

// Prober combines EasyTier RPC inspection and optional independent TCP probing.
type Prober struct {
	Core        CoreReader
	TCP         TCPProber
	SourceRules map[string]string
	Timeout     time.Duration
	Now         func() time.Time
}

// Probe executes one observation cycle for target using its per-node tracker.
func (p *Prober) Probe(parent context.Context, target Target, tracker *Tracker) (model.Sample, error) {
	nowFn := p.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	at := nowFn().UTC()

	ctx, cancel := context.WithTimeout(parent, p.Timeout)
	defer cancel()

	type tcpResult struct {
		ms *float64
		ok bool
	}
	var tcpCh chan tcpResult
	if target.TCPPing != "" && p.TCP != nil {
		tcpCh = make(chan tcpResult, 1)
		go func() {
			ms, ok := p.TCP.Measure(ctx, target.TCPPing)
			tcpCh <- tcpResult{ms: ms, ok: ok}
		}()
	}

	obs, err := p.Core.Read(ctx, target.ID, target.Mode)
	sample := tracker.Observe(at, target.Mode, obs, err, p.SourceRules)

	if tcpCh != nil {
		res := <-tcpCh
		sample.TCP = res.ms
		sample.TCPOK = model.Ptr(res.ok)
	}
	return sample, err
}
