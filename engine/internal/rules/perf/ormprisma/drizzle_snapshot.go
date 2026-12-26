package ormprisma

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type drizzleSnapshots map[string]*drizzleSnapshot

type drizzleSnapshot struct {
	Dialect string
	Tables  map[string]struct {
		Name                                             string
		Indexes, CompositePrimaryKeys, UniqueConstraints map[string]snapshotKey
	}
	latest *drizzleSnapshot
}

type snapshotKey struct {
	Name, Method, Where string
	IsUnique            *bool
	Columns             []any
}

const maxDrizzleMetadataBytes = 2 * 1024 * 1024

func readDrizzleJSON(files vfs.FS, file string, result any) bool {
	if info := files.Stat(file); info == nil || info.Size() > maxDrizzleMetadataBytes {
		return false
	}
	text, ok := files.ReadFile(file)
	return ok && json.Unmarshal([]byte(text), result) == nil
}

func (snapshots drizzleSnapshots) readMigration(files vfs.FS, file string) *drizzleSnapshot {
	meta := path.Join(path.Dir(file), "meta")
	var journal struct {
		Dialect string
		Entries []struct {
			Idx         int
			Tag         string
			Breakpoints bool
		}
	}
	if !readDrizzleJSON(files, path.Join(meta, "_journal.json"), &journal) {
		return nil
	}
	tag := strings.TrimSuffix(path.Base(file), ".sql")
	var matched string
	previous := -1
	for _, entry := range journal.Entries {
		number := fmt.Sprintf("%04d", entry.Idx)
		if entry.Idx <= previous || !strings.HasPrefix(entry.Tag, number+"_") {
			return nil
		}
		previous = entry.Idx
		if entry.Tag == tag && entry.Breakpoints {
			matched = number
		}
	}
	if matched == "" {
		return nil
	}
	read := func(number string) *drizzleSnapshot {
		name := path.Join(meta, number+"_snapshot.json")
		if snapshot, ok := snapshots[name]; ok {
			return snapshot
		}
		var snapshot drizzleSnapshot
		if !readDrizzleJSON(files, name, &snapshot) || snapshot.Dialect != journal.Dialect {
			return nil
		}
		if snapshot.Dialect == "postgresql" {
			snapshot.Dialect = "postgres"
		}
		snapshots[name] = &snapshot
		return &snapshot
	}
	snapshot := read(matched)
	if latest := fmt.Sprintf("%04d", previous); snapshot != nil && matched != latest {
		snapshot.latest = read(latest)
		if snapshot.latest == nil {
			return nil
		}
	}
	return snapshot
}

// MySQL may render a named unique index as CONSTRAINT ... UNIQUE. Only accept
// that spelling for a cover which the migration and latest snapshots both store
// as an index. The object being removed must still match exactly.
func (snapshot *drizzleSnapshot) matchCover(name string, index, covering drizzleIndex) (drizzleIndex, bool) {
	if snapshot.matches(name, index, covering) {
		return covering, true
	}
	if snapshot.Dialect != "mysql" || !covering.constraint || !covering.unique || covering.primary || covering.name == "" {
		return covering, false
	}
	for _, state := range []*drizzleSnapshot{snapshot, snapshot.latest} {
		if state == nil {
			continue
		}
		if _, ambiguous := state.Tables[name].UniqueConstraints[covering.name]; ambiguous {
			return covering, false
		}
	}
	covering.constraint = false
	return covering, snapshot.matches(name, index, covering)
}

func (snapshot *drizzleSnapshot) matches(name string, index, covering drizzleIndex) bool {
	key := name
	if snapshot.latest != nil && !snapshot.latest.matches(name, index, covering) {
		return false
	}
	if snapshot.Dialect == "postgres" {
		key = "public." + name
	}
	table := snapshot.Tables[key]
	if table.Name != name || index.constraint || !table.Indexes[index.name].matches(index, false) {
		return false
	}
	if covering.primary {
		for _, primary := range table.CompositePrimaryKeys {
			if primary.matches(covering, true) {
				return true
			}
		}
		return false
	}
	if covering.constraint {
		return covering.unique && table.UniqueConstraints[covering.name].matches(covering, true)
	}
	return table.Indexes[covering.name].matches(covering, false)
}

func (key snapshotKey) matches(index drizzleIndex, constraint bool) bool {
	if key.Name == "" || (index.name != "" && key.Name != index.name) || len(index.columns) == 0 || len(key.Columns) != len(index.columns) {
		return false
	}
	if !constraint && (key.IsUnique == nil || *key.IsUnique != index.unique || key.Where != "" || key.Method != "" && key.Method != "btree") {
		return false
	}
	for i, column := range index.columns {
		if key.Columns[i] == column {
			continue
		}
		// PostgreSQL snapshots encode each index column as an object.
		field, _ := key.Columns[i].(map[string]any)
		if field["expression"] != column || field["isExpression"] != false || field["asc"] != true {
			return false
		}
		if field["opclass"] != nil || field["nulls"] != nil && field["nulls"] != "last" {
			return false
		}
	}
	return true
}
