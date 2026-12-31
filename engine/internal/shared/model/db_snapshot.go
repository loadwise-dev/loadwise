// Types of the database snapshot, which `perf db` (lib/performance/db) writes and the schema rules read.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// Version 1 of the schema snapshot `db --schema-snapshot` writes. It holds no URL, host, user, query text or row data.

type SnapshotIndex struct {
	Name      string
	Keys      []IndexKey
	Unique    bool
	Primary   bool
	Method    string
	Predicate string
}

// SnapshotForeignKeyReference is the `references` member of a snapshot foreign key.
type SnapshotForeignKeyReference struct {
	Table   string
	Columns []string
}

type SnapshotForeignKey struct {
	Name       string
	Columns    []string
	References SnapshotForeignKeyReference
}

type SnapshotTable struct {
	RowEstimate *int
	SizeBytes   *int
	Indexes     []SnapshotIndex
	ForeignKeys []SnapshotForeignKey
}

// SnapshotTables are the snapshot's tables by name.
type SnapshotTables = *jskit.Map[string, *SnapshotTable]

// RoundTrip is the round-trip latency of a trivial probe, measured from the CLI host. Its kind is always "measured" and
// measuredFrom always "cli-host".
type RoundTrip struct {
	MedianMs float64
	Runs     int
}

type SchemaSnapshot struct {
	Version       int
	Dialect       string
	ServerVersion string
	CapturedAt    string
	RoundTrip     *RoundTrip
	StatsAgeDays  *float64
	Tables        SnapshotTables
}
