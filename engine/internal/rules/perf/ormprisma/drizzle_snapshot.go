package ormprisma

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type drizzleSnapshots map[string]*drizzleSnapshot

type drizzleSnapshot struct {
	ID, PrevID string
	Dialect    string
	Tables     map[string]struct {
		Name                                             string
		Indexes, CompositePrimaryKeys, UniqueConstraints map[string]snapshotKey
	}
	latest        *drizzleSnapshot
	firstRetained int
	procedures    string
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

type drizzleJournal struct {
	Dialect string
	Entries []struct {
		Idx         int
		Tag         string
		Breakpoints bool
	}
}

func (snapshots drizzleSnapshots) readMigration(files vfs.FS, file, coveringFile string) *drizzleSnapshot {
	meta := path.Join(path.Dir(file), "meta")
	var journal drizzleJournal
	if !readDrizzleJSON(files, path.Join(meta, "_journal.json"), &journal) {
		return nil
	}
	target, cover := -1, -1
	previous := -1
	for _, entry := range journal.Entries {
		number := fmt.Sprintf("%04d", entry.Idx)
		if entry.Idx <= previous || !strings.HasPrefix(entry.Tag, number+"_") || strings.ContainsAny(entry.Tag, "/\\:") || strings.Contains(entry.Tag, "..") {
			return nil
		}
		previous = entry.Idx
		if entry.Breakpoints && entry.Tag+".sql" == path.Base(file) {
			target = entry.Idx
		}
		if entry.Breakpoints && entry.Tag+".sql" == path.Base(coveringFile) {
			cover = entry.Idx
		}
	}
	if target < 0 || cover < 0 {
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
	matched := fmt.Sprintf("%04d", target)
	if target != cover || !files.FileExists(path.Join(meta, matched+"_snapshot.json")) {
		if journal.Dialect != "postgresql" {
			return nil
		}
		history, cached := snapshots[meta]
		if !cached {
			history = journal.retainedSnapshots(files, meta, read)
			snapshots[meta] = history
		}
		if history == nil || history.firstRetained <= max(target, cover) {
			return nil
		}
		return history
	}
	snapshot := read(matched)
	if latest := fmt.Sprintf("%04d", previous); snapshot != nil && matched != latest {
		// The same parsed state may also be part of a longer retained chain.
		state := *snapshot
		state.latest = read(latest)
		if state.latest == nil {
			return nil
		}
		return &state
	}
	return snapshot
}

// Repositories that prune older snapshots can still prove a pair with a linked
// sequence of retained states. Both SQL declarations must predate every state.
// A missing snapshot within that sequence is never evidence of pruning.
func (journal drizzleJournal) retainedSnapshots(files vfs.FS, meta string, read func(string) *drizzleSnapshot) *drizzleSnapshot {
	const maxRetainedSnapshots = 16
	names := map[string]bool{}
	for _, name := range files.GetAccessibleEntries(meta).Files {
		if strings.HasSuffix(name, "_snapshot.json") {
			names[name] = true
		}
	}
	if len(names) < 2 || len(names) > maxRetainedSnapshots {
		return nil
	}
	var next *drizzleSnapshot
	seen := map[string]bool{}
	for position := len(journal.Entries) - 1; position >= 0; position-- {
		entry := journal.Entries[position]
		number := fmt.Sprintf("%04d", entry.Idx)
		if !names[number+"_snapshot.json"] {
			if next == nil {
				return nil
			}
			continue
		}
		state := read(number)
		if state == nil || state.ID == "" || seen[state.ID] || next != nil && next.PrevID != state.ID {
			return nil
		}
		seen[state.ID] = true
		retained := *state
		retained.firstRetained = entry.Idx
		retained.latest = next
		next = &retained
	}
	if next == nil || len(seen) != len(names) {
		return nil
	}
	procedures, ok := journal.proceduralSQL(files, path.Dir(meta))
	if !ok {
		return nil
	}
	next.procedures = procedures
	return next
}

// Old snapshots cannot reveal a later index repair executed by a procedure.
// Inspect a bounded local history once, without following filenames from JSON.
func (journal drizzleJournal) proceduralSQL(files vfs.FS, directory string) (string, bool) {
	const maxScripts = 512
	remaining := int64(maxDrizzleMetadataBytes)
	present := map[string]bool{}
	var procedures strings.Builder
	for _, name := range files.GetAccessibleEntries(directory).Files {
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		if len(present) >= maxScripts || strings.ContainsAny(name, "/\\:") {
			return "", false
		}
		present[name] = true
		file := path.Join(directory, name)
		info := files.Stat(file)
		if info == nil || info.Size() > remaining {
			return "", false
		}
		remaining -= info.Size()
		text, ok := files.ReadFile(file)
		if !ok {
			return "", false
		}
		lower := strings.ToLower(text)
		if strings.Contains(lower, "search_path") {
			return "", false
		}
		for statement := range strings.SplitSeq(lower, drizzleBreakpoint) {
			if proceduralBlock.MatchString(statement) || strings.Contains(statement, "execute") {
				procedures.WriteString(statement)
				procedures.WriteByte('\n')
			}
		}
	}
	for _, entry := range journal.Entries {
		if !present[entry.Tag+".sql"] {
			return "", false
		}
	}
	return procedures.String(), true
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

type drizzleV7Snapshot struct {
	Version string `json:"version"`
	Dialect string `json:"dialect"`
	DDL     []struct {
		EntityType string          `json:"entityType"`
		Name       string          `json:"name"`
		Table      string          `json:"table"`
		IsUnique   bool            `json:"isUnique"`
		Where      *string         `json:"where"`
		Columns    json.RawMessage `json:"columns"`
	} `json:"ddl"`
}

// drizzleV7OnlyUniqueIndex reports whether the latest Drizzle v7 snapshot in a sibling
// migrations directory records the named unique index as the sole uniqueness structure
// for those columns on the table (no second unique constraint, primary key, or index).
func drizzleV7OnlyUniqueIndex(files vfs.FS, schemaFile string, table *model.SchemaTable, index comparableIndex, dialect string) bool {
	physical := physicalIndex(index, table)
	if physical.name == "" || len(physical.columns) == 0 || table.DbName == "" {
		return false
	}
	snapshotPath := latestDrizzleV7Snapshot(files, schemaFile)
	if snapshotPath == "" {
		return false
	}
	var snapshot drizzleV7Snapshot
	if !readDrizzleJSON(files, snapshotPath, &snapshot) || snapshot.Version != "7" {
		return false
	}
	snapDialect := snapshot.Dialect
	if snapDialect == "postgresql" {
		snapDialect = "postgres"
	}
	if dialect != "" && snapDialect != dialect {
		return false
	}
	return snapshotHasOnlyUniqueIndex(&snapshot, table.DbName, physical.name, physical.columns)
}

func latestDrizzleV7Snapshot(files vfs.FS, schemaFile string) string {
	dir := path.Dir(strings.ReplaceAll(schemaFile, "\\", "/"))
	for _, base := range []string{dir, path.Dir(dir)} {
		migrations := path.Join(base, "migrations")
		entries := files.GetAccessibleEntries(migrations)
		if len(entries.Directories) == 0 {
			continue
		}
		latest := ""
		for _, sub := range entries.Directories {
			candidate := path.Join(migrations, sub, "snapshot.json")
			if files.FileExists(candidate) && sub > latest {
				latest = sub
			}
		}
		if latest != "" {
			return path.Join(migrations, latest, "snapshot.json")
		}
	}
	return ""
}

func snapshotHasOnlyUniqueIndex(snapshot *drizzleV7Snapshot, tableName, indexName string, columns []string) bool {
	foundTable, foundIndex := false, false
	for _, entry := range snapshot.DDL {
		if entry.EntityType == "tables" && entry.Name == tableName {
			foundTable = true
			continue
		}
		if entry.Table != tableName {
			continue
		}
		switch entry.EntityType {
		case "indexes":
			if !entry.IsUnique || entry.Where != nil {
				continue
			}
			cols, ok := parseV7IndexColumns(entry.Columns)
			if !ok {
				return false
			}
			if entry.Name == indexName {
				if !slicesEqual(cols, columns) {
					return false
				}
				foundIndex = true
			} else if isPrefixCols(cols, columns) {
				return false
			}
		case "uniques", "pks":
			var cols []string
			if json.Unmarshal(entry.Columns, &cols) == nil && isPrefixCols(cols, columns) {
				return false
			}
		}
	}
	return foundTable && foundIndex
}

func parseV7IndexColumns(raw json.RawMessage) ([]string, bool) {
	var objects []struct {
		Value        string `json:"value"`
		IsExpression bool   `json:"isExpression"`
	}
	if json.Unmarshal(raw, &objects) != nil {
		return nil, false
	}
	cols := make([]string, 0, len(objects))
	for _, obj := range objects {
		if obj.IsExpression || obj.Value == "" {
			return nil, true
		}
		cols = append(cols, obj.Value)
	}
	return cols, true
}

func slicesEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func isPrefixCols(longer, shorter []string) bool {
	if len(longer) < len(shorter) || len(shorter) == 0 {
		return false
	}
	for i := range shorter {
		if longer[i] != shorter[i] {
			return false
		}
	}
	return true
}
