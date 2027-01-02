package ruledata

// The illustrative examples of the rules. The texts are data (examples/<pillar>.json, which the TypeScript readers in
// lib/editor use too); which one a finding gets is decided here.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var ScriptLanguages = []string{"javascript", "javascriptreact", "typescript", "typescriptreact"}

// ScriptLanguage is the example language of a JavaScript or TypeScript editor language.
func ScriptLanguage(languageID string) string {
	if strings.HasPrefix(languageID, "typescript") {
		return "typescript"
	}
	return "javascript"
}

var (
	placementPolicy = lazyregexp.MustCompile(`^The project places files ending in ([\w.-]+) under ([\w./-]+)\.(?:\n|$)`)
	fsSyncMethod    = lazyregexp.MustCompile(`\bfs\.([a-zA-Z]+)Sync\b`)
	wideSelect      = lazyregexp.MustCompile(`Consider (select: \{ [A-Za-z0-9_$, :]+ \}) to avoid`)
	prismaOperation = lazyregexp.MustCompile(`\bPrisma (create|update|delete|upsert)\(\)`)
)

// noteExample is an entry of code, then an optional note and language.
func noteExample(entry []string, language string) Example {
	example := Example{Language: language, Code: entry[0]}
	if len(entry) > 1 {
		example.Note = entry[1]
	}
	if len(entry) > 2 {
		example.Language = entry[2]
	}
	return example
}

// fill puts values into the {{name}} placeholders of a template.
func fill(template string, namesAndValues ...string) string {
	for index := 0; index+1 < len(namesAndValues); index += 2 {
		template = strings.ReplaceAll(template, "{{"+namesAndValues[index]+"}}", namesAndValues[index+1])
	}
	return template
}

func fileSystemExample(message string) []string {
	match := fsSyncMethod.FindStringSubmatch(message)
	if match == nil {
		return nil
	}
	method, templates := match[1], performanceTables().Templates.FileSystem
	switch method {
	case "readFile":
		return performanceTables().Examples["node-sync-fs-in-async"]
	case "exists":
		return templates.Exists
	case "glob":
		return templates.Glob
	case "mkdtempDisposable":
		return templates.MkdtempDisposable
	}
	if arguments, common := templates.CommonArguments[method]; common {
		assignment := ""
		if slices.Contains(templates.ResultMethods, method) {
			assignment = "const result = "
		}
		return []string{fill(templates.Common[0], "method", method, "assignment", assignment, "arguments", arguments), templates.Common[1]}
	}
	// Descriptor-based fs methods have callback equivalents even where fs/promises requires a FileHandle.
	return []string{fill(templates.Fallback[0], "method", method), templates.Fallback[1]}
}

func ormExample(ruleID, message string) []string {
	templates := performanceTables().Templates
	if ruleID == "orm-query-in-loop" {
		owner := "TypeORM"
		for _, name := range ormOwners() {
			if strings.HasPrefix(message, name) {
				owner = name
				break
			}
		}
		return []string{performanceTables().OrmBatchReads[owner], fill(templates.OrmQueryInLoop.Note, "owner", owner)}
	}
	switch {
	case strings.Contains(message, "Repository.countBy"):
		return templates.OrmCount["countBy"]
	case strings.Contains(message, "Repository.count"):
		return templates.OrmCount["count"]
	case strings.Contains(message, "Model.countDocuments"):
		return templates.OrmCount["countDocuments"]
	case strings.Contains(message, "Model.count()"):
		return templates.OrmCount["modelCount"]
	}
	return templates.OrmCount["default"]
}

func poolExample(message, language string) (Example, bool) {
	pool := performanceTables().Templates.Pool
	for _, client := range []string{"PrismaClient", "MongoClient", "createClient"} {
		if strings.Contains(message, client) {
			return Example{Language: language, Code: pool.Clients[client], Note: pool.Note}, true
		}
	}
	return Example{}, false
}

func specializedExample(ruleID, message, language string) (Example, bool) {
	templates := performanceTables().Templates
	example := Example{Language: language}
	switch ruleID {
	case "typeorm-existence-materialization":
		existence := templates.TypeormExistence
		example.Code = existence.Exists
		if strings.Contains(message, "Repository.existsBy()") {
			example.Code = existence.ExistsBy
		}
		example.Note = existence.Note
	case "typeorm-wide-projection":
		projection := templates.TypeormWideProjection
		selected, inline := projection.DefaultSelect, projection.Inline
		if match := wideSelect.FindStringSubmatch(message); match != nil {
			selected, inline = match[1], fill(projection.SelectedInline, "select", match[1])
		}
		example.Code = fill(projection.Code, "select", selected)
		example.Inline = inline
		example.Note = projection.Note
	case "typeorm-transaction-in-loop":
		transaction := templates.TypeormTransaction
		example.Before, example.Code, example.Review = transaction.Before, transaction.Code, transaction.Review
	case "node-sync-fs-in-async", "prisma-query-in-loop":
		var entry []string
		if ruleID == "node-sync-fs-in-async" {
			entry = fileSystemExample(message)
		} else if match := prismaOperation.FindStringSubmatch(message); match != nil {
			entry = performanceTables().PrismaWrites[match[1]]
		}
		if entry == nil {
			return example, false
		}
		written := noteExample(entry, language)
		written.Language = language
		return written, true
	case "numeric-sort-for-extreme":
		operator := "<"
		if strings.Contains(message, "maximum") {
			operator = ">"
		}
		example.Code = fill(templates.NumericSort.Code, "operator", operator)
		example.Note = templates.NumericSort.Note
	case "promise-combinator-serial-await":
		combinator := templates.PromiseCombinator
		method, note := "all", combinator.All
		if strings.Contains(message, "allSettled") {
			method, note = "allSettled", combinator.AllSettled
		}
		example.Code = fill(combinator.Code, "method", method)
		example.Note = note
	case "rebuild-lookup-in-loop":
		lookup := templates.RebuildLookup
		example.Code = lookup.Set
		if strings.Contains(message, "this Map") {
			example.Code = lookup.Map
		}
		example.Note = lookup.Note
	case "pool-created-per-request-or-item":
		return poolExample(message, language)
	default:
		return example, false
	}
	return example, true
}

func performanceExample(ruleID, languageID, message string) *Example {
	// The editor has only the message to distinguish dependent creates from batchable reads.
	if ruleID == "prisma-query-in-loop" && strings.HasPrefix(message, "This map can start many Prisma creates concurrently.") {
		return nil
	}
	performance := performanceTables()
	if example, known := performance.MongooseExamples[ruleID]; known && strings.Contains(message, ".index({") {
		return &example
	}
	if example, known := performance.Standalone[ruleID]; known {
		return &example
	}
	if entry, known := performance.Polyglot[ruleID]; known {
		if languageID != entry[0] {
			return nil
		}
		return &Example{Language: entry[0], Code: entry[1], Note: entry[2]}
	}
	if !slices.Contains(ScriptLanguages, languageID) {
		return nil
	}
	language := ScriptLanguage(languageID)
	if example, specialized := specializedExample(ruleID, message, language); specialized {
		return &example
	}
	var entry []string
	if ruleID == "orm-query-in-loop" || ruleID == "orm-count-materialization" {
		entry = ormExample(ruleID, message)
	} else {
		entry = performance.Examples[ruleID]
	}
	if entry == nil {
		return nil
	}
	example := noteExample(entry, language)
	if ruleID == "orm-query-in-loop" {
		example.Inline = performance.Templates.OrmQueryInLoop.Inline
	}
	return &example
}

func reliabilityExample(ruleID, languageID, message string) *Example {
	if example, known := reliabilityTables().Polyglot[ruleID]; known {
		if languageID != example.Language {
			return nil
		}
		return &example
	}
	example, known := reliabilityTables().Examples[ruleID]
	if !known {
		return performanceExample(ruleID, languageID, message)
	}
	if !slices.Contains(ScriptLanguages, languageID) {
		return nil
	}
	example.Language = ScriptLanguage(languageID)
	return &example
}

func securityExample(ruleID, languageID string) *Example {
	tables := securityTables()
	if example, known := tables.Polyglot[ruleID]; known && languageID == example.Language {
		return &example
	}
	entry, known := tables.Examples[ruleID]
	if !known || !slices.Contains(ScriptLanguages, languageID) {
		return nil
	}
	example := noteExample(entry, "")
	example.Language = ScriptLanguage(languageID)
	return &example
}

func accessibilityExample(ruleID, languageID string) *Example {
	entry, known := accessibilityTables()[ruleID]
	if !known {
		return nil
	}
	if languageID == "javascriptreact" || languageID == "typescriptreact" {
		return &Example{Language: ScriptLanguage(languageID), Before: entry.JSX.Before, Code: entry.JSX.Code, Note: entry.Note}
	}
	if !slices.Contains([]string{"html", "vue", "svelte", "angular", "angular-html"}, languageID) {
		return nil
	}
	return &Example{Language: "html", Before: entry.HTML.Before, Code: entry.HTML.Code, Note: entry.Note}
}

// MaintainabilityExample is the editor's example of a maintainability rule.
func MaintainabilityExample(ruleID, languageID, message string) *Example {
	tables := maintainabilityTables()
	if ruleID == "file-placement" {
		placement := tables.FilePlacement
		if match := placementPolicy.FindStringSubmatch(message); match != nil {
			code := fill(placement.Policy.Code, "directory", match[2], "suffix", match[1])
			return &Example{Language: "plaintext", Code: code, Note: placement.Policy.Note}
		}
		return &Example{Language: "plaintext", Code: placement.Fallback.Code, Note: placement.Fallback.Note}
	}
	language := languageID
	switch languageID {
	case "javascriptreact":
		language = "javascript"
	case "typescriptreact":
		language = "typescript"
	}
	// Only the guard example exists for other languages; a script language reads JavaScript's for it.
	lookup := language
	if ruleID == "deep-control-flow" && language == "typescript" {
		lookup = "javascript"
	}
	entry := tables.Editor[ruleID]
	code, known := entry.Code[lookup]
	if !known {
		return nil
	}
	return &Example{Language: language, Code: code, Note: entry.Note}
}

// SourceExample looks up every source checker but maintainability: reliability falls back to the performance ones.
func SourceExample(ruleID, languageID, message string) *Example {
	if example := reliabilityExample(ruleID, languageID, message); example != nil {
		return example
	}
	if example := securityExample(ruleID, languageID); example != nil {
		return example
	}
	return accessibilityExample(ruleID, languageID)
}
