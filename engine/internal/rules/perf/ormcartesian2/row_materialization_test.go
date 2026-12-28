package ormcartesian2

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseRowRead(source string) *ast.SourceFile {
	const filename = "/read.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, source, core.ScriptKindTS)
}

func TestRowAdvice(t *testing.T) {
	for _, test := range []struct{ got, want string }{
		{firstAdvice("Knex"), "Use `.first()`, which adds LIMIT 1 and keeps undefined for an empty result."},
		{countAdvice("Objection"), "Use `.resultSize()` on the same query"},
		{countAdvice("Sequelize"), ""},
		{filterAdvice("MongoDB", "نوع", false, false), "`{ نوع: value }`"},
		{filterAdvice("Mongoose", "kind", true, false), "`{ $and: [filter, { kind: value }] }`"},
		{filterAdvice("Knex", "id", true, true), "group the existing `orWhere` branches before chaining `.where('id', value)`"},
		{filterAdvice("Objection", "id", true, false), "`.where('id', value)`"},
		{filterAdvice("Sequelize", "id", true, false), "`where: { [Op.and]: [where, { id: value }] }`"},
		{topKAdvice("MongoDB", "id", true), "`.sort({ id: 1 }).limit(limit)`"},
		{topKAdvice("Mongoose", "id", false), "`.sort({ id: -1 }).limit(limit)`"},
		{topKAdvice("Drizzle", "score", false), "`.orderBy(desc(table.score)).limit(limit)`"},
		{topKAdvice("Sequelize", "score", true), "`order: [['score', 'ASC']], limit`"},
	} {
		if test.got != test.want {
			t.Errorf("got %q, want %q", test.got, test.want)
		}
	}
}

func TestRowKeysKeepSchemaOrder(t *testing.T) {
	columns := jskit.NewMap[string, *model.SchemaColumn]()
	columns.Set("userId", &model.SchemaColumn{Name: "userId", DbName: "user_id"})
	columns.Set("user_id", &model.SchemaColumn{Name: "user_id"})
	table := &model.SchemaTable{Columns: columns, Indexes: []model.SchemaIndex{
		{Primary: true, Keys: []model.SchemaIndexKey{{Column: "user_id"}, {Column: "tenant"}}},
		{Unique: true, Keys: []model.SchemaIndexKey{{Column: "name"}}, Predicate: "active"},
		{Unique: true, Keys: []model.SchemaIndexKey{{Column: "user_id"}, {Expression: "lower(name)"}}},
		{Unique: true, Keys: []model.SchemaIndexKey{{Column: "email"}}},
	}}
	keys := ormresolverslibrary.ModelUniqueKeys{UniqueSets: [][]string{{"code"}}, NonUniqueColumns: jskit.NewSet("name")}
	got := withSchemaKeys(keys, model.RowSource{}, table)
	want := [][]string{{"code"}, {"userId", "tenant"}, {"email"}}
	if !reflect.DeepEqual(got.UniqueSets, want) || got.NonUniqueColumns != keys.NonUniqueColumns {
		t.Errorf("got %+v, want %v with unmodified non-unique columns", got, want)
	}
	if joined := withSchemaKeys(keys, model.RowSource{Joined: true}, table); !reflect.DeepEqual(joined, keys) {
		t.Error("joined rows inherited schema keys")
	}
}

func TestDestructuredFirst(t *testing.T) {
	for _, test := range []struct {
		pattern string
		first   bool
	}{
		{"[row]", true}, {"[{id}]", true}, {"[row = fallback]", true}, {"[row,other]", false}, {"[...rows]", false}, {"[,]", false}, {"rows", false},
	} {
		file := parseRowRead("const " + test.pattern + " = (db.all() as Row[])!;")
		var call *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				call = node
				break
			}
		}
		if found := DestructuredFirst(call) != nil; found != test.first {
			t.Errorf("pattern %s: got %v", test.pattern, found)
		}
	}
}

func TestRowKeysKeepDecoratorOrder(t *testing.T) {
	entity := parseRowRead(`
 @Unique("key",["tenant","item"])
 @Unique(["email"])
 @Unique(["name", computed])
 class Record {
 @PrimaryGeneratedColumn() id: number;
 @Column({primary:true, unique:true}) tenant: number;
 @Column({unique:true as const}) item: string;
 @Property({unique:true}) email: string;
 @Column() name: string;
 }`).Statements.Nodes[0]
	var uniqueSets [][]string
	var primaryKeys []string
	nonUnique := jskit.NewSet[string]()
	collectClassUniqueSets(entity, &uniqueSets)
	for _, member := range entity.Members() {
		collectMemberKeys(member, &primaryKeys, &uniqueSets, nonUnique)
	}
	if !reflect.DeepEqual(uniqueSets, [][]string{{"tenant", "item"}, {"email"}, {"tenant"}, {"email"}}) || !reflect.DeepEqual(primaryKeys, []string{"id", "tenant"}) || !reflect.DeepEqual(nonUnique.Values(), []string{"item", "name"}) {
		t.Errorf("unique %v, primary %v, non-unique %v", uniqueSets, primaryKeys, nonUnique.Values())
	}
}

func TestRowTypeormUncertainty(t *testing.T) {
	for _, test := range []struct {
		complete *bool
		filters  []model.FilterTerm
		unknown  bool
	}{
		{nil, nil, true}, {new(false), nil, true}, {new(true), nil, false}, {new(true), []model.FilterTerm{{Kind: "opaque"}}, true},
	} {
		got := pinsTypeormFilters(&model.SchemaTable{Complete: test.complete}, test.filters, nil)
		if (got == nil) != test.unknown || got != nil && *got {
			t.Errorf("got %v, unknown=%v", got, test.unknown)
		}
	}
}
