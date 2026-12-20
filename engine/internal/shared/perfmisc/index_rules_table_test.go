package perfmisc

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

// userInfo mirrors the table of the expected values, which were produced by the TypeScript functions on the same model.
func userInfo() *TableInfo {
	table := schema.CreateTable(schema.TableInit{Name: "User", DbName: "users", Dialect: "postgres"})
	table.Orm = model.SchemaOrmPrisma
	columns := []schema.ColumnInit{
		{Name: "id", DbName: "id", Type: "Int"},
		{Name: "orgId", DbName: "org_id", Type: "Int", ForeignKey: &model.ColumnForeignKey{Table: "orgs", Column: "id"}},
		{Name: "email", DbName: "email_address", Type: "String"},
		{Name: "active", DbName: "active", Type: "Boolean"},
		{Name: "name", DbName: "name", Type: "String"},
		{Name: "tags", DbName: "tags", Type: "String[]"},
	}
	for _, column := range columns {
		table.Columns.Set(column.Name, schema.CreateColumn(column))
	}
	table.Indexes = append(table.Indexes,
		schema.CreateIndex(schema.IndexInit{Name: "idx_name_email", Keys: []model.SchemaIndexKey{{Column: "name"}, {Column: "email_address"}}}),
		schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: "active"}}, Predicate: "active = true"}),
		schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: "tags"}}, Method: "gin"}),
		schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: "name"}}, Method: "hash"}),
	)
	return &TableInfo{Table: table, Dialect: "postgres"}
}

func migratedInfo() *TableInfo {
	info := userInfo()
	info.Migration = &model.MigrationTableEntry{
		Indexes: []model.SchemaIndex{{Keys: []model.SchemaIndexKey{{Column: "zip"}}}},
		Others: []model.OtherIndex{
			{Method: "btree", Keys: []model.OtherIndexKey{{Column: "a"}, {Column: "b"}}},
			{Method: "hash", Keys: []model.OtherIndexKey{{Column: "h"}}},
		},
		Mentioned:         jskit.NewSet("a", "b", "h", "zip", "p"),
		ExpressionColumns: jskit.NewSet("e"),
		PatternColumns:    jskit.NewSet("p"),
	}
	return info
}

func TestIndexFix(t *testing.T) {
	info := userInfo()
	cases := []struct {
		orm     model.SchemaOrm
		columns []string
		want    string
	}{
		{model.SchemaOrmPrisma, []string{"orgId"}, "Add `@@index([orgId], map: \"users_org_id_idx\")` to model `User` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_idx\" ON \"users\" (\"org_id\");`."},
		{model.SchemaOrmDrizzle, []string{"org_id", "name"}, "Add `index('users_org_id_name_idx').on(table.org_id, table.name)` to the indexes of table `User` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_name_idx\" ON \"users\" (\"org_id\", \"name\");`."},
		{model.SchemaOrmTypeorm, []string{"orgId"}, "Add `@Index('users_org_id_idx')` to the `orgId` property of entity `User` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_idx\" ON \"users\" (\"org_id\");`."},
		{model.SchemaOrmTypeorm, []string{"org_id", "name"}, "Add `@Index('users_org_id_name_idx', ['org_id', 'name'])` to entity `User` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_name_idx\" ON \"users\" (\"org_id\", \"name\");`."},
		{model.SchemaOrmSequelize, []string{"orgId"}, "Add `{ name: 'users_org_id_idx', fields: ['orgId'] }` to the `indexes` of model `User` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_idx\" ON \"users\" (\"org_id\");`."},
		{model.SchemaOrmMongoose, []string{"org_id", "name"}, "Add `schema.index({ org_id: 1, name: 1 }, { name: 'users_org_id_name_idx' })` (); on a live database build it with `CREATE INDEX CONCURRENTLY \"users_org_id_name_idx\" ON \"users\" (\"org_id\", \"name\");`."},
		{model.SchemaOrmSQL, []string{"orgId"}, "Create it with `CREATE INDEX CONCURRENTLY \"users_org_id_idx\" ON \"users\" (\"org_id\");`."},
	}
	for _, testCase := range cases {
		if got := IndexFixIn("/work", info, testCase.columns, testCase.orm).Text; got != testCase.want {
			t.Errorf("IndexFixIn(%s, %v) =\n%s\nwant\n%s", testCase.orm, testCase.columns, got, testCase.want)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("IndexFix without a schema source must panic like the TypeScript throw")
			}
		}()
		IndexFixIn("/work", info, []string{"orgId"}, "")
	}()
}

func TestFilterObservationAndNonLeadingIndex(t *testing.T) {
	info := userInfo()
	cases := []struct {
		columns []string
		want    string
	}{
		{[]string{"email"}, "`User.email` is filtered here but is only the 2nd column of `idx_name_email`"},
		{[]string{"name"}, "`User.name` is filtered here and no index starts with it"},
		{[]string{"org_id", "email", "x"}, "`User.org_id`, `User.email` and `User.x` are filtered here and no index starts with any of them"},
		{nil, " and undefined are filtered here and no index starts with any of them"},
	}
	for _, testCase := range cases {
		if got := FilterObservation(info, testCase.columns); got != testCase.want {
			t.Errorf("FilterObservation(%v) = %q, want %q", testCase.columns, got, testCase.want)
		}
	}
	if match := NonLeadingIndex(info.Table, "email"); match == nil || match.Position != 1 || match.Index.Name != "idx_name_email" {
		t.Errorf("NonLeadingIndex(email) = %+v", match)
	}
	if NonLeadingIndex(info.Table, "name") != nil || NonLeadingIndex(info.Table, "zzz") != nil {
		t.Error("a leading or unknown column has no non-leading index")
	}
	if got := LabelList(nil); got != " and undefined" {
		t.Errorf("LabelList(nil) = %q", got)
	}
}

func TestIsCovering(t *testing.T) {
	cases := []struct {
		column   string
		kind     model.ConditionKind
		plain    bool
		migrated bool
	}{
		{"orgId", model.ConditionKindEq, false, false},
		{"email", model.ConditionKindEq, false, false},
		{"name", model.ConditionKindEq, true, true},
		{"name", model.ConditionKindRange, true, true},
		{"active", model.ConditionKindEq, true, true},
		{"tags", model.ConditionKindOther, true, true},
		{"tags", model.ConditionKindEq, false, false},
		{"x", model.ConditionKindPattern, false, false},
		{"p", model.ConditionKindPattern, false, true},
		{"e", model.ConditionKindExpression, false, true},
		{"a", model.ConditionKindEq, false, true},
		{"b", model.ConditionKindEq, false, false},
		{"b", model.ConditionKindRange, false, false},
		{"h", model.ConditionKindRange, false, false},
		{"h", model.ConditionKindEq, false, true},
		{"zip", model.ConditionKindEq, false, true},
		{"zip", model.ConditionKindNull, false, true},
	}
	for _, testCase := range cases {
		probe := IndexProbe{Column: testCase.column, Kind: testCase.kind}
		if got := IsCovering(userInfo(), probe); got != testCase.plain {
			t.Errorf("IsCovering(plain, %s %s) = %v", testCase.column, testCase.kind, got)
		}
		if got := IsCovering(migratedInfo(), probe); got != testCase.migrated {
			t.Errorf("IsCovering(migrated, %s %s) = %v", testCase.column, testCase.kind, got)
		}
	}
	insensitive := IndexProbe{Column: "email", Kind: model.ConditionKindExpression, Operator: "insensitive"}
	if IsCovering(userInfo(), insensitive) || !IsCovering(migratedInfo(), IndexProbe{Column: "p", Kind: model.ConditionKindExpression, Operator: "insensitive"}) {
		t.Error("insensitive expressions use the pattern index check")
	}
}

func TestCandidatesAndParents(t *testing.T) {
	info := userInfo()
	for column, want := range map[string]bool{"active": false, "email": true, "orgId": true, "nope": true} {
		condition := &model.QueryCondition{Kind: model.ConditionKindEq}
		condition.Column = column
		if got := IsCandidate(info, condition); got != want {
			t.Errorf("IsCandidate(%s) = %v", column, got)
		}
	}
	other := &model.QueryCondition{Kind: model.ConditionKindOther}
	other.Column = "email"
	if IsCandidate(info, other) {
		t.Error("only eq, in and range conditions are candidates")
	}
	for column, want := range map[string]bool{"orgId": true, "org_id": true, "email": false, "storeId": true, "school_id": true, "XId": false, "Id": false} {
		if got := IsParentReference(info.Table, column); got != want {
			t.Errorf("IsParentReference(%s) = %v", column, got)
		}
	}
	if got := IndexedColumns(info, []string{"email", "orgId"}); len(got) != 1 || got[0] != "orgId" {
		t.Errorf("IndexedColumns keeps the foreign keys: %v", got)
	}
	if got := IndexedColumns(info, []string{"email", "name"}); len(got) != 2 {
		t.Errorf("IndexedColumns without a foreign key keeps the filter: %v", got)
	}
	if got := LowerNames(info.Table, "email").Values(); strings.Join(got, ",") != "email,email_address" {
		t.Errorf("LowerNames = %v", got)
	}
	if got := LowerNames(info.Table, "Zed").Values(); strings.Join(got, ",") != "zed" {
		t.Errorf("LowerNames unknown = %v", got)
	}
}

func TestPatternAndExpressionIndexes(t *testing.T) {
	if HasPatternIndex(userInfo(), "email") || !HasPatternIndex(migratedInfo(), "p") {
		t.Error("HasPatternIndex")
	}
	if !HasExpressionIndex(migratedInfo(), IndexProbe{Column: "e"}) || HasExpressionIndex(userInfo(), IndexProbe{Column: "email", Expression: "lower(email)"}) {
		t.Error("HasExpressionIndex")
	}
}

func TestDeclarationLink(t *testing.T) {
	if got := DeclarationLinkIn("/work", &model.SchemaTable{Name: "User"}); got.File != "" || got.Line != 0 || got.Column != 1 || got.Message != "Table `User` is declared here." {
		t.Errorf("DeclarationLink without a file = %+v", got)
	}
	if RelatedToIn("/work", &model.SchemaTable{Name: "User"}) != nil {
		t.Error("a table without a file has no related link")
	}
}

func TestIndexLocationsUseScanDirectory(t *testing.T) {
	info := userInfo()
	const directory = "/work/apps"
	const location = "../schema/users.prisma"
	line := 3
	info.Table.File, info.Table.Line = "/work/schema/users.prisma", &line
	if got := RelatedToIn(directory, info.Table); len(got) != 1 || got[0].File != location {
		t.Errorf("related = %+v", got)
	}
	if got := IndexFixIn(directory, info, []string{"orgId"}, model.SchemaOrmPrisma).Text; !strings.Contains(got, location+":3") {
		t.Errorf("fix = %q", got)
	}
}
