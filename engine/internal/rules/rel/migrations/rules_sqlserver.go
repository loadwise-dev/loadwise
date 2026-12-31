package migrations

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// SQL Server rules for one unit, including object creation.

const (
	databaseUncertain  = "The current database determines whether this is the table created in this migration."
	schemaUncertain    = "The session default schema and database collation determine whether this is the table created in this migration."
	collationUncertain = "The SQL Server collation determines whether these case or accent variants name the same table."
	branchUncertain    = "A TRY or CATCH block may have created this table on a different execution path."
)

// sqlServerName is a table identity. An empty schema or database is unknown; a branch of 0 is none.
type sqlServerName struct {
	branch          int
	database        string
	databaseContext int
	schema          string
	table           string
}

type sqlServerMark struct {
	offset   int
	name     string
	progress sqlServerProgress
}

// sqlServerProgress is the number of findings and of flow statements up to a control statement.
type sqlServerProgress struct{ findings, flow int }

type sqlServerBranch struct {
	id              int
	databaseContext int
}

// sqlServerCreation tracks literal creation evidence within one migration. Runtime execution and collation remain
// unknown.
type sqlServerCreation struct {
	database        string
	databaseContext int
	creations       []sqlServerName
	byTable         map[string][]sqlServerName
	transaction     *sqlServerMark
	depth           int
	savepoints      []sqlServerMark
	branches        []sqlServerBranch
	branchNumber    int
	progress        sqlServerProgress
}

func collationKey(name string) string {
	return strings.Map(func(character rune) rune {
		if unicode.Is(unicode.M, character) {
			return -1
		}
		return character
	}, norm.NFD.String(jskit.ToLowerCase(name)))
}

func knownDifferent(left string, right string) bool {
	return left != "" && right != "" && collationKey(left) != collationKey(right)
}

// tableMatch says whether target is the created table, and otherwise why it may be; neither when it is another table.
func tableMatch(created sqlServerName, target sqlServerName) (same bool, uncertainty string) {
	switch {
	case knownDifferent(created.database, target.database) || knownDifferent(created.schema, target.schema):
		return false, ""
	case created.database != target.database && (created.database == "" || target.database == ""):
		return false, databaseUncertain
	case created.schema != target.schema && (created.schema == "" || target.schema == ""):
		return false, schemaUncertain
	case created.database != target.database || created.schema != target.schema || created.table != target.table:
		return false, collationUncertain
	}
	return true, ""
}

// identity reads the JSON name list of an operation, from the table outwards.
func (c *sqlServerCreation) identity(value string) sqlServerName {
	var parts []string
	// The extractor wrote the list; a value that is not one names no table.
	_ = json.Unmarshal([]byte(value), &parts)
	identity := sqlServerName{database: c.database, databaseContext: c.databaseContext}
	slices.Reverse(parts)
	for position, part := range parts {
		switch position {
		case 0:
			identity.table = part
		case 1:
			identity.schema = part
		case 2:
			identity.database = part
		}
	}
	return identity
}

func (c *sqlServerCreation) add(value string) {
	identity := c.identity(value)
	if len(c.branches) > 0 {
		identity.branch = c.branches[len(c.branches)-1].id
	}
	name := collationKey(identity.table)
	c.byTable[name] = append(c.byTable[name], identity)
	c.creations = append(c.creations, identity)
}

func (c *sqlServerCreation) match(value string) (same bool, uncertainty string) {
	target := c.identity(value)
	possible := ""
	for _, creation := range c.byTable[collationKey(target.table)] {
		// Switching away from the unnamed starting database loses its implicit identities.
		if creation.database == "" && creation.databaseContext != c.databaseContext {
			continue
		}
		found, reason := tableMatch(creation, target)
		if found && (creation.branch == 0 || slices.ContainsFunc(c.branches, func(branch sqlServerBranch) bool { return branch.id == creation.branch })) {
			return true, ""
		}
		if found {
			reason = branchUncertain
		}
		if possible == "" {
			possible = reason
		}
	}
	return false, possible
}

func (c *sqlServerCreation) control(event sql.SQLServerControl) {
	switch event.Action {
	case "branch-begin":
		c.branchNumber++
		c.branches = append(c.branches, sqlServerBranch{id: c.branchNumber, databaseContext: c.databaseContext})
	case "branch-end":
		if len(c.branches) == 0 {
			return
		}
		branch := c.branches[len(c.branches)-1]
		c.branches = c.branches[:len(c.branches)-1]
		if branch.databaseContext != c.databaseContext {
			c.database = ""
			c.databaseContext++
		}
	case "use":
		c.database = event.Name
		c.databaseContext++
	case "unknown-use":
		c.database = ""
		c.databaseContext++
	case "begin":
		if c.transaction == nil {
			c.transaction = &sqlServerMark{offset: len(c.creations), name: event.Name, progress: c.progress}
		}
		c.depth++
	case "commit":
		if c.depth > 0 {
			c.depth--
			if c.depth == 0 {
				c.finishTransaction()
			}
		}
	case "save":
		if c.transaction != nil && event.Name != "" {
			c.savepoints = append(c.savepoints, sqlServerMark{name: event.Name, offset: len(c.creations), progress: c.progress})
		}
	case "rollback":
		c.rollback(event.Name)
	case "unknown-rollback":
		c.rollback("")
	}
}

// undoneSince is the number of findings before the transaction or savepoint that a ROLLBACK returns to; ok only when it
// surely runs, on a transaction that is surely still open.
func (c *sqlServerCreation) undoneSince(event sql.SQLServerControl) (findings int, ok bool) {
	if event.Action != "rollback" || c.transaction == nil {
		return 0, false
	}
	mark := *c.transaction
	if event.Name != "" && event.Name != mark.name {
		index := len(c.savepoints) - 1
		for index >= 0 && c.savepoints[index].name != event.Name {
			index--
		}
		if index < 0 {
			return 0, false
		}
		mark = c.savepoints[index]
	}
	return mark.progress.findings, mark.progress.flow == c.progress.flow
}

func (c *sqlServerCreation) rollback(name string) {
	transactionName := ""
	if c.transaction != nil {
		transactionName = c.transaction.name
	}
	if name != transactionName {
		for index, mark := range slices.Backward(c.savepoints) {
			if mark.name == name {
				c.restore(mark.offset)
				c.savepoints = c.savepoints[:index+1]
				return
			}
		}
	}
	// Without a tracked transaction (a ROLLBACK in a CATCH block after the TRY committed), nothing read so far is known
	// to be undone.
	if c.transaction != nil {
		c.restore(c.transaction.offset)
	}
	c.finishTransaction()
}

func (c *sqlServerCreation) restore(offset int) {
	if offset >= len(c.creations) {
		return
	}
	for _, identity := range c.creations[offset:] {
		name := collationKey(identity.table)
		if matches := c.byTable[name]; len(matches) > 1 {
			c.byTable[name] = matches[:len(matches)-1]
		} else {
			delete(c.byTable, name)
		}
	}
	c.creations = c.creations[:offset]
}

func (c *sqlServerCreation) finishTransaction() {
	c.savepoints = c.savepoints[:0]
	c.transaction = nil
	c.depth = 0
}

// swappedTables maps a table name to the position of the last sp_rename that gives it to a table created in the unit.
func swappedTables(operations []*migrationOperation) map[string]int {
	names := &sqlServerCreation{}
	replacements := map[string]bool{}
	swapped := map[string]int{}
	for position, operation := range operations {
		if operation.Builder || !operation.Table.truthy() {
			continue
		}
		table := collationKey(names.identity(operation.Table.value).table)
		switch {
		case operation.Kind == "create-table":
			replacements[table] = true
		case operation.Kind == "rename-table" && replacements[table]:
			swapped[collationKey(operation.NewName.value)] = position
		}
	}
	return swapped
}

const swappedTableReason = "This drop is part of a table rebuild: a table created in this migration takes over the name. Columns left out of the copy are discarded."

func displaySqlServerTable(operation *migrationOperation) string {
	var names []string
	_ = json.Unmarshal([]byte(operation.Table.value), &names)
	return strings.Join(names, ".")
}

var sqlServerPartitions = jsre.MustCompile(`\bWITH\s*\(\s*PARTITIONS\b`, "i")

func sqlServerTruncation(operation *migrationOperation, uncertainty string) *rule.Finding {
	rows := "all rows from"
	if sqlServerPartitions.Test(operation.SQL.value) {
		rows = "all rows in the listed partitions of"
	}
	finding := ddlWarning(operation, "migration-breaking-drop",
		"TRUNCATE TABLE removes "+rows+" `"+displaySqlServerTable(operation)+"`. SQL Server can roll it back only until its transaction commits.",
		"Verify that these rows are disposable before truncating.")
	if uncertainty != "" {
		finding.Set("contextualReason", uncertainty)
	}
	return finding
}

func sqlServerDrop(operation *migrationOperation, uncertainty string) *rule.Finding {
	table := displaySqlServerTable(operation)
	label, subject := "DROP TABLE "+table, table
	if operation.Kind == "drop-column" {
		label, subject = "DROP COLUMN "+operation.ColumnName.value, table+"."+operation.ColumnName.value
	}
	finding := droppedInUse(operation, label, "`"+subject+"`")
	if uncertainty != "" {
		finding.Set("contextualReason", uncertainty)
	}
	return finding
}

func checkSqlServerUnit(unit *unit) []*rule.Finding {
	created := &sqlServerCreation{byTable: map[string][]sqlServerName{}}
	// A table created under an IF is new only to the statements on the same path.
	branchCreated := &sqlServerCreation{}
	branch := 0
	swapped := swappedTables(unit.operations)
	// Running app versions do not know a name that this unit gave to a table.
	renamedInto := map[string]bool{}
	findings := []*rule.Finding{}
	for position, operation := range unit.operations {
		if operation.SqlServerControl != nil {
			created.progress = sqlServerProgress{findings: len(findings), flow: operation.sqlServerFlow}
			if start, undone := created.undoneSince(*operation.SqlServerControl); undone && unit.isScript() {
				findings = append(findings[:start], slices.DeleteFunc(findings[start:], func(finding *rule.Finding) bool {
					return finding.RuleID() == "migration-breaking-drop"
				})...)
			}
			created.control(*operation.SqlServerControl)
			continue
		}
		if operation.Builder || operation.Kind == "drop-database" {
			if finding := breakingDrop(operation, unit, nil); finding != nil {
				findings = append(findings, finding)
			}
			continue
		}
		if operation.Kind == "rename-table" {
			renamedInto[collationKey(operation.NewName.value)] = true
			continue
		}
		isDrop := operation.Kind == "drop-table" || operation.Kind == "drop-column"
		if (!isDrop && operation.Kind != "truncate" && operation.Kind != "create-table" && operation.Kind != "create-index") || !operation.Table.truthy() {
			continue
		}
		if operation.sqlServerBranch != branch || branchCreated.byTable == nil {
			branch = operation.sqlServerBranch
			branchCreated = &sqlServerCreation{
				byTable: map[string][]sqlServerName{}, database: created.database, databaseContext: created.databaseContext,
			}
		}
		if operation.Kind == "create-table" {
			if branch != 0 {
				branchCreated.add(operation.Table.value)
			} else {
				created.add(operation.Table.value)
			}
			continue
		}
		same, uncertainty := created.match(operation.Table.value)
		if !same && branch != 0 {
			same, _ = branchCreated.match(operation.Table.value)
		}
		if same || operation.Online {
			continue
		}
		if operation.Kind == "truncate" {
			findings = append(findings, sqlServerTruncation(operation, uncertainty))
			continue
		}
		if isDrop {
			name := collationKey(created.identity(operation.Table.value).table)
			if renamedInto[name] {
				continue
			}
			if later, ok := swapped[name]; ok && operation.Kind == "drop-table" && later > position {
				uncertainty = swappedTableReason
			}
			findings = append(findings, sqlServerDrop(operation, uncertainty))
			continue
		}
		finding := createFinding(operation, "migration-sqlserver-offline-index", findingText{
			message:    "SQL Server index " + operation.Index.String() + " may be built offline and block writes to an existing table.",
			suggestion: "Check the target edition, database defaults and supported ONLINE options before deploying.",
			before:     compactSQL(operation.SQL),
			after:      "-- Review online index eligibility and plan for blocking work when it is unavailable.",
		})
		if uncertainty != "" {
			finding.Set("contextualReason", uncertainty)
		}
		findings = append(findings, finding)
	}
	return findings
}
