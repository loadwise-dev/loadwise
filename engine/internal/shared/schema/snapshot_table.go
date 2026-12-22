// Port of lib/performance/schema/snapshot-table.ts.
package schema

import (
	"fmt"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const defaultPostgresSchema = "public"

// qualifiedNamesOfTables is the memo behind byTables. The TypeScript caches only frozen table directories, which is
// what useSnapshot installs; every table directory the Go engine reads through here belongs to the scan's snapshot too.
var qualifiedNamesOfTables rule.Memo[model.SnapshotTables, map[string]*model.SnapshotTable]

// Only the first dot separates the qualifier. A MongoDB collection can itself contain dots.
// Keep ambiguous names present with an undefined value, so a third match cannot make one unique.
func qualifiedNames(tables model.SnapshotTables) map[string]*model.SnapshotTable {
	return qualifiedNamesOfTables.Get(tables, func() map[string]*model.SnapshotTable {
		names := map[string]*model.SnapshotTable{}
		for _, key := range tables.Keys() {
			dot := indexOfDot(key)
			if dot < 0 {
				continue
			}
			name := key[dot+1:]
			if _, known := names[name]; known {
				names[name] = nil
				continue
			}
			names[name], _ = tables.Get(key)
		}
		return names
	})
}

func indexOfDot(key string) int {
	for index := 0; index < len(key); index++ {
		if key[index] == '.' {
			return index
		}
	}
	return -1
}

// SnapshotTableEntry is snapshotTableEntry: `perf db` keys a table by its qualifier: the PostgreSQL schema, or the
// database name on MySQL and MongoDB (`shop.orders`). A snapshot covers one database, so an unqualified name also
// matches the one key qualified by any schema; two schemas with the same table name stay ambiguous and match none.
// Hand-written snapshots may use the bare name. schema is nil where TypeScript passes undefined; the result is nil
// where it returns undefined.
func SnapshotTableEntry(snapshot *model.SchemaSnapshot, name string, schema *string) *model.SnapshotTable {
	tables := snapshot.Tables
	if tables.Has(name) {
		entry, _ := tables.Get(name)
		return entry
	}
	qualifier := defaultPostgresSchema
	if schema != nil {
		qualifier = *schema
	}
	qualified := fmt.Sprintf("%s.%s", qualifier, name)
	if tables.Has(qualified) {
		entry, _ := tables.Get(qualified)
		return entry
	}
	if schema != nil {
		return nil
	}
	return qualifiedNames(tables)[name]
}
