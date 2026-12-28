package queryloops

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	groupedKeyNote   = "Rows are grouped through a Map in query order, so the key must be a string or number of the same type the column comes back as (not a Date, Decimal, Buffer or a bigint read as a string), and is compared exactly, without a case-insensitive collation."
	nullKeyNote      = "An item whose key is null or undefined now gets no rows, where its own query matched rows with a null key (or, for undefined, no filter at all)."
	mapKeyNote       = "Rows are matched through a Map, so the key must be a string or number value (not a Date, Decimal or Buffer)."
	setKeyNote       = "Keys are matched through a Set, so the key must be a string or number value (not a Date, Decimal or Buffer)."
	duplicateKeyNote = "If several rows share a key, the Map keeps the first one the batched query returns; without an explicit order that may not be the row the per-item query returned."
)

var primaryKeyFields = jskit.NewSet("id", "_id")

type lookupRewrite struct {
	site       *loopLookupSite
	sourceFile *ast.SourceFile
	rowsBase   string
	rowName    string
	field      string
	keyValue   *ast.Node
	fetchLine  string
	note       string
	setup      []string
	fetched    string
	keyOf      func(string) string
}

func sameKey(text string) string { return text }

func isPrimaryKeyField(field string) bool { return primaryKeyFields.Has(field) }

func rowEntries(rows, rowName, entry string, uniqueKey bool) string {
	entries := rows + ".map((" + rowName + ") => " + entry + ")"
	if uniqueKey {
		return entries
	}
	return entries + ".reverse()"
}

func keyedLookup(cfg lookupRewrite, missingRow string, uniqueKey bool) *sitefix.Result {
	if missingRow == "" {
		missingRow = "null"
	}
	keyOf := cfg.keyOf
	if keyOf == nil {
		keyOf = sameKey
	}
	fetched := cfg.fetched
	if fetched == "" {
		fetched = "await " + cfg.fetchLine
	}
	rows := rowsName(cfg.sourceFile, cfg.rowsBase)
	if rows == "" {
		return nil
	}
	byKey := usableName(cfg.sourceFile, rows+"By"+capitalized(cfg.field))
	if byKey == "" {
		return nil
	}
	entry := "[" + keyOf(cfg.rowName+"."+cfg.field) + ", " + cfg.rowName + "]" + asConst(cfg.sourceFile)
	suffix := " ?? null"
	if missingRow == "undefined" {
		suffix = ""
	}
	lookup := byKey + ".get(" + keyOf(fixkit.TextOf(cfg.sourceFile, cfg.keyValue)) + ")" + suffix
	lines := append(slices.Clone(cfg.setup),
		"const "+rows+" = "+fetched+";",
		"const "+byKey+" = new Map("+rowEntries(rows, cfg.rowName, entry, uniqueKey)+");",
	)
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.InsertLinesBefore(cfg.sourceFile, cfg.site.loop, lines),
			fixkit.ReplaceNode(cfg.sourceFile, cfg.site.awaited, inSlot(cfg.site.awaited, lookup)),
		},
		Note: cfg.note,
	}
}

func indentationStep(sourceFile *ast.SourceFile, loop *ast.Node) string {
	body := loop.AsForInOrOfStatement().Statement
	if ast.IsBlock(body) {
		stmts := tsx.Statements(body)
		if len(stmts) > 0 {
			inner := indentationOf(sourceFile, stmts[0])
			outer := indentationOf(sourceFile, loop)
			if len(inner) > len(outer) {
				return inner[len(outer):]
			}
		}
	}
	return "  "
}

func groupedLookup(cfg lookupRewrite) *sitefix.Result {
	keyOf := cfg.keyOf
	if keyOf == nil {
		keyOf = sameKey
	}
	fetched := cfg.fetched
	if fetched == "" {
		fetched = "await " + cfg.fetchLine
	}
	rows := rowsName(cfg.sourceFile, cfg.rowsBase)
	if rows == "" || cfg.rowName == rows {
		return nil
	}
	byKey := usableName(cfg.sourceFile, rows+"By"+capitalized(cfg.field))
	if byKey == "" {
		return nil
	}
	group := usableName(cfg.sourceFile, "group")
	if group == "" {
		return nil
	}
	step := indentationStep(cfg.sourceFile, cfg.site.loop)
	mapType := ""
	if typeScriptFileRe.Test(cfg.sourceFile.FileName()) {
		mapType = "<unknown, typeof " + rows + ">"
	}
	lookup := byKey + ".get(" + keyOf(fixkit.TextOf(cfg.sourceFile, cfg.keyValue)) + ") ?? []"
	rowKey := keyOf(cfg.rowName + "." + cfg.field)
	replacement := "[...(" + lookup + ")]"
	if distinctKeys(cfg.site, cfg.keyValue) {
		replacement = lookup
	}
	lines := append(slices.Clone(cfg.setup),
		"const "+rows+" = "+fetched+";",
		"const "+byKey+" = new Map"+mapType+"();",
		"for (const "+cfg.rowName+" of "+rows+") {",
		step+"const "+group+" = "+byKey+".get("+rowKey+") ?? [];",
		step+group+".push("+cfg.rowName+");",
		step+byKey+".set("+rowKey+", "+group+");",
		"}",
	)
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.InsertLinesBefore(cfg.sourceFile, cfg.site.loop, lines),
			fixkit.ReplaceNode(cfg.sourceFile, cfg.site.awaited, inSlot(cfg.site.awaited, replacement)),
		},
		Note: cfg.note,
	}
}

func ownIdKey(keyValue *ast.Node) bool {
	value := skipParentheses(keyValue)
	return ast.IsPropertyAccessExpression(value) && value.Name().Text() == "id"
}

func joinNotes(notes []string) string {
	var kept []string
	for _, note := range notes {
		if note != "" {
			kept = append(kept, note)
		}
	}
	return strings.Join(kept, " ")
}

type orderedStrings struct {
	keys  []string
	byKey map[string]string
}

func (o *orderedStrings) set(key, value string) {
	if _, exists := o.byKey[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.byKey[key] = value
}

func (o *orderedStrings) values() []string {
	out := make([]string, len(o.keys))
	for i, k := range o.keys {
		out[i] = o.byKey[k]
	}
	return out
}

func invariantOptions(sourceFile *ast.SourceFile, options *orderedProps, site loopKeySite, allowed *jskit.Set[string]) *orderedStrings {
	texts := &orderedStrings{byKey: make(map[string]string)}
	for _, name := range options.keys {
		if name == "where" {
			continue
		}
		prop := options.get(name)
		if !allowed.Has(name) || !ast.IsPropertyAssignment(prop) {
			return nil
		}
		uses, ok := readsOnlyNames(prop.Initializer(), site.names, site.locals)
		if !ok || uses || strings.Contains(fixkit.TextOf(sourceFile, prop), "\n") {
			return nil
		}
		texts.set(name, fixkit.TextOf(sourceFile, prop))
	}
	return texts
}

func whereWith(sourceFile *ast.SourceFile, key *loopItemKey, keyCondition string) string {
	parts := make([]string, 0, key.properties.size())
	for _, name := range key.properties.keys {
		prop := key.properties.get(name)
		if prop == key.property {
			parts = append(parts, name+": "+keyCondition)
		} else {
			parts = append(parts, fixkit.TextOf(sourceFile, prop))
		}
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}
