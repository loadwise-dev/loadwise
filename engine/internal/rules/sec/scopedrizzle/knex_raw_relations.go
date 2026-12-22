// Port of lib/security/scope/knex-raw-relations.ts.
package scopedrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

var sqlIdentifier = jsre.MustCompile(`^[a-z_]\w*$`, "i")

// `WITH ORDINALITY`, `WITH TIES`, `WITH ROLLUP` and `WITH CHECK OPTION` are not CTE lists.
var nonCteModifier = jskit.SetOf("ORDINALITY", "TIES", "ROLLUP", "CHECK")

// tokenAt is `tokens[index]`: nil for undefined (an index outside the list).
func tokenAt(tokens []model.MysqlToken, index int) *model.MysqlToken {
	if index < 0 || index >= len(tokens) {
		return nil
	}
	return &tokens[index]
}

// isWordToken is `token?.type === 'word'`.
func isWordToken(token *model.MysqlToken) bool {
	return token != nil && token.Type == model.MysqlTokenTypeWord
}

// isPunctToken is `token?.type === 'punct' && token.value === value`.
func isPunctToken(token *model.MysqlToken, value string) bool {
	return token != nil && token.Type == model.MysqlTokenTypePunct && token.Value == value
}

// rawTableName returns "" for undefined (an empty name fails every reader's truthiness test too).
func rawTableName(token *model.MysqlToken) string {
	if token == nil {
		return ""
	}
	if token.Type == model.MysqlTokenTypeWord || token.Type == model.MysqlTokenTypeIdent {
		return token.Value
	}
	if token.Type == model.MysqlTokenTypeString && len(token.Value) > 0 && token.Value[0] == '"' && token.Value[len(token.Value)-1] == '"' {
		if len(token.Value) < 2 {
			// `"`.slice(1, -1) is empty.
			return ""
		}
		return strings.ReplaceAll(token.Value[1:len(token.Value)-1], `""`, `"`)
	}
	return ""
}

// A bracket identifier names the exact text between its brackets, so only a token that spans the whole
// interior names it: `[invoice]` stays `invoice`, while `[ invoice ]` names a table with spaces.
func bracketedNameSpansInterior(tokens []model.MysqlToken, index int) bool {
	open := tokenAt(tokens, index)
	word := tokenAt(tokens, index+1)
	closing := tokenAt(tokens, index+2)
	if word == nil || open == nil || open.Value != "[" || closing == nil || closing.Value != "]" {
		return false
	}
	return open.End == word.Start && word.End == closing.Start
}

// rawIdentifierResult is the `{ name, next, quoted }` object rawIdentifier returns.
type rawIdentifierResult struct {
	name   string
	next   int
	quoted bool
}

func rawIdentifier(tokens []model.MysqlToken, index int) *rawIdentifierResult {
	bracketed := isPunctToken(tokenAt(tokens, index), "[")
	if bracketed && !bracketedNameSpansInterior(tokens, index) {
		return nil
	}
	offset := 0
	if bracketed {
		offset = 1
	}
	token := tokenAt(tokens, index+offset)
	name := rawTableName(token)
	if name != "" && sqlIdentifier.Test(name) {
		next := index + 1
		if bracketed {
			next = index + 3
		}
		return &rawIdentifierResult{name: name, next: next, quoted: !bracketed && token != nil && token.Type == model.MysqlTokenTypeString}
	}
	return nil
}

// PostgreSQL folds an unquoted identifier to lower case and matches a double-quoted one literally.
// Backtick (`MySQL`) and bracket (`SQL Server`) names follow those dialects' case-insensitive default.
func identifierKey(name string, quoted bool) string {
	if quoted {
		return name
	}
	return jskit.ToLowerCase(name)
}

type relationGroup string

const (
	relationGroupProjection relationGroup = "projection"
	relationGroupFrom       relationGroup = "from"
	relationGroupJoin       relationGroup = "join"
	relationGroupValues     relationGroup = "values"
)

// rawRelationState is RawRelationState. groups is only looked up, never iterated.
type rawRelationState struct {
	groups map[int]relationGroup
	tables []string
	// CTE names visible inside each open group, inherited by the subqueries it contains.
	ctes []map[string]bool
}

// cteSetAt is `state.ctes[depth]`: ok is false for undefined (a depth outside the list).
func (state *rawRelationState) cteSetAt(depth int) (set map[string]bool, ok bool) {
	if depth < 0 || depth >= len(state.ctes) {
		return nil, false
	}
	return state.ctes[depth], true
}

type rawScanCursor struct {
	depth    int
	brackets int
}

type rawRelationName struct {
	name   string
	quoted bool
}

func rawRelationNameAt(tokens []model.MysqlToken, index int) *rawRelationName {
	first := rawIdentifier(tokens, index)
	if first == nil {
		return nil
	}
	qualified := false
	if dot := tokenAt(tokens, first.next); dot != nil && dot.Value == "." {
		qualified = true
	}
	var second *rawIdentifierResult
	if qualified {
		second = rawIdentifier(tokens, first.next+1)
	}
	if qualified && second == nil {
		return nil
	}
	after := first.next
	if second != nil {
		after = second.next
	}
	if token := tokenAt(tokens, after); token != nil && token.Value == "(" {
		return nil
	}
	// A schema-qualified name never names a CTE, so its case rules do not matter here.
	if second != nil {
		return &rawRelationName{name: first.name + "." + second.name, quoted: false}
	}
	return &rawRelationName{name: first.name, quoted: first.quoted}
}

// `IS [NOT] DISTINCT FROM` compares values; its `FROM` never introduces a relation.
func comparisonFrom(tokens []model.MysqlToken, index int) bool {
	previous := tokenAt(tokens, index-1)
	if !isWordToken(previous) || previous.Upper != "DISTINCT" {
		return false
	}
	before := tokenAt(tokens, index-2)
	return isWordToken(before) && (before.Upper == "IS" || before.Upper == "NOT")
}

func readRawRelations(tokens []model.MysqlToken, start int, depth int, state *rawRelationState) {
	target := start
	groupDepth := depth
	for target < len(tokens) {
		token := tokens[target]
		if token.Type == model.MysqlTokenTypeWord && (token.Upper == "LATERAL" || token.Upper == "ONLY") {
			target++
			continue
		}
		if token.Type != model.MysqlTokenTypePunct || token.Value != "(" {
			break
		}
		groupDepth++
		target++
		if next := tokenAt(tokens, target); isWordToken(next) {
			if next.Upper == "SELECT" || next.Upper == "WITH" {
				state.groups[groupDepth] = relationGroupProjection
				return
			}
			if next.Upper == "TABLE" {
				state.groups[groupDepth] = relationGroupProjection
				target++
				continue
			}
			// `VALUES` rows hold expressions, so a row separator never introduces a relation.
			if next.Upper == "VALUES" {
				state.groups[groupDepth] = relationGroupValues
				return
			}
		}
		state.groups[groupDepth] = relationGroupJoin
	}
	table := rawRelationNameAt(tokens, target)
	// An unqualified name bound by a visible CTE reads that CTE, not a physical table. Quoted and
	// unquoted spellings follow different case rules, so the binding keeps its quoted form.
	if table != nil {
		visible, _ := state.cteSetAt(depth)
		if !visible[identifierKey(table.name, table.quoted)] {
			state.tables = append(state.tables, table.name)
		}
	}
}

// An `AS` label and a `qualifier.keyword` member are identifiers, never clause keywords.
func identifierPosition(tokens []model.MysqlToken, index int) bool {
	previous := tokenAt(tokens, index-1)
	if isPunctToken(previous, ".") {
		return true
	}
	return isWordToken(previous) && previous.Upper == "AS"
}

var fromClauseEnders = jskit.SetOf("WHERE", "GROUP", "HAVING", "WINDOW", "ORDER", "LIMIT", "OFFSET", "FETCH", "UNION", "INTERSECT", "EXCEPT", "FOR")

func entersRawRelation(tokens []model.MysqlToken, index int, depth int, groups map[int]relationGroup) bool {
	token := tokens[index]
	group := groups[depth]
	if depth != 0 && group == "" {
		return false
	}
	if token.Type == model.MysqlTokenTypePunct {
		return token.Value == "," && group != relationGroupProjection && group != relationGroupValues
	}
	if token.Type != model.MysqlTokenTypeWord || identifierPosition(tokens, index) {
		return false
	}
	if token.Upper == "FROM" && comparisonFrom(tokens, index) {
		return false
	}
	if group != "" && group != relationGroupJoin && token.Upper == "FROM" {
		groups[depth] = relationGroupFrom
		return true
	}
	// `WITH ... TABLE table_name` is a query statement whose only source is the named table.
	if group == relationGroupProjection && token.Upper == "TABLE" {
		return true
	}
	if group == relationGroupFrom && fromClauseEnders[token.Upper] {
		groups[depth] = relationGroupProjection
	}
	if token.Upper == "APPLY" {
		modifier := tokenAt(tokens, index-1)
		return isWordToken(modifier) && (modifier.Upper == "CROSS" || modifier.Upper == "OUTER")
	}
	return token.Upper == "JOIN" || token.Upper == "STRAIGHT_JOIN"
}

func escapedClosingBracket(token *model.MysqlToken, next *model.MysqlToken) bool {
	return isPunctToken(next, "]") && next.Start == token.End
}

func isBracketIdentifierStart(tokens []model.MysqlToken, index int) bool {
	token := tokenAt(tokens, index)
	if !isPunctToken(token, "[") {
		return false
	}
	previous := tokenAt(tokens, index-1)
	if previous == nil {
		return true
	}
	if previous.End < token.Start {
		return true
	}
	return previous.Type == model.MysqlTokenTypePunct && previous.Value != ")" && previous.Value != "]"
}

// bracketIdentifierEnd: ok is false for undefined.
func bracketIdentifierEnd(tokens []model.MysqlToken, start int) (end int, ok bool) {
	if !isBracketIdentifierStart(tokens, start) {
		return 0, false
	}
	for index := start + 1; index < len(tokens); index++ {
		token := &tokens[index]
		if token.Type != model.MysqlTokenTypePunct || token.Value != "]" {
			continue
		}
		if !escapedClosingBracket(token, tokenAt(tokens, index+1)) {
			return index, true
		}
		index++
	}
	return 0, false
}

// Bracket identifiers are opaque names, so their contents never form relations. ok is false for undefined.
func bracketToken(tokens []model.MysqlToken, index int, cursor *rawScanCursor) (skipped int, ok bool) {
	if cursor.brackets == 0 {
		if end, found := bracketIdentifierEnd(tokens, index); found {
			return end, true
		}
	}
	token := &tokens[index]
	if token.Type != model.MysqlTokenTypePunct {
		return 0, false
	}
	if token.Value == "[" {
		cursor.brackets++
		return index, true
	}
	if token.Value != "]" || cursor.brackets == 0 {
		return 0, false
	}
	if cursor.brackets == 1 && escapedClosingBracket(token, tokenAt(tokens, index+1)) {
		return index + 1, true
	}
	cursor.brackets--
	return index, true
}

func enterRawParenGroup(tokens []model.MysqlToken, index int, depth int, state *rawRelationState) int {
	nextDepth := depth + 1
	next := tokenAt(tokens, index+1)
	_, hasGroup := state.groups[depth]
	if state.groups[depth] == relationGroupProjection && isPunctToken(next, "(") {
		// A redundantly parenthesized query keeps the query context of its wrapper.
		state.groups[nextDepth] = relationGroupProjection
	} else if hasGroup && isWordToken(next) {
		if next.Upper == "SELECT" || next.Upper == "WITH" {
			state.groups[nextDepth] = relationGroupProjection
		} else if _, nextHasGroup := state.groups[nextDepth]; next.Upper == "TABLE" && !nextHasGroup {
			state.groups[nextDepth] = relationGroupProjection
			readRawRelations(tokens, index+2, nextDepth, state)
		}
	}
	return nextDepth
}

// `(` and `)` open and close a query scope, carrying inherited CTE names inward.
func parenToken(tokens []model.MysqlToken, index int, cursor *rawScanCursor, state *rawRelationState) bool {
	token := tokens[index]
	if token.Type != model.MysqlTokenTypePunct {
		return false
	}
	if token.Value == "(" {
		inherited := map[string]bool{}
		current, _ := state.cteSetAt(cursor.depth)
		for name := range current {
			inherited[name] = true
		}
		state.ctes = append(state.ctes, inherited)
		cursor.depth = enterRawParenGroup(tokens, index, cursor.depth, state)
		return true
	}
	if token.Value != ")" {
		return false
	}
	delete(state.groups, cursor.depth)
	if len(state.ctes) > 1 {
		state.ctes = state.ctes[:len(state.ctes)-1]
	}
	cursor.depth--
	return true
}

type rawCteBinding struct {
	name string
	// Token index from which the binding hides a same-named relation from the scanned query.
	from int
}

// Bracket identifiers are opaque to nesting and UNION detection.
func nextRawToken(tokens []model.MysqlToken, index int) int {
	token := tokens[index]
	if token.Type != model.MysqlTokenTypePunct || token.Value != "[" {
		return index + 1
	}
	if end, found := bracketIdentifierEnd(tokens, index); found {
		return end + 1
	}
	return index + 1
}

// Index of the `)` that closes the parenthesis group opening at `start`; ok is false for undefined.
func parenGroupEnd(tokens []model.MysqlToken, start int) (end int, ok bool) {
	depth := 0
	for index := start; index < len(tokens); index = nextRawToken(tokens, index) {
		token := tokens[index]
		if token.Type != model.MysqlTokenTypePunct {
			continue
		}
		if token.Value == "(" {
			depth++
		} else if token.Value == ")" && depth > 0 {
			depth--
			if depth == 0 {
				return index, true
			}
		}
	}
	return 0, false
}

// A CTE declaration is `name [(columns)] AS body`, so the body opens after an optional column list
// and the `AS` modifiers. ok is false for undefined.
func cteBodyStart(tokens []model.MysqlToken, afterName int) (start int, ok bool) {
	index := afterName
	if token := tokenAt(tokens, index); token != nil && token.Value == "(" {
		closing, found := parenGroupEnd(tokens, index)
		if !found {
			closing = len(tokens)
		}
		index = closing + 1
	}
	for isWordToken(tokenAt(tokens, index)) {
		index++
	}
	if token := tokenAt(tokens, index); token != nil && token.Value == "(" {
		return index, true
	}
	return 0, false
}

// A non-recursive body that names its own CTE is ambiguous: PostgreSQL and MySQL read the physical
// table, while SQLite and SQL Server recurse without the `RECURSIVE` keyword. Those dialects only
// accept that recursion as a top-level compound `UNION`, so a compound body counts as the CTE and a
// bare body keeps its physical-table detection. A `UNION` inside a nested subquery never qualifies.
func topLevelUnion(tokens []model.MysqlToken, start int, closing int) bool {
	depth := 0
	for index := start + 1; index < closing; index = nextRawToken(tokens, index) {
		token := tokens[index]
		if token.Type == model.MysqlTokenTypePunct && token.Value == "(" {
			depth++
		} else if token.Type == model.MysqlTokenTypePunct && token.Value == ")" {
			depth--
		} else if depth == 0 && token.Type == model.MysqlTokenTypeWord && token.Upper == "UNION" {
			return true
		}
	}
	return false
}

type rawCteName struct {
	name string
	// Token index that follows the declared name.
	next int
}

// A body-less declaration is not a CTE list, so the scan stops at the token that follows the name.
func rawCteNameAt(tokens []model.MysqlToken, index int) *rawCteName {
	identifier := rawIdentifier(tokens, index)
	if identifier == nil {
		return nil
	}
	after := tokenAt(tokens, identifier.next)
	// A CTE name is followed by its column list or `AS`; anything else is not a CTE list.
	if after != nil && (after.Value == "(" || (after.Type == model.MysqlTokenTypeWord && after.Upper == "AS")) {
		return &rawCteName{name: identifierKey(identifier.name, identifier.quoted), next: identifier.next}
	}
	return nil
}

// Each modifier spelling can still name a CTE (`WITH ties AS ...`). A declaration is `name [(columns)]
// AS body`, while `WITH ORDINALITY AS alias(...)` and `WITH CHECK OPTION` do not open a query body.
func cteDeclaration(tokens []model.MysqlToken, index int) bool {
	next := tokenAt(tokens, index+1)
	if next != nil && next.Value == "(" {
		return true
	}
	if next == nil || next.Type != model.MysqlTokenTypeWord || next.Upper != "AS" {
		return false
	}
	body := tokenAt(tokens, index+2)
	return body != nil && (body.Value == "(" || (body.Type == model.MysqlTokenTypeWord && (body.Upper == "NOT" || body.Upper == "MATERIALIZED")))
}

// Names bound by `WITH [RECURSIVE] name [(columns)] AS body`. A non-recursive binding hides a
// physical table from the statement after the list and from later bodies, so an earlier body still
// reads the table it names; a compound body that names its own CTE hides it there too because SQLite
// and SQL Server read it recursively. `RECURSIVE` bindings are visible to every body, including
// their own.
func rawCteBindings(tokens []model.MysqlToken, start int) []rawCteBinding {
	first := tokenAt(tokens, start+1)
	if isWordToken(first) && nonCteModifier[first.Upper] && !cteDeclaration(tokens, start+1) {
		return []rawCteBinding{}
	}
	recursive := isWordToken(first) && first.Upper == "RECURSIVE"
	bindings := []rawCteBinding{}
	index := start + 1
	if recursive {
		index = start + 2
	}
	for index < len(tokens) {
		declaration := rawCteNameAt(tokens, index)
		if declaration == nil {
			return []rawCteBinding{}
		}
		body, hasBody := cteBodyStart(tokens, declaration.next)
		if !hasBody {
			return []rawCteBinding{}
		}
		closing, hasClose := parenGroupEnd(tokens, body)
		if !hasClose {
			return []rawCteBinding{}
		}
		from := closing + 1
		if recursive {
			from = start
		} else if topLevelUnion(tokens, body, closing) {
			from = body
		}
		bindings = append(bindings, rawCteBinding{name: declaration.name, from: from})
		index = closing + 2
		comma := tokenAt(tokens, closing+1)
		if comma == nil || comma.Type != model.MysqlTokenTypePunct || comma.Value != "," {
			break
		}
	}
	return bindings
}

// rawJoinedTableNames is the `export { rawJoinedTableNames }` of the file.
func rawJoinedTableNames(tokens []model.MysqlToken) []string {
	state := &rawRelationState{groups: map[int]relationGroup{}, tables: []string{}, ctes: []map[string]bool{{}}}
	cursor := &rawScanCursor{}
	type pendingBinding struct {
		rawCteBinding
		depth int
	}
	var pending []pendingBinding
	nextIndex := 0
	for nextIndex < len(tokens) {
		index := nextIndex
		nextIndex++
		if skipped, found := bracketToken(tokens, index, cursor); found {
			nextIndex = skipped + 1
			continue
		}
		if cursor.brackets != 0 {
			continue
		}
		for len(pending) > 0 && pending[0].from <= index {
			binding := pending[0]
			pending = pending[1:]
			if set, found := state.cteSetAt(binding.depth); found {
				set[binding.name] = true
			}
		}
		if parenToken(tokens, index, cursor, state) {
			continue
		}
		token := tokens[index]
		if _, found := state.cteSetAt(cursor.depth); token.Type == model.MysqlTokenTypeWord && token.Upper == "WITH" && found {
			// A nested list can finish before the binding of its wrapper, so keep the queue in token order.
			for _, binding := range rawCteBindings(tokens, index) {
				pending = append(pending, pendingBinding{rawCteBinding: binding, depth: cursor.depth})
			}
			jskit.SortStable(pending, func(left pendingBinding, right pendingBinding) int { return left.from - right.from })
		}
		if entersRawRelation(tokens, index, cursor.depth, state.groups) {
			readRawRelations(tokens, index+1, cursor.depth, state)
		}
	}
	return state.tables
}
