package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func coexistenceFindings(t *testing.T, files map[string]string) []string {
	t.Helper()
	files["package.json"] = `{"dependencies":{"pg":"*"}}`
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: schemaProject(files)}}
	var reported []string
	for _, finding := range migrationFindings(context, "/project", "", nil) {
		reported = append(reported, finding.File()+":"+finding.String("redundantIndex"))
	}
	return reported
}

func TestIndexesOfOneEngineTemplateBranch(t *testing.T) {
	for _, example := range []struct {
		name, second string
		want         int
	}{
		{"other engine's branch", "{{if .Postgresql}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 0},
		{"else branch of the engine", "{{if .Mysql}}\nSELECT 1;\n{{else}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 1},
		{"else branch of another engine", "{{if .Sqlite}}\nSELECT 1;\n{{else}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 0},
		{"same engine", "{{if or .Sqlite .Mysql}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 1},
		{"unread condition", "{{if .Plugin}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 1},
		{"unread negation", "{{if not (and .Sqlite .Plugin)}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			reported := coexistenceFindings(t, map[string]string{
				"migrations/001.sql": "CREATE TABLE items (sku text, price int);\n{{if .Sqlite}}\nCREATE INDEX by_sku ON items (sku);\n{{end}}\n",
				"migrations/002.sql": example.second,
			})
			if len(reported) != example.want {
				t.Errorf("got %v, want %d findings", reported, example.want)
			}
		})
	}
}

func TestIndexesOfAnEngineLabelledScript(t *testing.T) {
	const ddl = "CREATE TABLE items (sku text, price int);\nCREATE INDEX by_sku ON items (sku);\n"
	for _, example := range []struct {
		name, second string
		want         int
	}{
		{"other engine's branch", "{{if .Postgresql}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 0},
		{"same engine's branch", "{{if .Sqlite}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n", 1},
		{"script for every engine", "CREATE INDEX by_sku_price ON items (sku, price);\n", 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			reported := coexistenceFindings(t, map[string]string{"migrations/001.sqlite.sql": ddl, "migrations/002.sql": example.second})
			if len(reported) != example.want {
				t.Errorf("got %v, want %d findings", reported, example.want)
			}
		})
	}
}

// An engine's schema dump that creates the tables again starts a separate database from the scripts before it.
func TestIndexesOfTwoCreationsOfOneTable(t *testing.T) {
	const history = "CREATE TABLE items (sku text UNIQUE, price int);\n"
	const dump = "CREATE TABLE items (sku text UNIQUE, price int);\nCREATE INDEX by_sku_price ON items (sku, price);\n"
	for _, example := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"constraint of each creation", map[string]string{"migrations/v1.sql": history, "migrations/v2.sqlite.sql": dump}, nil},
		{"index before the second creation", map[string]string{
			"migrations/v1.sql": history, "migrations/v2.sql": "CREATE INDEX by_price ON items (price);\n",
			"migrations/v3.sqlite.sql": "CREATE TABLE items (sku text, price int);\nCREATE INDEX by_price_sku ON items (price, sku);\n",
		}, nil},
		{"later script for every engine", map[string]string{
			"migrations/v1.sql": history, "migrations/v2.sqlite.sql": "CREATE TABLE items (sku text, price int);\nCREATE INDEX by_price ON items (price);\n",
			"migrations/v3.sql": "CREATE UNIQUE INDEX by_price_sku ON items (price, sku);\n",
		}, []string{"migrations/v2.sqlite.sql:index `by_price` (price)"}},
		{"table dropped in between", map[string]string{
			"migrations/v1.sql": history, "migrations/v2.sql": "DROP TABLE items;\n",
			"migrations/v3.sql": "CREATE TABLE items (sku text, price int, UNIQUE (sku, price));\nCREATE INDEX by_sku ON items (sku);\n",
		}, []string{"migrations/v3.sql:index `by_sku` (sku)"}},
		{"creation if missing", map[string]string{
			"migrations/v1.sql": history, "migrations/v2.sql": "CREATE TABLE IF NOT EXISTS items (sku text, price int);\nCREATE INDEX by_sku ON items (sku);\n",
		}, []string{"migrations/v2.sql:index `by_sku` (sku)"}},
		{"index ordered before the first creation", map[string]string{
			"migrations/a.sql": "CREATE INDEX by_sku ON items (sku);\n",
			"migrations/b.sql": "CREATE TABLE items (sku text, price int, UNIQUE (sku, price));\n",
		}, []string{"migrations/a.sql:index `by_sku` (sku)"}},
		{"second plain creation", map[string]string{
			"migrations/v1.sql": history, "migrations/v2.sql": "CREATE TABLE items (sku text, price int);\nCREATE INDEX by_sku ON items (sku);\n",
		}, nil},
	} {
		t.Run(example.name, func(t *testing.T) {
			reported := coexistenceFindings(t, example.files)
			if len(reported) != len(example.want) || len(reported) > 0 && reported[0] != example.want[0] {
				t.Errorf("got %v, want %v", reported, example.want)
			}
		})
	}
}

func TestTemplateSpansNeedNestedActions(t *testing.T) {
	for text, want := range map[string]int{
		"{{if .Sqlite}}a{{else if .Mysql}}b{{else}}c{{end}}": 3,
		"{{.prefix}}items {{if .Sqlite}}a{{end}}":            1,
		"a{{end}}":        0,
		"{{if .Sqlite}}a": 0,
	} {
		if got := len(templateSpans(text)); got != want {
			t.Errorf("%q: got %d spans, want %d", text, got, want)
		}
	}
}

// Only a statement that runs creates the table, and labels that read as no engine still leave the indexes together.
func TestCoexistenceIgnoresCommentsAndContradictoryLabels(t *testing.T) {
	const table = "CREATE TABLE items (sku text, price int);\nCREATE INDEX by_sku ON items (sku);\n"
	for name, second := range map[string]string{
		"commented-out creation":          "-- was: CREATE TABLE items (sku text, price int)\nCREATE INDEX by_sku_price ON items (sku, price);\n",
		"creation in a block comment":     "/* CREATE TABLE items (\n  sku text) */\nCREATE INDEX by_sku_price ON items (sku, price);\n",
		"branch whose engines contradict": "{{if .Mysql}}\nSELECT 1;\n{{else if .Mariadb}}\nCREATE INDEX by_sku_price ON items (sku, price);\n{{end}}\n",
	} {
		reported := coexistenceFindings(t, map[string]string{"migrations/v1.sql": table, "migrations/v2.sql": second})
		if len(reported) != 1 {
			t.Errorf("%s: got %v, want the by_sku finding", name, reported)
		}
	}
}
