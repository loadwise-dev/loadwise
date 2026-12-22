package indexrules

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
)

func TestWithColumnKeepsFunctionNameIntact(t *testing.T) {
	functionName := "date"
	if got := withColumn("date(date)", &functionName, "date", "${table.date}"); got != "date(${table.date})" {
		t.Fatalf("got %q", got)
	}
	if got := withColumn("created_at::date", nil, "created_at", "(created_at)"); got != "(created_at)::date" {
		t.Fatalf("got %q", got)
	}
}

func TestExpressionPartsCastAndFunction(t *testing.T) {
	columns := jskit.NewMap[string, *model.SchemaColumn]()
	columns.Set("createdAt", &model.SchemaColumn{Name: "createdAt", DbName: "created_at"})
	columns.Set("email", &model.SchemaColumn{Name: "email", DbName: "email"})
	info := &perfmisc.TableInfo{Table: &model.SchemaTable{Columns: columns}}

	cast := expressionParts(info, "createdAt", "created_at::date")
	if cast.Suffix == nil || *cast.Suffix != "date" || cast.SqlKey("created_at") != "(created_at::date)" ||
		cast.Template != "${table.createdAt}::date" {
		t.Fatalf("cast parts: %v %q %q", cast.Suffix, cast.SqlKey("created_at"), cast.Template)
	}

	function := expressionParts(info, "email", "lower(email)")
	if function.Suffix == nil || *function.Suffix != "lower" || function.SqlKey("email") != "lower(email)" ||
		function.Template != "lower(${table.email})" {
		t.Fatalf("function parts: %v %q %q", function.Suffix, function.SqlKey("email"), function.Template)
	}

	bare := expressionParts(info, "email", "email || 'x'")
	if bare.Suffix != nil {
		t.Fatalf("expected an undefined suffix, got %q", *bare.Suffix)
	}
}

func TestPatternSubject(t *testing.T) {
	prismaContains := model.QueryCondition{Operator: "contains"}
	if got := patternSubject(prismaContains, model.SchemaOrmPrisma); got != "`contains` compiles to `LIKE '%...%'`" {
		t.Fatalf("got %q", got)
	}
	insensitive := model.QueryCondition{Operator: "startsWith", Insensitive: true}
	if got := patternSubject(insensitive, model.SchemaOrmPrisma); got != "`startsWith` with `mode: 'insensitive'` compiles to `ILIKE '...%'`" {
		t.Fatalf("got %q", got)
	}
	underscore := model.QueryCondition{Operator: "like", Expression: "_"}
	if got := patternSubject(underscore, model.SchemaOrmDrizzle); got != "`like` with a leading `_`" {
		t.Fatalf("got %q", got)
	}
	if got := patternSubject(model.QueryCondition{}, model.SchemaOrmPrisma); got != "`undefined` with a leading `%`" {
		t.Fatalf("got %q", got)
	}
}

func TestServesOrderNeedsEqualityRunBeforeSortColumn(t *testing.T) {
	equality := jskit.NewSet("status")
	sortNames := []*jskit.Set[string]{jskit.NewSet("created_at")}
	if !servesOrder([]string{"status", "created_at"}, equality, sortNames) {
		t.Fatal("equality prefix then sort column should serve")
	}
	if servesOrder([]string{"other", "created_at"}, equality, sortNames) {
		t.Fatal("a non-equality column before the sort column must not serve")
	}
	if !servesOrder([]string{"created_at", "id"}, equality, sortNames) {
		t.Fatal("a leading sort column serves")
	}
}

func TestUniqueColumnsKeepsFirstOccurrenceOrder(t *testing.T) {
	if got := uniqueColumns([]string{"b", "a", "b", "c", "a"}); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("got %v", got)
	}
}

func TestOrderableIndexesReadsMigrationPartialFlag(t *testing.T) {
	info := &perfmisc.TableInfo{
		Table: &model.SchemaTable{Indexes: []model.SchemaIndex{
			{Name: "declared", Method: "btree", Keys: []model.SchemaIndexKey{{Column: "Status"}}},
			{Name: "hash", Method: "hash", Keys: []model.SchemaIndexKey{{Column: "x"}}},
			{Name: "expr", Method: "btree", Keys: []model.SchemaIndexKey{{Expression: "lower(x)"}}},
		}},
		Migration: &model.MigrationTableEntry{
			Indexes: []model.SchemaIndex{{Name: "plain", Predicate: "ignored", Keys: []model.SchemaIndexKey{{Column: "a"}}}},
			Others: []model.OtherIndex{
				{Method: "BTREE", Partial: true, Keys: []model.OtherIndexKey{{Column: "b"}}},
				{Method: "gin", Keys: []model.OtherIndexKey{{Column: "c"}}},
			},
		},
	}
	indexes := orderableIndexes(info)
	if len(indexes) != 3 {
		t.Fatalf("got %d indexes", len(indexes))
	}
	if indexes[0].index.Name != "declared" || !slices.Equal(indexes[0].keys, []string{"status"}) ||
		indexes[0].index.Keys[0].Column != "Status" {
		t.Fatalf("declared index: %+v", indexes[0])
	}
	if indexes[1].index.Name != "plain" || indexes[1].index.Predicate != "" {
		t.Fatalf("migrated plain index: %+v", indexes[1])
	}
	if indexes[2].index.Predicate == "" || !slices.Equal(indexes[2].keys, []string{"b"}) {
		t.Fatalf("migrated partial index: %+v", indexes[2])
	}
}

func TestIndexFixUsesScanWorkingDirectory(t *testing.T) {
	columns := jskit.NewMap[string, *model.SchemaColumn]()
	columns.Set("email", &model.SchemaColumn{Name: "email", DbName: "email"})
	line := 12
	info := &perfmisc.TableInfo{Table: &model.SchemaTable{
		File: "/project/db/schema.ts", Line: &line, Name: "users", DbName: "users", Columns: columns,
	}}
	const workingDirectory = "/project/app"
	for _, fix := range []perfmisc.IndexFixText{
		trigramFix(workingDirectory, info, "email", model.SchemaOrmDrizzle),
		expressionFix(workingDirectory, info, "email", "lower(email)", model.SchemaOrmDrizzle),
	} {
		if !strings.Contains(fix.Text, "(../db/schema.ts:12)") {
			t.Errorf("expected scan-relative declaration in %q", fix.Text)
		}
	}
}

func TestExpressionMentionsReadsEveryKeyColumn(t *testing.T) {
	info := &perfmisc.TableInfo{Table: &model.SchemaTable{Name: "users", Columns: jskit.NewMap[string, *model.SchemaColumn]()}}
	if expressionMentions(info, []string{"email"}) {
		t.Fatal("a table without migrations mentions nothing")
	}
	info.Migration = &model.MigrationTableEntry{Others: []model.OtherIndex{
		{Keys: []model.OtherIndexKey{{Columns: []string{"name"}}}},
		{Keys: []model.OtherIndexKey{{Columns: []string{"id"}}, {Columns: []string{"tenant", "email"}}}},
	}}
	if !expressionMentions(info, []string{"email"}) {
		t.Fatal("expected the second expression index to mention email")
	}
	if expressionMentions(info, []string{"created"}) {
		t.Fatal("no index mentions created")
	}
}
