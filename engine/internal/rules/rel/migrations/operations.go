package migrations

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// columnType is ColumnType: `varchar(20)[]` is name varchar, modifiers [20], array.
type columnType struct {
	Name      text      `json:"name"`
	Modifiers []*number `json:"modifiers"`
	Array     bool      `json:"array"`
	schema    text
}

type createdColumn struct {
	Name text        `json:"name"`
	Type *columnType `json:"type"`
}

type inlineConstraint struct {
	ConstraintType string `json:"constraintType"`
	ConstraintName text   `json:"constraintName"`
	NotValid       bool   `json:"notValid"`
}

// tableIdentity is PostgresTableIdentity, also the shape of the SQLite copy source.
type tableIdentity struct {
	Table       text `json:"table"`
	TableSchema text `json:"tableSchema"`
}

type droppedIndex struct {
	Name   text `json:"name"`
	Schema text `json:"schema"`
}

type lockTimeout struct {
	Value string `json:"value"`
	Scope string `json:"scope"`
}

type parseError struct {
	Message string  `json:"message"`
	Line    float64 `json:"line"`
	Column  float64 `json:"column"`
}

type sqliteTableKeys struct {
	table     text
	copyFrom  text
	renamedTo text
}

// migrationOperation is MigrationOperation with the fields the rules and annotateUnit read. Optional booleans are false when
// absent, as the rules only test their truth.
type migrationOperation struct {
	Kind   string  `json:"kind"`
	File   string  `json:"file"`
	Line   float64 `json:"line"`
	Column float64 `json:"column"`

	Table             text `json:"table"`
	TableSchema       text `json:"tableSchema"`
	ChangesSearchPath bool `json:"changesSearchPath"`
	CreateIfAbsent    bool `json:"createIfAbsent"`
	ColumnName        text `json:"columnName"`
	Concurrent        bool `json:"concurrent"`
	NotValid          bool `json:"notValid"`
	UsingIndex        bool `json:"usingIndex"`
	InTransaction     bool `json:"inTransaction"`
	CreatedInSameUnit bool `json:"createdInSameUnit"`
	EmptiedInSameUnit bool `json:"emptiedInSameUnit"`
	Dynamic           bool `json:"dynamic"`
	SQL               text `json:"sql"`

	NewName             text           `json:"newName"`
	Index               text           `json:"index"`
	IndexSchema         text           `json:"indexSchema"`
	Unique              bool           `json:"unique"`
	DropIndexes         []droppedIndex `json:"dropIndexes"`
	DropCascade         bool           `json:"dropCascade"`
	LockTimeout         *lockTimeout   `json:"lockTimeout"`
	TransactionRollback bool           `json:"transactionRollback"`
	TransactionChain    bool           `json:"transactionChain"`
	SavepointName       text           `json:"savepointName"`
	SavepointAction     text           `json:"savepointAction"`

	ConstraintName     text               `json:"constraintName"`
	ConstraintType     text               `json:"constraintType"`
	InlineConstraints  []inlineConstraint `json:"inlineConstraints"`
	CheckNotNullColumn text               `json:"checkNotNullColumn"`
	Type               *columnType        `json:"type"`
	Columns            []createdColumn    `json:"columns"`
	NotNull            bool               `json:"notNull"`
	HasDefault         bool               `json:"hasDefault"`
	HasUsing           bool               `json:"hasUsing"`
	Serial             bool               `json:"serial"`
	Identity           bool               `json:"identity"`
	GeneratedStored    bool               `json:"generatedStored"`
	generatedVirtual   bool
	// allowsQueries marks a PostgreSQL command whose SHARE UPDATE EXCLUSIVE lock holds up no read or write.
	allowsQueries bool
	// sqlServerBranch is positive for a statement under an IF; operations of one path through it share the number.
	sqlServerBranch int
	// sqlServerFlow counts the statements up to a control statement that may skip it or end its transaction, such as IF.
	sqlServerFlow int
	// domainChange is what a CREATE, ALTER or DROP DOMAIN does.
	domainChange *domainChange
	// mysqlNewSchema is the schema RENAME TABLE moves the table to.
	mysqlNewSchema    text
	DefaultExpression *defaultExpression `json:"defaultExpression"`
	Builder           bool               `json:"builder"`
	DynamicDefinition bool               `json:"dynamicDefinition"`

	// A DO block imposes its own transaction even if the migration wrapper opts out.
	inDoBlock                  bool
	ExplicitTransaction        bool      `json:"explicitTransaction"`
	TransactionScope           number    `json:"transactionScope"`
	TransactionConnectionScope number    `json:"transactionConnectionScope"`
	TransactionAncestorScopes  []float64 `json:"transactionAncestorScopes"`

	OnlyParent                bool           `json:"onlyParent"`
	PostgresInheritanceParent *tableIdentity `json:"postgresInheritanceParent"`
	PostgresPartitionChild    *tableIdentity `json:"postgresPartitionChild"`
	PostgresNewSchema         text           `json:"postgresNewSchema"`
	PostgresLockNowait        bool           `json:"postgresLockNowait"`
	Command                   text           `json:"command"`
	Subtype                   text           `json:"subtype"`
	StatementStart            number         `json:"statementStart"`
	StatementKind             text           `json:"statementKind"`

	SqliteCopyFrom         *tableIdentity `json:"sqliteCopyFrom"`
	SqliteCopyNamesColumns bool           `json:"sqliteCopyNamesColumns"`
	SqliteForeignKeys      text           `json:"sqliteForeignKeys"`
	SqliteForeignKeyCheck  text           `json:"sqliteForeignKeyCheck"`
	SqliteMayDiscardRows   bool           `json:"sqliteMayDiscardRows"`
	Algorithm              text           `json:"algorithm"`
	Lock                   text           `json:"lock"`
	ParseError             *parseError    `json:"parseError"`

	Online           bool                  `json:"online"`
	SqlServerControl *sql.SQLServerControl `json:"sqlServerControl"`

	// Set by annotateUnit and the rules.
	sqliteTableKeys         *sqliteTableKeys
	emptiedTables           map[text]bool
	truncateRolledBack      bool
	assumeTableExists       bool
	renamedInSameUnit       bool
	nameRecreatedInSameUnit bool
	// position is the index of the operation in its unit (unit.operations.indexOf(operation)).
	position int
}

func (o *migrationOperation) identity() tableIdentity {
	return tableIdentity{Table: o.Table, TableSchema: o.TableSchema}
}

// defaultExpression is what the rules read of a column default's libpg-query parse tree: whether it is the NULL
// constant, whether a template hole is spliced into it, and its function calls in the order a depth-first walk of
// the JSON meets them.
type defaultExpression struct {
	nullConstant bool
	dynamic      bool
	calls        []functionCall
}

type functionCall struct {
	// name is the lower-cased last non-empty String part of funcname, "" when there is none (undefined).
	name         string
	hasArguments bool
}

func (d *defaultExpression) UnmarshalJSON(data []byte) error {
	tree, err := jskit.JSONParse(string(data))
	if err != nil {
		return err
	}
	*d = *newDefaultExpression(tree)
	return nil
}

func newDefaultExpression(tree any) *defaultExpression {
	d := &defaultExpression{}
	if root, ok := tree.(*jskit.Map[string, any]); ok {
		if constant, ok := root.Get("A_Const"); ok {
			if fields, ok := constant.(*jskit.Map[string, any]); ok {
				isNull, _ := fields.Get("isnull")
				d.nullConstant = isNull == true
			}
		}
	}
	d.dynamic = mentionsPlaceholder(tree)
	d.calls = collectCalls(tree, nil)
	return d
}

// mentionsPlaceholder is containsPlaceholder(JSON.stringify(tree)): the prefix needs no JSON escaping.
func mentionsPlaceholder(value any) bool {
	switch value := value.(type) {
	case string:
		return strings.Contains(value, dynamicPlaceholderPrefix)
	case []any:
		for _, item := range value {
			if mentionsPlaceholder(item) {
				return true
			}
		}
	case *jskit.Map[string, any]:
		for _, key := range value.Keys() {
			item, _ := value.Get(key)
			if strings.Contains(key, dynamicPlaceholderPrefix) || mentionsPlaceholder(item) {
				return true
			}
		}
	}
	return false
}

// collectCalls lists the FuncCall nodes in the order volatileFunction's visit reaches them.
func collectCalls(value any, calls []functionCall) []functionCall {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			calls = collectCalls(item, calls)
		}
	case *jskit.Map[string, any]:
		if call, ok := value.Get("FuncCall"); ok && isObject(call) {
			calls = append(calls, describeCall(call))
		}
		for _, item := range value.Values() {
			calls = collectCalls(item, calls)
		}
	}
	return calls
}

func isObject(value any) bool {
	switch value.(type) {
	case []any, *jskit.Map[string, any]:
		return true
	}
	return false
}

func describeCall(value any) functionCall {
	call := functionCall{}
	fields, ok := value.(*jskit.Map[string, any])
	if !ok {
		return call
	}
	if names, ok := fields.Get("funcname"); ok {
		parts, _ := names.([]any)
		for _, part := range parts {
			if name := stringNodeValue(part); name != "" {
				call.name = jskit.ToLowerCase(name)
			}
		}
	}
	if args, ok := fields.Get("args"); ok {
		if list, ok := args.([]any); ok {
			call.hasArguments = len(list) > 0
		}
	}
	return call
}

// stringNodeValue reads `node.String.sval` of a parsed name part, "" when the node is not one.
func stringNodeValue(value any) string {
	node, ok := value.(*jskit.Map[string, any])
	if !ok {
		return ""
	}
	inner, ok := node.Get("String")
	if !ok {
		return ""
	}
	fields, ok := inner.(*jskit.Map[string, any])
	if !ok {
		return ""
	}
	name, ok := fields.Get("sval")
	if !ok {
		return ""
	}
	text, _ := name.(string)
	return text
}

// unit is MigrationUnit.
type unit struct {
	framework  string
	dialect    string
	operations []*migrationOperation
}

func decodeOperations(data json.RawMessage) ([]*migrationOperation, error) {
	var operations []*migrationOperation
	if err := json.Unmarshal(data, &operations); err != nil {
		return nil, rule.Unsupported("the recorded migration operations do not decode: %v", err)
	}
	for position, operation := range operations {
		if operation == nil {
			return nil, rule.Unsupported("a recorded migration operation is null")
		}
		operation.position = position
	}
	return operations, nil
}

// tableKey folds a name the way the dialect compares them; it is null for no name.
func tableKey(name text, dialect string, schema text) text {
	if !name.truthy() {
		return nullValue
	}
	if dialect == "sqlite" {
		var schemaPart any
		if schema.kind != undefinedText {
			schemaPart = foldASCII(schema.value)
		}
		return someText(stringify([]any{schemaPart, foldASCII(name.value)}))
	}
	if dialect == "mysql" {
		var schemaPart any
		if schema.isString() {
			schemaPart = jskit.ToLowerCase(schema.value)
		}
		return someText(stringify([]any{schemaPart, jskit.ToLowerCase(name.value)}))
	}
	return someText(stringify([]any{schema.jsonValue(), name.value}))
}

func foldASCII(value string) string {
	return strings.Map(func(letter rune) rune {
		if letter >= 'A' && letter <= 'Z' {
			return letter + ('a' - 'A')
		}
		return letter
	}, value)
}

var plainIdentifier = jsre.MustCompile(`^[a-z_][a-z0-9_]*$`, "")

func quoteIdentifier(name text, dialect string) string {
	if !name.truthy() {
		return "?"
	}
	if plainIdentifier.Test(name.value) {
		return name.value
	}
	if dialect == "mysql" {
		return "`" + strings.ReplaceAll(name.value, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name.value, `"`, `""`) + `"`
}

const compactSQLLength = 160

var (
	lineComment     = jsre.MustCompile(`--[^\n]*`, "g")
	whitespaceRun   = jsre.MustCompile(`\s+`, "g")
	trailingSemi    = jsre.MustCompile(`;$`, "")
	placeholderName = jsre.MustCompile(dynamicPlaceholderPrefix+`\d+`, "g")
)

func replaceWith(pattern *jsre.Regexp, value string, replacement string) string {
	return pattern.Replace(value, func(*jsre.Match) string { return replacement })
}

func compactSQL(value text) string {
	if !value.truthy() {
		return ""
	}
	single := replaceWith(lineComment, value.value, " ")
	single = jskit.Trim(replaceWith(whitespaceRun, single, " "))
	single = replaceWith(trailingSemi, single, "")
	if jskit.Length(single) > compactSQLLength {
		return jskit.Slice(single, 0, compactSQLLength-3) + "..."
	}
	return single
}

type findingText struct {
	message    string
	suggestion string
	before     string
	after      string
}

func createFinding(operation *migrationOperation, ruleID string, found findingText) *rule.Finding {
	example := rule.NewObject().Set("before", found.before).Set("after", found.after)
	return rule.EmptyFinding().
		Set("file", operation.File).
		Set("line", operation.Line).
		Set("column", operation.Column).
		Set("ruleId", ruleID).
		Set("message", found.message).
		Set("suggestion", found.suggestion).
		Set("example", example)
}

func sortFindings(findings []*rule.Finding) []*rule.Finding {
	jskit.SortStable(findings, func(left, right *rule.Finding) int {
		if difference := findingNumber(left, "line") - findingNumber(right, "line"); difference != 0 {
			return sign(difference)
		}
		return sign(findingNumber(left, "column") - findingNumber(right, "column"))
	})
	return findings
}

func findingNumber(finding *rule.Finding, key string) float64 {
	value, _ := finding.Get(key)
	number, _ := value.(float64)
	return number
}

func sign(value float64) int {
	switch {
	case value < 0:
		return -1
	case value > 0:
		return 1
	}
	return 0
}
