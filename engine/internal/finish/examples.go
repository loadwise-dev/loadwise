package finish

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

var scriptLanguages = []string{"javascript", "javascriptreact", "typescript", "typescriptreact"}

var (
	fileSystemMethod = regexp.MustCompile(`\bfs\.([a-zA-Z]+)Sync\b`)
	prismaOperation  = regexp.MustCompile(`\bPrisma (create|update|delete|upsert)\(\)`)
	wideProjection   = regexp.MustCompile(`Consider (select: \{ [\w$, :]+ \}) to avoid`)
	// knownFileSystemMethods are the fs methods with an example of their own; any other gets the promisify example.
	knownFileSystemMethods = []string{"readFile", "exists", "writeFile", "appendFile", "copyFile", "mkdir", "readdir", "rename", "stat", "unlink", "glob", "mkdtempDisposable"}
)

// messageBranch picks which recorded variant of a message-dependent performance example the message selects, and the
// text spliced into it. An empty branch means the message selects none, so the rule's message-independent example
// applies.
func messageBranch(ruleID, message string, examples *data.Examples) (branch, splice string) {
	switch ruleID {
	case "typeorm-existence-materialization":
		if strings.Contains(message, "Repository.existsBy()") {
			return "existsBy", ""
		}
		return "exists", ""
	case "typeorm-wide-projection":
		if match := wideProjection.FindStringSubmatch(message); match != nil {
			return "select", match[1]
		}
		return "default", ""
	case "numeric-sort-for-extreme":
		if strings.Contains(message, "maximum") {
			return "maximum", ""
		}
		return "minimum", ""
	case "promise-combinator-serial-await":
		if strings.Contains(message, "allSettled") {
			return "allSettled", ""
		}
		return "all", ""
	case "rebuild-lookup-in-loop":
		if strings.Contains(message, "this Map") {
			return "map", ""
		}
		return "set", ""
	case "pool-created-per-request-or-item":
		for _, client := range []string{"PrismaClient", "MongoClient", "createClient"} {
			if strings.Contains(message, client) {
				return client, ""
			}
		}
	case "prisma-query-in-loop":
		if match := prismaOperation.FindStringSubmatch(message); match != nil {
			return match[1], ""
		}
	case "node-sync-fs-in-async":
		if match := fileSystemMethod.FindStringSubmatch(message); match != nil {
			if slices.Contains(knownFileSystemMethods, match[1]) {
				return match[1], ""
			}
			return examples.MethodPlaceholder, match[1]
		}
	case "orm-query-in-loop":
		for _, owner := range examples.OrmOwners {
			if strings.HasPrefix(message, owner) {
				return owner, ""
			}
		}
		return "TypeORM", ""
	case "orm-count-materialization":
		switch {
		case strings.Contains(message, "Repository.countBy"):
			return "countBy", ""
		case strings.Contains(message, "Repository.count"):
			return "count", ""
		case strings.Contains(message, "Model.countDocuments"):
			return "countDocuments", ""
		case strings.Contains(message, "Model.count()"):
			return "modelCount", ""
		}
		return "default", ""
	}
	return "", ""
}

// messageExample is the example of the branch of the rule that the message names, with its placeholder filled in.
func messageExample(ruleID, languageID, message string, examples *data.Examples) (data.Example, bool) {
	branch, splice := messageBranch(ruleID, message, examples)
	if branch == "" {
		return data.Example{}, false
	}
	index, ok := examples.MessageExamples[languageID+"|"+ruleID+"|"+branch]
	if !ok {
		return data.Example{}, false
	}
	example := examples.Distinct[index]
	if branch == examples.MethodPlaceholder {
		example.Code = strings.ReplaceAll(example.Code, examples.MethodPlaceholder, splice)
	} else if branch == "select" {
		example.Code = strings.ReplaceAll(example.Code, examples.SelectPlaceholder, splice)
	}
	return example, true
}

// ExampleFor is the lookup attachExample makes: reliability-examples exampleFor (which falls back to the performance
// examples) ?? security ?? accessibility, for an editor language id.
func ExampleFor(ruleID, languageID, message string) (data.Example, bool) {
	examples := &data.Get().Examples
	if !slices.Contains(examples.ReliabilityRules, ruleID) {
		if mongoose, ok := examples.MongooseIndexExamples[ruleID]; ok && strings.Contains(message, ".index({") {
			return mongoose, true
		}
		if slices.Contains(scriptLanguages, languageID) {
			if example, ok := messageExample(ruleID, languageID, message, examples); ok {
				return example, true
			}
		}
	}
	index, ok := examples.Resolved[languageID+"|"+ruleID]
	if !ok {
		return data.Example{}, false
	}
	return examples.Distinct[index], true
}

// AttachExample is performance/cli/finding-text attachExample: a finding in a file of a known language gets the
// rule's generic example, unless it already has one.
func (e *Env) AttachExample(finding *jsv.Object) {
	if jsv.Truthy(finding.Get("example")) {
		return
	}
	file, ok := finding.Get("file").(string)
	if !ok {
		return
	}
	extension := strings.ToLower(strings.TrimPrefix(e.Path.Extname(file), "."))
	languageID, known := data.Get().Examples.ExampleLanguages[extension]
	if !known || languageID == "" {
		return
	}
	message, _ := finding.Get("message").(string)
	example, found := ExampleFor(finding.Str("ruleId"), languageID, message)
	if !found {
		return
	}
	attached := jsv.NewObject()
	attached.Set("language", example.Language)
	attached.Set("code", example.Code)
	note := example.Note
	if note == nil {
		note = example.Review
	}
	if note != nil && *note != "" {
		attached.Set("note", *note)
	}
	finding.Set("example", attached)
}
