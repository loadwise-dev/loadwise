package schema

import (
	"maps"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// databaseEngine is the engine that a folder or a word of a file name spells, or "".
func databaseEngine(name string) string {
	switch name = strings.ToLower(name); name {
	case "postgres", "postgresql", "pgsql", "pg":
		return "postgres"
	case "sqlite", "sqlite3":
		return "sqlite"
	case "sqlserver", "mssql":
		return "sqlserver"
	case "cockroach", "cockroachdb":
		return "cockroach"
	case "mysql", "mariadb", "oracle", "hsqldb", "h2", "db2", "derby":
		return name
	}
	return ""
}

// engineLabel is one place where a path names an engine. Files whose labels share a slot are alternatives when they
// name different engines, as `init_pg.sql` and `init_mysql.sql` do.
type engineLabel struct {
	slot, engine string
	// explicit labels follow a convention for scripts that only one engine runs, such as a folder or `.mysql.sql`.
	explicit bool
}

const engineSlot = "*"

func fileNameLabels(folder, filename string) []engineLabel {
	stem, isScript := strings.CutSuffix(path.Base(filename), ".sql")
	if !isScript {
		return nil
	}
	if engine := databaseEngine(stem); engine != "" {
		return []engineLabel{{slot: path.Join(folder, engineSlot), engine: engine, explicit: true}}
	}
	const separators = "_.-"
	var labels []engineLabel
	if last := strings.LastIndexAny(stem, separators); last > 0 {
		if engine := databaseEngine(stem[last+1:]); engine != "" {
			labels = append(labels, engineLabel{path.Join(folder, stem[:last+1]+engineSlot), engine, stem[last] == '.'})
		}
	}
	if first := strings.IndexAny(stem, separators); first > 0 {
		if engine := databaseEngine(stem[:first]); engine != "" {
			labels = append(labels, engineLabel{path.Join(folder, engineSlot+stem[first:]), engine, false})
		}
	}
	return labels
}

// engineLabels lists what a script's path below its migrations folder says about the engine, outermost folder first.
func engineLabels(directory, filename string) []engineLabel {
	var labels []engineLabel
	folder := directory
	below := strings.TrimPrefix(path.Dir(filename), directory)
	for _, segment := range strings.FieldsFunc(below, func(letter rune) bool { return letter == '/' }) {
		if engine := databaseEngine(segment); engine != "" {
			labels = append(labels, engineLabel{path.Join(folder, engineSlot), engine, true})
		}
		folder = path.Join(folder, segment)
	}
	return append(labels, fileNameLabels(folder, filename)...)
}

// engineHistories separates the schemas that one migrations folder keeps for several database engines.
type engineHistories struct {
	// ofFile is the engine whose scripts a file belongs to; a file without one runs on every engine.
	ofFile map[string]string
	// engines are the separated engines of each migrations folder.
	engines map[string][]string
	// separateRoot marks the folders whose scripts without an engine are one more full schema, not a shared part.
	separateRoot map[string]bool
	// unproven are scripts whose names may only describe their subject, so they stay in the common history.
	unproven map[string]bool
}

// labelledScript is one script that a slot offers for an engine.
type labelledScript struct {
	file, engine string
}

func newEngineHistories() *engineHistories {
	return &engineHistories{ofFile: map[string]string{}, engines: map[string][]string{}, separateRoot: map[string]bool{}, unproven: map[string]bool{}}
}

// scriptTables are the tables that a script creates and those it removes or renames. A creation that allows the table
// to exist is in ensured, apart from the plain ones in created.
type scriptTables struct {
	created, ensured map[string]bool
	removed          []string
}

// A temporary table lives in its own session, so several scripts can create the same one.
var createdTableName = regexp.MustCompile("(?i)\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?([\\w.`\"\\[\\]]+)")

func scriptTablesIn(text, filename string, events []migrationEvent) scriptTables {
	tables := scriptTables{created: map[string]bool{}, ensured: map[string]bool{}}
	if undoesMigration(filename) {
		return tables
	}
	rollback := rollbackRange(text, filename)
	for _, match := range createdTableName.FindAllStringSubmatchIndex(text, -1) {
		mayExist := match[2] >= 0
		if rollback != nil && match[0] >= rollback.start && match[0] < rollback.end {
			continue
		}
		if mayExist {
			tables.ensured[TableKey(text[match[4]:match[5]])] = true
		} else {
			tables.created[TableKey(text[match[4]:match[5]])] = true
		}
	}
	for _, event := range events {
		tables.removed = append(tables.removed, event.dropTables...)
		if rename := event.rename; rename != nil && !rename.index && rename.table == "" && rename.from != "" {
			tables.removed = append(tables.removed, rename.from)
		}
	}
	return tables
}

// undoesMigration recognizes the undoing half of a pair, which drops tables that no other script creates again.
func undoesMigration(filename string) bool {
	name := strings.ToLower(path.Base(filename))
	return name == "down.sql" || strings.HasSuffix(name, ".down.sql")
}

// createdOnce lists, for each script, the tables that prove a second schema when another script creates them too. One
// database cannot create a table twice, unless a script of the folder removes it in between.
func createdOnce(files []string, tables map[string]scriptTables) createdTables {
	removed := map[string]bool{}
	for _, file := range files {
		for _, table := range tables[file].removed {
			removed[table] = true
		}
	}
	created := createdTables{}
	for _, file := range files {
		created[file] = maps.Clone(tables[file].created)
		maps.DeleteFunc(created[file], func(table string, _ bool) bool { return removed[table] })
	}
	return created
}

type createdTables map[string]map[string]bool

func (created createdTables) share(first, second string) bool {
	for table := range created[first] {
		if created[second][table] {
			return true
		}
	}
	return false
}

// add reads one migrations folder. A name counts only once the folder holds alternatives for two engines: a single
// `add_mysql.sql` in a normal sequence describes its subject.
func (histories *engineHistories) add(directory string, files []string, tables map[string]scriptTables) {
	labels := make(map[string][]engineLabel)
	slots := make(map[string][]labelledScript)
	alternatives := make(map[string]bool)
	inSequence := make(map[string]bool)
	for _, file := range files {
		labels[file] = engineLabels(directory, file)
		if len(labels[file]) == 0 {
			inSequence[path.Dir(file)] = true
		}
		for _, label := range labels[file] {
			scripts := slots[label.slot]
			alternatives[label.slot] = alternatives[label.slot] || len(scripts) > 0 && scripts[0].engine != label.engine
			slots[label.slot] = append(scripts, labelledScript{file, label.engine})
		}
	}
	if len(slots) == 0 {
		return
	}
	created := createdOnce(files, tables)
	for _, file := range files {
		paired := slices.IndexFunc(labels[file], func(label engineLabel) bool { return alternatives[label.slot] })
		if paired < 0 {
			continue
		}
		if label := labels[file][paired]; label.explicit || !inSequence[path.Dir(file)] || sharesTable(slots[label.slot], file, created) {
			histories.assign(directory, file, label.engine)
		} else {
			histories.unproven[file] = true
		}
	}
	histories.assignSecondSchemas(directory, files, labels, tables, created)
	// A later fix for one engine has no counterpart to pair with.
	for _, file := range files {
		if histories.ofFile[file] != "" {
			continue
		}
		explicit := slices.IndexFunc(labels[file], func(label engineLabel) bool {
			return label.explicit && slices.Contains(histories.engines[directory], label.engine)
		})
		if explicit >= 0 {
			histories.assign(directory, file, labels[file][explicit].engine)
		}
	}
	histories.separateRoot[directory] = histories.separateRoot[directory] || histories.repeatsTables(files, created)
}

// assignSecondSchemas separates an engine's script that plainly creates a table which a script for no particular engine
// of a sibling folder creates too, even if only when missing: `pg/baseline.js` beside `sql/0.init.js` is a second database, not more
// steps of the first.
func (histories *engineHistories) assignSecondSchemas(directory string, files []string, labels map[string][]engineLabel, tables map[string]scriptTables, created createdTables) {
	unnamed := map[string]bool{}
	for _, file := range files {
		// Only a sibling folder such as `sql/` is an alternative; scripts at the root may follow those in `pg/`.
		if len(labels[file]) == 0 && path.Dir(file) != directory {
			maps.Copy(unnamed, tables[file].created)
			maps.Copy(unnamed, tables[file].ensured)
		}
	}
	if len(unnamed) == 0 {
		return
	}
	for _, file := range files {
		engine := folderEngine(directory, file)
		if engine == "" || histories.ofFile[file] != "" {
			continue
		}
		for table := range created[file] {
			if unnamed[table] {
				histories.assign(directory, file, engine)
				histories.separateRoot[directory] = true
				break
			}
		}
	}
}

// folderEngine is the engine that a folder between the migrations folder and the script names, or "".
func folderEngine(directory, filename string) string {
	below := strings.TrimPrefix(path.Dir(filename), directory)
	for segment := range strings.SplitSeq(below, "/") {
		if engine := databaseEngine(segment); engine != "" {
			return engine
		}
	}
	return ""
}

// sharesTable proves that a script is one of several alternatives, because both create a table that one database creates once.
func sharesTable(alternatives []labelledScript, file string, created createdTables) bool {
	return slices.ContainsFunc(alternatives, func(other labelledScript) bool {
		return other.file != file && created.share(file, other.file)
	})
}

// repeatsTables is true when a script of one engine creates a table that a script without an engine creates too.
func (histories *engineHistories) repeatsTables(files []string, created createdTables) bool {
	unnamed := map[string]bool{}
	for _, file := range files {
		if histories.ofFile[file] == "" {
			maps.Copy(unnamed, created[file])
		}
	}
	return slices.ContainsFunc(files, func(file string) bool {
		if histories.ofFile[file] == "" {
			return false
		}
		for table := range created[file] {
			if unnamed[table] {
				return true
			}
		}
		return false
	})
}

func (histories *engineHistories) assign(directory, file, engine string) {
	histories.ofFile[file] = engine
	if !slices.Contains(histories.engines[directory], engine) {
		histories.engines[directory] = append(histories.engines[directory], engine)
	}
}

// ownersOf names the histories a file is part of. Tables of the same name in different histories are unrelated.
func (histories *engineHistories) ownersOf(directories []string, filename string) []*string {
	directory := owningDirectory(directories, filename)
	if directory == nil {
		return []*string{nil}
	}
	engines := histories.engines[*directory]
	if engine := histories.ofFile[filename]; engine != "" {
		engines = []string{engine}
	} else if histories.separateRoot[*directory] {
		engines = nil
	}
	if len(engines) == 0 {
		return []*string{directory}
	}
	owners := make([]*string, 0, len(engines))
	for _, engine := range engines {
		owner := joinPath(*directory, engine)
		owners = append(owners, &owner)
	}
	return owners
}

// owningDirectory is the innermost migrations folder holding a file, or nil.
func owningDirectory(directories []string, filename string) *string {
	owner := ""
	for _, directory := range directories {
		if len(directory) > len(owner) && system.IsPathInside(directory, filename) {
			owner = directory
		}
	}
	if owner == "" {
		return nil
	}
	return &owner
}
