package finish

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

const (
	inlineConstraintReason = "The journaled migrations declare this unique constraint only inside the CREATE TABLE statement that declares " +
		"the same primary key, where PostgreSQL builds a single index for both, so they create no second index."
	inlineConstraintSuggestion = "If you remove the redundant `.unique()` for tidiness, review the generated migration: the single index " +
		"can carry the unique constraint's name, so dropping that constraint drops the primary key."
	maxDrizzleHistoryBytes = 8 * 1024 * 1024
)

// A source declaration alone cannot say how many indexes the database holds; its migration history can.
func (e *Env) explainInlineConstraints(findings []*jsv.Object) {
	generators := map[string]drizzleGenerator{}
	histories := map[string][]drizzleStatement{}
	for _, finding := range findings {
		plan, ok := finding.GetSymbol(ormprisma.DrizzleInlineConstraintPlan)
		if !ok || jsv.Truthy(finding.Get("contextualReason")) {
			continue
		}
		names, _ := plan.([]any)
		if len(names) < 2 {
			continue
		}
		root := e.FindProjectRoot(finding.Str("file"))
		generator, read := generators[root]
		if !read {
			generator = e.drizzleGenerator(e.Path.ToPosix(root))
			generators[root] = generator
		}
		if generator.dialect != "postgres" || !generator.includes(e.Path.ToPosix(e.Resolve(finding.Str("file")))) {
			continue
		}
		statements, read := histories[generator.out]
		if !read {
			statements = e.drizzleHistory(generator.out)
			histories[generator.out] = statements
		}
		columns := make([]string, 0, len(names)-1)
		for _, name := range names[1:] {
			columns = append(columns, JSString(name))
		}
		if onlyInlineConstraint(statements, JSString(names[0]), columns) {
			finding.Set("contextualReason", inlineConstraintReason)
			finding.Set("suggestion", inlineConstraintSuggestion)
		}
	}
}

type drizzleStatement struct {
	text, lowered string
	// createsTables is false in a hand-run script and in a migration that lists what a live database already held.
	createsTables bool
}

// The statements of every SQL file beside the journal, since a hand-run script can change keys too. It is nil
// when they cannot show how each constraint was made: a journaled migration is missing, a file cannot be read or a
// statement is built at run time.
func (e *Env) drizzleHistory(out string) []drizzleStatement {
	var journal struct {
		Entries []struct{ Tag string }
	}
	text, ok := e.FS.ReadFile(path.Join(out, "meta", "_journal.json"))
	if !ok || json.Unmarshal([]byte(text), &journal) != nil {
		return nil
	}
	files := e.FS.GetAccessibleEntries(out).Files
	journaled := map[string]bool{}
	for _, entry := range journal.Entries {
		journaled[entry.Tag+".sql"] = true
		if !slices.Contains(files, entry.Tag+".sql") {
			return nil
		}
	}
	var statements []drizzleStatement
	size := 0
	for _, name := range files {
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		script, ok := e.FS.ReadFile(path.Join(out, name))
		if size += len(script); !ok || size > maxDrizzleHistoryBytes {
			return nil
		}
		createsTables := journaled[name] && !strings.Contains(script, ormprisma.DrizzleIntrospectionNote)
		// A breakpoint is written as a comment, so it has to become a separator before the comments go.
		script = schema.MigrationWithoutComments(strings.ReplaceAll(script, "--> statement-breakpoint", ";"), name)
		if runsBuiltStatement(script) {
			return nil
		}
		for statement := range strings.SplitSeq(script, ";") {
			statements = append(statements, drizzleStatement{statement, strings.ToLower(statement), createsTables})
		}
	}
	return statements
}

var (
	executedText       = regexp.MustCompile(`(?i)\bEXECUTE\s+(\w*)`)
	referencedTable    = regexp.MustCompile(`(?i)\bREFERENCES\s+(?:(?:"[^"]*"|\w+)\.)?(?:"[^"]*"|\w+)`)
	keyConstraint      = regexp.MustCompile(`(?i)\b(?:UNIQUE|PRIMARY\s+KEY)\b`)
	tableReplacement   = regexp.MustCompile(`(?i)\b(?:DROP\s+TABLE|RENAME\s+TO)\b`)
	columnReplacement  = regexp.MustCompile(`(?i)\b(?:RENAME|DROP\s+COLUMN)\b`)
	droppedConstraint  = regexp.MustCompile(`(?i)\bDROP\s+CONSTRAINT\s+(?:IF\s+EXISTS\s+)?"?(\w+)`)
	foreignKeyNameTail = regexp.MustCompile(`(?i)_(?:fk|fkey)$`)
)

// A trigger's EXECUTE FUNCTION and a GRANT EXECUTE ON name a function; any other EXECUTE runs text.
func runsBuiltStatement(script string) bool {
	for _, executed := range executedText.FindAllStringSubmatch(script, -1) {
		switch strings.ToLower(executed[1]) {
		case "function", "procedure", "on":
		default:
			return true
		}
	}
	return false
}

func namePattern(name string) string {
	return `(?:^|[^\w])` + regexp.QuoteMeta(name) + `(?:[^\w]|$)`
}

// The history proves one index when a single CREATE TABLE declares both constraints and no other statement about
// the table can have added, replaced or removed either of them.
func onlyInlineConstraint(statements []drizzleStatement, table string, columns []string) bool {
	var createsTable, mentionsTable *regexp.Regexp
	var mentionsColumns []*regexp.Regexp
	loweredTable := strings.ToLower(table)
	declared := 0
	for _, statement := range statements {
		if !strings.Contains(statement.lowered, loweredTable) {
			continue
		}
		if createsTable == nil {
			escaped := regexp.QuoteMeta(table)
			createsTable = regexp.MustCompile(`(?is)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:(?:"public"|public)\.)?(?:"` +
				escaped + `"|` + escaped + `\b)\s*\((.*)\)`)
		}
		if body := createsTable.FindStringSubmatch(statement.text); body != nil {
			if !statement.createsTables || !declaresBothConstraints(body[1], columns) {
				return false
			}
			declared++
			continue
		}
		own := referencedTable.ReplaceAllString(statement.text, "")
		if mentionsTable == nil {
			mentionsTable = regexp.MustCompile(`(?i)` + namePattern(table))
			for _, column := range columns {
				mentionsColumns = append(mentionsColumns, regexp.MustCompile(`(?i)`+namePattern(column)))
			}
		}
		if mentionsTable.MatchString(own) && changesKeys(own, mentionsColumns) {
			return false
		}
	}
	return declared == 1
}

func changesKeys(statement string, mentionsColumns []*regexp.Regexp) bool {
	if tableReplacement.MatchString(statement) {
		return true
	}
	for _, dropped := range droppedConstraint.FindAllStringSubmatch(statement, -1) {
		if !foreignKeyNameTail.MatchString(dropped[1]) {
			return true
		}
	}
	namesColumns := !slices.ContainsFunc(mentionsColumns, func(column *regexp.Regexp) bool { return !column.MatchString(statement) })
	return namesColumns && (keyConstraint.MatchString(statement) || columnReplacement.MatchString(statement))
}

var (
	constraintElement = regexp.MustCompile(`(?is)^(?:CONSTRAINT\s+(?:"[^"]*"|\w+)\s+)?(PRIMARY\s+KEY|UNIQUE)\s*\(([^)]*)\)$`)
	columnElement     = regexp.MustCompile(`(?s)^("[^"]*"|\w+)\s+(.*)$`)
	quotedLiteral     = regexp.MustCompile(`'(?:[^']|'')*'`)
	constraintOption  = regexp.MustCompile(`(?i)\b(?:DEFERRABLE|INITIALLY|INCLUDE|NULLS\s+NOT\s+DISTINCT)\b`)
	primaryKeyword    = regexp.MustCompile(`(?i)\bPRIMARY\s+KEY\b`)
	uniqueKeyword     = regexp.MustCompile(`(?i)\bUNIQUE\b`)
)

func sqlName(written string) string {
	written = strings.TrimSpace(written)
	if strings.HasPrefix(written, `"`) {
		return strings.Trim(written, `"`)
	}
	return strings.ToLower(written)
}

// The column lists of an element of a CREATE TABLE body that declares a primary key or a unique constraint.
func elementConstraints(element string) (primary, unique []string) {
	if found := constraintElement.FindStringSubmatch(element); found != nil {
		var listed []string
		for written := range strings.SplitSeq(found[2], ",") {
			listed = append(listed, sqlName(written))
		}
		if uniqueKeyword.MatchString(found[1]) {
			return nil, listed
		}
		return listed, nil
	}
	column := columnElement.FindStringSubmatch(element)
	if column == nil {
		return nil, nil
	}
	options := quotedLiteral.ReplaceAllString(column[2], "''")
	if primaryKeyword.MatchString(options) {
		primary = []string{sqlName(column[1])}
	}
	if uniqueKeyword.MatchString(options) {
		unique = []string{sqlName(column[1])}
	}
	return primary, unique
}

func declaresBothConstraints(body string, columns []string) bool {
	if constraintOption.MatchString(body) {
		return false
	}
	var hasPrimary, hasUnique bool
	for _, element := range tableElements(body) {
		primary, unique := elementConstraints(element)
		hasPrimary = hasPrimary || slices.Equal(primary, columns)
		hasUnique = hasUnique || slices.Equal(unique, columns)
	}
	return hasPrimary && hasUnique
}

// Splits at the commas that no parenthesis or quote encloses.
func tableElements(body string) []string {
	var elements []string
	depth, start := 0, 0
	var quote rune
	for position, character := range body {
		switch {
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '\'' || character == '"':
			quote = character
		case character == '(':
			depth++
		case character == ')':
			depth--
		case character == ',' && depth == 0:
			elements = append(elements, strings.TrimSpace(body[start:position]))
			start = position + 1
		}
	}
	return append(elements, strings.TrimSpace(body[start:]))
}
