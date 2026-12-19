package storage

import "github.com/uptrace/bun"

// SampleRow stores raw per-probe samples in the `samples` table.
type SampleRow struct {
	bun.BaseModel `bun:"table:samples,alias:s"`

	Node string `bun:"node,pk"`
	TS   int64  `bun:"ts,pk"`
	Data string `bun:"data,notnull"`
}

// BucketRow stores rolled-up 1-minute (step=60) and 1-hour (step=3600) aggregates.
type BucketRow struct {
	bun.BaseModel `bun:"table:buckets,alias:b"`

	Node  string `bun:"node,pk"`
	Step  int64  `bun:"step,pk"`
	TS    int64  `bun:"ts,pk"`
	Up    int    `bun:"up,notnull"`
	Known int    `bun:"known,notnull"`
	Data  string `bun:"data,notnull"`
}

// EventRow records state transitions for a monitored node.
type EventRow struct {
	bun.BaseModel `bun:"table:events,alias:e"`

	Node  string `bun:"node,pk"`
	TS    int64  `bun:"ts,pk"`
	State string `bun:"state,notnull"`
}

// uptimeAggregate maps aggregated SUM(up), SUM(known) results.
type uptimeAggregate struct {
	Up    int `bun:"up"`
	Known int `bun:"known"`
}
