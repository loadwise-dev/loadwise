package ormprisma

import (
	"slices"
	"sort"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// engineSet is the set of database engines a statement can run on. The zero value holds every engine.
type engineSet struct {
	names []string
	// only means the set holds just names; otherwise it holds every engine except names.
	only bool
}

func oneEngine(name string) engineSet {
	return engineSet{names: []string{name}, only: true}
}

func (set engineSet) isEvery() bool {
	return !set.only && len(set.names) == 0
}

func (set engineSet) isEmpty() bool {
	return set.only && len(set.names) == 0
}

func (set engineSet) complement() engineSet {
	return engineSet{set.names, !set.only}
}

func (set engineSet) intersect(other engineSet) engineSet {
	switch {
	case set.isEvery():
		return other
	case other.isEvery():
		return set
	case set.only && other.only:
		return engineSet{keepNames(set.names, other.names, true), true}
	case set.only:
		return engineSet{keepNames(set.names, other.names, false), true}
	case other.only:
		return engineSet{keepNames(other.names, set.names, false), true}
	}
	return engineSet{append(slices.Clone(set.names), keepNames(other.names, set.names, false)...), false}
}

func (set engineSet) union(other engineSet) engineSet {
	return set.complement().intersect(other.complement()).complement()
}

// keepNames lists the names of from that names holds, or those it lacks.
func keepNames(from, names []string, held bool) []string {
	kept := []string{}
	for _, name := range from {
		if slices.Contains(names, name) == held {
			kept = append(kept, name)
		}
	}
	return kept
}

// engineCondition is what a template condition says about the engine. Its engines include every engine the condition
// can be true on; exact conditions are true on exactly those, so their negation can be read too.
type engineCondition struct {
	engines engineSet
	exact   bool
}

var unknownCondition = engineCondition{}

func negated(condition engineCondition) engineCondition {
	if !condition.exact {
		return unknownCondition
	}
	return engineCondition{condition.engines.complement(), true}
}

// templateAction is one Go template action, such as `{{if .Sqlite}}` or `{{- end -}}`.
var templateAction = regexp.MustCompile(`(?s)\{\{-?\s*(.*?)\s*-?\}\}`)

// conditionToken splits a template condition into parentheses and words.
var conditionToken = regexp.MustCompile(`[()]|[^\s()]+`)

// conditionParser reads the flags, `not`, `and` and `or` of a template condition. Anything else, such as a function
// call or a pipeline, can be true on any engine.
type conditionParser struct {
	tokens   []string
	position int
}

func parseCondition(text string) engineCondition {
	parser := &conditionParser{tokens: conditionToken.FindAllString(text, -1)}
	condition := parser.group()
	if parser.position != len(parser.tokens) {
		return unknownCondition
	}
	return condition
}

// group reads the tokens up to the closing parenthesis of the current group.
func (parser *conditionParser) group() engineCondition {
	if parser.position >= len(parser.tokens) {
		return unknownCondition
	}
	word := parser.tokens[parser.position]
	switch word {
	case "not":
		parser.position++
		operand := parser.operand()
		return parser.closed(negated(operand))
	case "and", "or":
		parser.position++
		return parser.closed(parser.combined(word == "and"))
	}
	if parser.isOperandEnd() {
		return parser.closed(parser.operand())
	}
	parser.skipGroup()
	return unknownCondition
}

func (parser *conditionParser) isOperandEnd() bool {
	next := parser.position + 1
	return next == len(parser.tokens) || parser.tokens[next] == ")"
}

// closed accepts a condition only when nothing but the end of its group follows it.
func (parser *conditionParser) closed(condition engineCondition) engineCondition {
	if parser.position < len(parser.tokens) && parser.tokens[parser.position] != ")" {
		parser.skipGroup()
		return unknownCondition
	}
	return condition
}

func (parser *conditionParser) combined(isAnd bool) engineCondition {
	result := engineCondition{exact: true}
	if !isAnd {
		result.engines = engineSet{only: true}
	}
	count := 0
	for parser.position < len(parser.tokens) && parser.tokens[parser.position] != ")" {
		operand := parser.operand()
		count++
		if isAnd {
			result = engineCondition{result.engines.intersect(operand.engines), result.exact && operand.exact}
		} else {
			result = engineCondition{result.engines.union(operand.engines), result.exact && operand.exact}
		}
	}
	if count < 2 {
		return unknownCondition
	}
	return result
}

// operand reads one parenthesized group or one word.
func (parser *conditionParser) operand() engineCondition {
	if parser.position >= len(parser.tokens) {
		return unknownCondition
	}
	word := parser.tokens[parser.position]
	parser.position++
	if word == "(" {
		condition := parser.group()
		if parser.position >= len(parser.tokens) {
			return unknownCondition
		}
		parser.position++
		return condition
	}
	return flagCondition(word)
}

// flagCondition reads a flag such as `.Postgresql` that is true on one engine only.
func flagCondition(word string) engineCondition {
	field, isField := strings.CutPrefix(word, ".")
	if !isField || field == "" || strings.Contains(field, ".") {
		return unknownCondition
	}
	if engine := schema.MigrationDialect(field); engine != "" {
		return engineCondition{oneEngine(engine), true}
	}
	return unknownCondition
}

func (parser *conditionParser) skipGroup() {
	depth := 0
	for ; parser.position < len(parser.tokens); parser.position++ {
		switch parser.tokens[parser.position] {
		case "(":
			depth++
		case ")":
			if depth == 0 {
				return
			}
			depth--
		}
	}
}

// templateArm is one open branch of an if, range, with or define action.
type templateArm struct {
	id int
	// current is the condition under which the branch runs; earlier joins the conditions of the branches before it.
	current, earlier engineCondition
}

// templateSpan is SQL text between two template actions, with the engines that run it.
type templateSpan struct {
	start, end int
	engines    engineSet
	// arm identifies the innermost open branch, or is -1 outside every branch.
	arm int
}

// utf16Cursor converts increasing byte offsets of a text into the UTF-16 offsets that migration indexes use.
type utf16Cursor struct {
	text           string
	byteAt, unitAt int
}

func (cursor *utf16Cursor) at(byteOffset int) int {
	cursor.unitAt += tsx.UTF16Len(cursor.text[cursor.byteAt:byteOffset])
	cursor.byteAt = byteOffset
	return cursor.unitAt
}

// templateSpans lists the SQL text inside the branches of a Go template. A template whose actions do not nest is not
// read, so every engine runs all of it.
func templateSpans(text string) []templateSpan {
	if !strings.Contains(text, "{{") {
		return nil
	}
	var spans []templateSpan
	var arms []templateArm
	cursor := &utf16Cursor{text: text}
	textStart, nextArm := 0, 0
	for _, match := range templateAction.FindAllStringSubmatchIndex(text, -1) {
		actionStart := cursor.at(match[0])
		if len(arms) > 0 && actionStart > textStart {
			spans = append(spans, templateSpan{textStart, actionStart, armEngines(arms), arms[len(arms)-1].id})
		}
		var nested bool
		arms, nextArm, nested = applyAction(arms, text[match[2]:match[3]], nextArm)
		if !nested {
			return nil
		}
		textStart = cursor.at(match[1])
	}
	if len(arms) > 0 {
		return nil
	}
	return spans
}

func armEngines(arms []templateArm) engineSet {
	engines := engineSet{}
	for _, arm := range arms {
		engines = engines.intersect(arm.current.engines)
	}
	return engines
}

// applyAction opens, switches or closes a branch. It reports false for an end or else without an open branch.
func applyAction(arms []templateArm, action string, nextArm int) ([]templateArm, int, bool) {
	keyword, rest, _ := strings.Cut(action, " ")
	switch keyword {
	case "if":
		condition := parseCondition(rest)
		return append(arms, templateArm{nextArm, condition, condition}), nextArm + 1, true
	case "range", "with", "define", "block":
		return append(arms, templateArm{id: nextArm}), nextArm + 1, true
	case "end":
		if len(arms) == 0 {
			return arms, nextArm, false
		}
		return arms[:len(arms)-1], nextArm, true
	case "else":
		if len(arms) == 0 {
			return arms, nextArm, false
		}
		arms[len(arms)-1] = elseArm(arms[len(arms)-1], strings.TrimSpace(rest), nextArm)
		return arms, nextArm + 1, true
	}
	return arms, nextArm, true
}

// elseArm runs where no earlier branch did, and for `else if` only where its own condition holds too.
func elseArm(arm templateArm, rest string, id int) templateArm {
	current := negated(arm.earlier)
	earlier := unknownCondition
	if condition, isIf := strings.CutPrefix(rest, "if "); isIf {
		own := parseCondition(condition)
		current = engineCondition{current.engines.intersect(own.engines), current.exact && own.exact}
		earlier = engineCondition{arm.earlier.engines.union(own.engines), arm.earlier.exact && own.exact}
	} else if rest != "" {
		current = unknownCondition
	}
	return templateArm{id, current, earlier}
}

// tableCreation is a CREATE TABLE without IF NOT EXISTS, which fails where the table already exists.
type tableCreation struct {
	table string
	at    int
}

var plainTableCreation = regexp.MustCompile("(?i)\\bCREATE\\s+(?:UNLOGGED\\s+)?TABLE\\s+(IF\\s+NOT\\s+EXISTS\\s+)?([\\w.`\"\\[\\]]+)")

func tableCreations(text string) []tableCreation {
	var creations []tableCreation
	cursor := &utf16Cursor{text: text}
	for _, match := range plainTableCreation.FindAllStringSubmatchIndex(text, -1) {
		at := cursor.at(match[0])
		if match[2] < 0 {
			creations = append(creations, tableCreation{schema.TableKey(text[match[4]:match[5]]), at})
		}
	}
	return creations
}

// scriptLayout is what a SQL migration says about where its statements run.
type scriptLayout struct {
	spans     []templateSpan
	creations []tableCreation
}

// codeRollbackHandler matches a down handler in a code migration file whose body may run out of source order.
var codeRollbackHandler = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(?:async\s+)?(?:function\s+down\b|down\s*[:(]|(?:const|let|var)\s+down\s*=|(?:module\.)?exports\.down\s*=)`)

func readScriptLayout(file, text string) *scriptLayout {
	if strings.HasSuffix(strings.ToLower(file), ".sql") {
		// A commented-out definition or a goose Down section creates nothing.
		return &scriptLayout{spans: templateSpans(text), creations: tableCreations(schema.MigrationWithoutComments(text, file))}
	}
	// Code migrations can declare the undoing half before the forward one, so skip files with a down handler.
	if !strings.Contains(strings.ToUpper(text), "CREATE") || codeRollbackHandler.MatchString(text) {
		return &scriptLayout{}
	}
	return &scriptLayout{creations: tableCreations(schema.MigrationWithoutComments(text, file))}
}

func (layout *scriptLayout) spanAt(offset int) (engineSet, int) {
	next := sort.Search(len(layout.spans), func(position int) bool { return layout.spans[position].end > offset })
	if next < len(layout.spans) && layout.spans[next].start <= offset {
		return layout.spans[next].engines, layout.spans[next].arm
	}
	return engineSet{}, -1
}

// createsTable tells whether the script creates the table before the offset, in the same template branch.
func (layout *scriptLayout) createsTable(table string, offset int) bool {
	_, arm := layout.spanAt(offset)
	for _, creation := range layout.creations {
		if creation.table != table || creation.at > offset {
			continue
		}
		if _, creationArm := layout.spanAt(creation.at); creationArm == arm {
			return true
		}
	}
	return false
}

// labelledEngine is the engine that an index's history, a `.<engine>.sql` file name or its folder names, or "".
func labelledEngine(index comparableIndex) string {
	if index.dialect != "" {
		return index.dialect
	}
	stem, isScript := strings.CutSuffix(tspath.GetBaseFileName(index.file), ".sql")
	if !isScript {
		return ""
	}
	if engine := schema.MigrationDialect(stem[strings.LastIndex(stem, ".")+1:]); engine != "" {
		return engine
	}
	return schema.MigrationDialect(tspath.GetDirectoryPath(index.file))
}

// markCoexistence records which engines run each index of one table's group and which creation of the table it belongs
// to. It tells whether either limits which indexes a database can hold together.
func markCoexistence(group []comparableIndex, layoutOf func(string) *scriptLayout) bool {
	limited := false
	for position := range group {
		index := &group[position]
		engines, _ := layoutOf(index.file).spanAt(index.at)
		if engine := labelledEngine(*index); engine != "" {
			engines = engines.intersect(oneEngine(engine))
		}
		// Labels that read as no engine, such as a MariaDB branch after a MySQL one (both map to mysql), prove
		// nothing about where the statement runs.
		if engines.isEmpty() {
			engines = engineSet{}
		}
		index.engines = engines
		limited = limited || !engines.isEvery()
	}
	return markGenerations(group, layoutOf) || limited
}

// markGenerations numbers the creations of the table in the group's creation order. A database cannot create a table
// that exists, and a drop in between would have removed the earlier indexes, so the indexes of two creations belong
// to different databases. An index added by another script after a second creation may be on either table, and so
// may one ordered before the first creation, since a script that is not plain SQL can create the table first.
func markGenerations(group []comparableIndex, layoutOf func(string) *scriptLayout) bool {
	creates := make([]bool, len(group))
	creator, creations := "", 0
	for position, index := range group {
		creates[position] = layoutOf(index.file).createsTable(schema.TableKey(index.table), index.at)
		if creates[position] && index.file != creator {
			creator = index.file
			creations++
		}
	}
	creator, generation := "", -1
	for position := range group {
		index := &group[position]
		if creates[position] && index.file != creator {
			creator = index.file
			generation++
		}
		index.generation, index.exactGeneration = generation, creates[position] || generation == 0
		if generation < 0 {
			index.generation = creations
		}
	}
	return creations > 1
}

// mayCoexist tells whether one database can hold both indexes.
func mayCoexist(first, second comparableIndex) bool {
	// Two CREATE TABLE statements in one migration cannot both create the same live table.
	if first.fromCreateTable && second.fromCreateTable && first.file == second.file && first.at != second.at {
		return false
	}
	if first.engines.intersect(second.engines).isEmpty() {
		return false
	}
	switch {
	case first.exactGeneration && second.exactGeneration:
		return first.generation == second.generation
	case first.exactGeneration:
		return first.generation <= second.generation
	case second.exactGeneration:
		return second.generation <= first.generation
	}
	return true
}
