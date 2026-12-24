package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestRollbackScriptNames(t *testing.T) {
	for file, want := range map[string]bool{
		"/db/2026_add_tags/down.sql": true, "/db/0004_tags.DOWN.sql": true,
		"/db/2026_add_tags/up.sql": false, "/db/countdown.sql": false, "/db/down/0001.sql": false,
	} {
		if isRollbackScript(file) != want {
			t.Errorf("%s: want %v", file, want)
		}
	}
}

func TestRedundantIndexContextualReasons(t *testing.T) {
	line := 3
	plain := comparableIndex{keys: []comparableKey{{ParsedKey: model.ParsedKey{Column: "id"}}}, file: "/db/up.sql", line: &line}
	primary := plain
	primary.primary, primary.unique = true, true
	unique := plain
	unique.unique, unique.source = true, "unique: true"
	rollback := plain
	rollback.file = "/db/down.sql"
	for _, example := range []struct {
		name       string
		index      comparableIndex
		orm        model.SchemaOrm
		dialect    string
		contextual bool
	}{
		{"unique beside primary on PostgreSQL", unique, model.SchemaOrmSequelize, "postgres", true},
		{"unique beside primary on MySQL", unique, model.SchemaOrmSequelize, "mysql", false},
		{"rollback script", rollback, model.SchemaOrmSQL, "postgres", true},
		{"forward migration", plain, model.SchemaOrmSQL, "postgres", false},
	} {
		_, details := findingParts(redundantIndex{example.index, primary}, tableLabel{name: "tags", orm: example.orm}, example.dialect)
		if _, contextual := details.Get("contextualReason"); contextual != example.contextual {
			t.Errorf("%s: contextual = %v", example.name, contextual)
		}
	}
}
