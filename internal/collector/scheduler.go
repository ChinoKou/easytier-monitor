package collector

import (
	"context"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/model"
	"github.com/ChinoKou/easytier-monitor/internal/probe"
)

// Repository defines the persistence operations required by the collector and API layer.
type Repository interface {
	SaveSample(ctx context.Context, nodeID string, sample model.Sample) error
	Availability(ctx context.Context, nodeID string, now time.Time, window time.Duration) (model.Availability, error)
	History(ctx context.Context, nodeID string, rng model.HistoryRange, now time.Time) (model.History, error)
	Prune(ctx context.Context, now time.Time) error
}

// NodeProber executes one probe round for a target.
type NodeProber interface {
	Probe(ctx context.Context, target probe.Target, tracker *probe.Tracker) (model.Sample, error)
}

// Engine schedules staggered probes across targets, persists samples, maintains
// the latest status cache, and serves read queries for the HTTP API.
type Engine struct {
	targets    []probe.Target
	targetByID map[string]probe.Target
	prober     NodeProber
	repo       Repository
	interval   time.Duration
	timeout    time.Duration
	pruneDelay time.Duration
	pruneEvery time.Duration
	logger     *log.Logger
	now        func() time.Time

	mu     sync.RWMutex
	latest map[string]model.NodeStatus
}

// Options configures a collector Engine.
type Options struct {
	Targets    []probe.Target
	Prober     NodeProber
	Repo       Repository
	Interval   time.Duration
	Timeout    time.Duration
	PruneDelay time.Duration
	PruneEvery time.Duration
	Logger     *log.Logger
	Now        func() time.Time
}

// New constructs a decoupled collector Engine.
func New(opts Options) *Engine {
	byID := make(map[string]probe.Target, len(opts.Targets))
	ordered := slices.Clone(opts.Targets)
	for _, t := range ordered {
		byID[t.ID] = t
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	pruneDelay := opts.PruneDelay
	if pruneDelay <= 0 {
		pruneDelay = 5 * time.Minute
	}
	pruneEvery := opts.PruneEvery
	if pruneEvery <= 0 {
		pruneEvery = 24 * time.Hour
	}
	return &Engine{
		targets:    ordered,
		targetByID: byID,
		prober:     opts.Prober,
		repo:       opts.Repo,
		interval:   opts.Interval,
		timeout:    opts.Timeout,
		pruneDelay: pruneDelay,
		pruneEvery: pruneEvery,
		logger:     opts.Logger,
		now:        nowFn,
		latest:     make(map[string]model.NodeStatus, len(ordered)),
	}
}

// Warm preloads trailing 24h/30d availability from storage so restarts do not
// blank out historical uptime while nodes are still starting.
func (e *Engine) Warm(ctx context.Context) {
	now := e.now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()

	for _, t := range e.targets {
		st := model.NodeStatus{
			ID:     t.ID,
			Name:   t.Name,
			Mode:   t.Mode,
			Sample: model.Sample{State: model.StateStarting},
		}
		if day, err := e.repo.Availability(ctx, t.ID, now, 24*time.Hour); err == nil {
			st.Last24h = day
		}
		if month, err := e.repo.Availability(ctx, t.ID, now, 30*24*time.Hour); err == nil {
			st.Last30d = month
		}
		e.latest[t.ID] = st
	}
}

// Run executes all per-node probe workers and the background retention pruner
// until ctx is canceled.
func (e *Engine) Run(ctx context.Context) {
	var wg sync.WaitGroup

	wg.Go(func() { e.runPruner(ctx) })

	staggerStep := e.computeStagger()
	for i, target := range e.targets {
		delay := time.Duration(i) * staggerStep
		wg.Go(func() { e.runTarget(ctx, target, delay) })
	}

	wg.Wait()
}

func (e *Engine) computeStagger() time.Duration {
	if len(e.targets) <= 1 {
		return 0
	}
	step := e.interval / time.Duration(len(e.targets))
	const maxStep = 500 * time.Millisecond
	if step > maxStep {
		step = maxStep
	}
	return step
}

func (e *Engine) runPruner(ctx context.Context) {
	timer := time.NewTimer(e.pruneDelay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}

	ticker := time.NewTicker(e.pruneEvery)
	defer ticker.Stop()

	for {
		if err := e.repo.Prune(ctx, e.now().UTC()); err != nil && ctx.Err() == nil {
			e.logf("prune: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *Engine) runTarget(ctx context.Context, target probe.Target, initialDelay time.Duration) {
	if initialDelay > 0 {
		timer := time.NewTimer(initialDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	var tracker probe.Tracker
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()

	for {
		e.collectOnce(ctx, target, &tracker)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *Engine) collectOnce(ctx context.Context, target probe.Target, tracker *probe.Tracker) {
	sample, err := e.prober.Probe(ctx, target, tracker)
	// Never persist aborted probes when the monitor itself is shutting down.
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		e.logf("[%s] probe: %v", target.ID, err)
	}

	if err := e.repo.SaveSample(ctx, target.ID, sample); err != nil {
		if ctx.Err() != nil {
			return
		}
		e.logf("[%s] storage write: %v", target.ID, err)
	}

	st := model.NodeStatus{
		ID:     target.ID,
		Name:   target.Name,
		Mode:   target.Mode,
		Sample: sample,
	}
	if day, err := e.repo.Availability(ctx, target.ID, sample.At, 24*time.Hour); err != nil {
		if ctx.Err() == nil {
			e.logf("[%s] 24h stats: %v", target.ID, err)
		}
	} else {
		st.Last24h = day
	}
	if month, err := e.repo.Availability(ctx, target.ID, sample.At, 30*24*time.Hour); err != nil {
		if ctx.Err() == nil {
			e.logf("[%s] 30d stats: %v", target.ID, err)
		}
	} else {
		st.Last30d = month
	}

	e.mu.Lock()
	e.latest[target.ID] = st
	e.mu.Unlock()
}

// ListNodes returns status snapshots for all configured nodes in deterministic order.
func (e *Engine) ListNodes() []model.NodeStatus {
	out := make([]model.NodeStatus, 0, len(e.targets))
	for _, t := range e.targets {
		st, _ := e.GetNode(t.ID)
		out = append(out, st)
	}
	return out
}

// GetNode returns the current snapshot for id, synthesizing `stale` if overdue.
func (e *Engine) GetNode(id string) (model.NodeStatus, bool) {
	target, ok := e.targetByID[id]
	if !ok {
		return model.NodeStatus{}, false
	}

	e.mu.RLock()
	st, exists := e.latest[id]
	e.mu.RUnlock()

	if !exists {
		return model.NodeStatus{
			ID:     id,
			Name:   target.Name,
			Mode:   target.Mode,
			Sample: model.Sample{State: model.StateStarting},
		}, true
	}

	if !st.At.IsZero() && e.now().UTC().Sub(st.At) > 2*e.interval+e.timeout {
		st.Sample = model.Sample{
			At:    st.At,
			State: model.StateStale,
		}
	}
	return st, true
}

// GetHistory queries persisted time series and events for id.
func (e *Engine) GetHistory(ctx context.Context, id string, rng model.HistoryRange) (model.History, bool, error) {
	if _, ok := e.targetByID[id]; !ok {
		return model.History{}, false, nil
	}
	h, err := e.repo.History(ctx, id, rng, e.now().UTC())
	return h, true, err
}

func (e *Engine) logf(format string, args ...any) {
	if e.logger != nil {
		e.logger.Printf(format, args...)
	} else {
		log.Printf(format, args...)
	}
}
