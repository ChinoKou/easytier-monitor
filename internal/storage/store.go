package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "modernc.org/sqlite"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

const (
	stepMinute = int64(60)
	stepHour   = int64(3600)

	rawRetentionDays    = 7
	minuteRetentionDays = 90
	hourRetentionDays   = 365
	eventRetentionDays  = 365

	maxHistoryEvents = 500
)

// Store wraps SQLite with Bun ORM using separated writer and reader pools
// (in WAL mode) so public HTTP history queries never stall collector writes.
type Store struct {
	writer   *bun.DB
	reader   *bun.DB
	inMemory bool
}

// Open initializes or opens the SQLite database at path and ensures tables and indexes exist.
func Open(ctx context.Context, path string) (*Store, error) {
	inMemory := path == ":memory:"
	if !inMemory {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create storage directory: %w", err)
		}
	}

	writeSQL, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open writer sqlite: %w", err)
	}
	writeSQL.SetMaxOpenConns(1)
	writeSQL.SetMaxIdleConns(1)

	writer := bun.NewDB(writeSQL, sqlitedialect.New())
	if err := configureWriter(ctx, writer, inMemory); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if err := migrate(ctx, writer); err != nil {
		_ = writer.Close()
		return nil, err
	}

	var reader *bun.DB
	if inMemory {
		reader = writer
	} else {
		readSQL, err := sql.Open("sqlite", path)
		if err != nil {
			_ = writer.Close()
			return nil, fmt.Errorf("open reader sqlite: %w", err)
		}
		readSQL.SetMaxOpenConns(4)
		readSQL.SetMaxIdleConns(4)
		reader = bun.NewDB(readSQL, sqlitedialect.New())
		if err := configureReader(ctx, reader); err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return nil, err
		}
	}

	return &Store{
		writer:   writer,
		reader:   reader,
		inMemory: inMemory,
	}, nil
}

// Close closes both reader and writer database handles.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var errs []error
	if !s.inMemory && s.reader != nil {
		errs = append(errs, s.reader.Close())
	}
	if s.writer != nil {
		errs = append(errs, s.writer.Close())
	}
	return errors.Join(errs...)
}

func configureWriter(ctx context.Context, db *bun.DB, inMemory bool) error {
	pragmas := []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA temp_store = MEMORY",
	}
	if !inMemory {
		pragmas = append([]string{
			"PRAGMA journal_mode = WAL",
			"PRAGMA synchronous = NORMAL",
		}, pragmas...)
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("apply writer pragma %q: %w", p, err)
		}
	}
	return nil
}

func configureReader(ctx context.Context, db *bun.DB) error {
	for _, p := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA query_only = ON",
		"PRAGMA temp_store = MEMORY",
	} {
		if _, err := db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("apply reader pragma %q: %w", p, err)
		}
	}
	return nil
}

func migrate(ctx context.Context, db *bun.DB) error {
	models := []any{
		(*SampleRow)(nil),
		(*BucketRow)(nil),
		(*EventRow)(nil),
	}
	for _, m := range models {
		if _, err := db.NewCreateTable().Model(m).IfNotExists().Exec(ctx); err != nil {
			return fmt.Errorf("create table %T: %w", m, err)
		}
	}

	indexes := []struct {
		name  string
		model any
		cols  []string
	}{
		{name: "idx_samples_ts", model: (*SampleRow)(nil), cols: []string{"ts"}},
		{name: "idx_buckets_step_ts", model: (*BucketRow)(nil), cols: []string{"step", "ts"}},
		{name: "idx_events_ts", model: (*EventRow)(nil), cols: []string{"ts"}},
	}
	for _, idx := range indexes {
		if _, err := db.NewCreateIndex().
			Model(idx.model).
			Index(idx.name).
			Column(idx.cols...).
			IfNotExists().
			Exec(ctx); err != nil {
			return fmt.Errorf("create index %s: %w", idx.name, err)
		}
	}
	return nil
}

// SaveSample atomically persists a raw sample, records any state transition event,
// and folds metrics into the 1-minute and 1-hour rollup buckets.
func (s *Store) SaveSample(ctx context.Context, nodeID string, sample model.Sample) error {
	raw, err := json.Marshal(sample)
	if err != nil {
		return fmt.Errorf("marshal sample: %w", err)
	}
	ts := sample.At.UTC().Unix()

	return s.writer.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		row := SampleRow{Node: nodeID, TS: ts, Data: string(raw)}
		res, err := tx.NewInsert().Model(&row).Ignore().Exec(ctx)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil || affected == 0 {
			return err
		}

		if err := recordEventIfChanged(ctx, tx, nodeID, ts, sample.State); err != nil {
			return err
		}

		up, known := 0, 0
		if sample.Online != nil {
			known = 1
			if *sample.Online {
				up = 1
			}
		}

		for _, step := range []int64{stepMinute, stepHour} {
			if err := foldBucket(ctx, tx, nodeID, step, ts, up, known, sample); err != nil {
				return err
			}
		}
		return nil
	})
}

func recordEventIfChanged(ctx context.Context, tx bun.Tx, nodeID string, ts int64, state model.State) error {
	var latest EventRow
	err := tx.NewSelect().
		Model(&latest).
		Column("state").
		Where("node = ?", nodeID).
		OrderExpr("ts DESC").
		Limit(1).
		Scan(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && latest.State == string(state) {
		return nil
	}
	ev := EventRow{Node: nodeID, TS: ts, State: string(state)}
	_, err = tx.NewInsert().Model(&ev).Ignore().Exec(ctx)
	return err
}

func foldBucket(ctx context.Context, tx bun.Tx, nodeID string, step, ts int64, up, known int, sample model.Sample) error {
	bucketTS := ts - (ts % step)

	var existing BucketRow
	var metrics model.BucketMetrics
	err := tx.NewSelect().
		Model(&existing).
		Column("data").
		Where("node = ? AND step = ? AND ts = ?", nodeID, step, bucketTS).
		Scan(ctx)
	if err == nil {
		if err := json.Unmarshal([]byte(existing.Data), &metrics); err != nil {
			return fmt.Errorf("unmarshal bucket(step=%d): %w", step, err)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	metrics.Add(sample)
	encoded, err := json.Marshal(metrics)
	if err != nil {
		return fmt.Errorf("marshal bucket(step=%d): %w", step, err)
	}

	row := BucketRow{
		Node:  nodeID,
		Step:  step,
		TS:    bucketTS,
		Up:    up,
		Known: known,
		Data:  string(encoded),
	}
	_, err = tx.NewInsert().
		Model(&row).
		On("CONFLICT (node, step, ts) DO UPDATE").
		Set("up = up + EXCLUDED.up").
		Set("known = known + EXCLUDED.known").
		Set("data = EXCLUDED.data").
		Exec(ctx)
	return err
}

// Availability computes uptime over the trailing window ending at now.
// Windows <= 48h use 1-minute buckets; longer windows (e.g. 30d) use 1-hour
// buckets to avoid scanning tens of thousands of rows per tick.
func (s *Store) Availability(ctx context.Context, nodeID string, now time.Time, window time.Duration) (model.Availability, error) {
	step := stepMinute
	truncateUnit := time.Minute
	if window > 48*time.Hour {
		step = stepHour
		truncateUnit = time.Hour
	}
	since := now.UTC().Add(-window).Truncate(truncateUnit).Unix()

	var agg uptimeAggregate
	err := s.reader.NewSelect().
		Model((*BucketRow)(nil)).
		ColumnExpr("COALESCE(SUM(up), 0) AS up").
		ColumnExpr("COALESCE(SUM(known), 0) AS known").
		Where("node = ? AND step = ? AND ts >= ?", nodeID, step, since).
		Scan(ctx, &agg)
	if err != nil {
		return model.Availability{}, err
	}

	avail := model.Availability{Known: agg.Known}
	if agg.Known > 0 {
		avail.Percent = model.Ptr(100 * float64(agg.Up) / float64(agg.Known))
	}
	return avail, nil
}

// History returns time-series points and state transition events for nodeID over rng.
func (s *Store) History(ctx context.Context, nodeID string, rng model.HistoryRange, now time.Time) (model.History, error) {
	dur, step, ok := rng.Spec()
	if !ok {
		return model.History{}, fmt.Errorf("unsupported history range %q", rng)
	}
	if rng == "" {
		rng = model.Range24h
	}
	from := now.UTC().Add(-dur)
	if step > 0 {
		from = from.Truncate(time.Duration(step) * time.Second)
	}

	out := model.History{
		ID:          nodeID,
		Range:       string(rng),
		StepSeconds: step,
		From:        from,
		Points:      []any{},
		Events:      []model.Event{},
	}

	if step == 0 {
		var rows []SampleRow
		if err := s.reader.NewSelect().
			Model(&rows).
			Column("data").
			Where("node = ? AND ts >= ?", nodeID, from.Unix()).
			OrderExpr("ts ASC").
			Scan(ctx); err != nil {
			return out, err
		}
		out.Points = make([]any, 0, len(rows))
		for _, r := range rows {
			out.Points = append(out.Points, json.RawMessage(r.Data))
		}
	} else {
		var rows []BucketRow
		if err := s.reader.NewSelect().
			Model(&rows).
			Where("node = ? AND step = ? AND ts >= ?", nodeID, step, from.Unix()).
			OrderExpr("ts ASC").
			Scan(ctx); err != nil {
			return out, err
		}
		out.Points = make([]any, 0, len(rows))
		for _, r := range rows {
			var m model.BucketMetrics
			if err := json.Unmarshal([]byte(r.Data), &m); err != nil {
				return out, fmt.Errorf("unmarshal bucket(ts=%d): %w", r.TS, err)
			}
			out.Points = append(out.Points, model.HistoryPoint{
				At:            time.Unix(r.TS, 0).UTC(),
				OnlineSamples: r.Up,
				KnownSamples:  r.Known,
				BucketMetrics: m,
			})
		}
	}

	var eventRows []EventRow
	if err := s.reader.NewSelect().
		Model(&eventRows).
		Where("node = ? AND ts >= ?", nodeID, from.Unix()).
		OrderExpr("ts DESC").
		Limit(maxHistoryEvents + 1).
		Scan(ctx); err != nil {
		return out, err
	}
	if len(eventRows) > maxHistoryEvents {
		out.EventsTruncated = true
		eventRows = eventRows[:maxHistoryEvents]
	}
	out.Events = make([]model.Event, 0, len(eventRows))
	for _, r := range eventRows {
		out.Events = append(out.Events, model.Event{
			At:    time.Unix(r.TS, 0).UTC(),
			State: model.State(r.State),
		})
	}
	return out, nil
}

// Prune removes expired samples, buckets, and events using indexed timestamp lookups,
// then performs a passive WAL checkpoint and planner optimization.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	now = now.UTC()

	if _, err := s.writer.NewDelete().
		Model((*SampleRow)(nil)).
		Where("ts < ?", now.AddDate(0, 0, -rawRetentionDays).Unix()).
		Exec(ctx); err != nil {
		return fmt.Errorf("prune samples: %w", err)
	}
	if _, err := s.writer.NewDelete().
		Model((*BucketRow)(nil)).
		Where("step = ? AND ts < ?", stepMinute, now.AddDate(0, 0, -minuteRetentionDays).Unix()).
		Exec(ctx); err != nil {
		return fmt.Errorf("prune minute buckets: %w", err)
	}
	if _, err := s.writer.NewDelete().
		Model((*BucketRow)(nil)).
		Where("step = ? AND ts < ?", stepHour, now.AddDate(0, 0, -hourRetentionDays).Unix()).
		Exec(ctx); err != nil {
		return fmt.Errorf("prune hour buckets: %w", err)
	}
	if _, err := s.writer.NewDelete().
		Model((*EventRow)(nil)).
		Where("ts < ?", now.AddDate(0, 0, -eventRetentionDays).Unix()).
		Exec(ctx); err != nil {
		return fmt.Errorf("prune events: %w", err)
	}

	if !s.inMemory {
		_, _ = s.writer.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	}
	_, _ = s.writer.ExecContext(ctx, "PRAGMA optimize")
	return nil
}
