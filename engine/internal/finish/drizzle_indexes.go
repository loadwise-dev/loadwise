package finish

import (
	"fmt"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
)

type drizzlePair struct {
	root, signature string
}

// The sources and migrations are checked independently. Only mark a migration as secondary
// once the editable declaration survives the project's ignore rules and review decisions.
func (e *Env) linkDrizzleIndexes(findings []*jsv.Object, classify func(string, string) string) {
	e.explainInlineConstraints(findings)
	sources := map[drizzlePair]*jsv.Object{}
	migrations := map[drizzlePair]*jsv.Object{}
	for _, finding := range findings {
		if finding.Str("ruleId") != "index-redundant-prefix" || jsv.Truthy(finding.Get("contextualReason")) {
			continue
		}
		if signature, ok := finding.GetSymbol(schemadrizzle.IndexMigrationPlan); ok {
			pair := drizzlePair{e.FindProjectRoot(finding.Str("file")), JSString(signature)}
			if _, exists := migrations[pair]; exists {
				migrations[pair] = nil
			} else {
				migrations[pair] = finding
			}
			continue
		}
		pairs, _ := finding.GetSymbol(schemadrizzle.IndexSourcePlan)
		signatures, _ := pairs.([]any)
		if len(signatures) == 0 || classify(finding.Str("file"), finding.Str("ruleId")) != "" {
			continue
		}
		root := e.FindProjectRoot(finding.Str("file"))
		for _, signature := range signatures {
			pair := drizzlePair{root, JSString(signature)}
			if _, exists := sources[pair]; exists {
				sources[pair] = nil
			} else {
				sources[pair] = finding
			}
		}
	}
	generators := map[string]drizzleGenerator{}
	for pair, migration := range migrations {
		source := sources[pair]
		if source == nil || migration == nil || source.Str("level") != migration.Str("level") {
			continue
		}
		generator, read := generators[pair.root]
		if !read {
			generator = e.drizzleGenerator(e.Path.ToPosix(pair.root))
			generators[pair.root] = generator
		}
		dialect, _, _ := strings.Cut(pair.signature, " ")
		file := e.Path.ToPosix(e.Resolve(source.Str("file")))
		if generator.dialect != dialect || generator.out != path.Dir(e.Path.ToPosix(e.Resolve(migration.Str("file")))) || !generator.includes(file) {
			continue
		}
		location := fmt.Sprintf("%s:%s", source.Str("file"), JSString(source.Get("line")))
		migration.Set("contextualReason", "This journaled Drizzle migration repeats an index reported in "+location+".")
		migration.Set("suggestion", "Review the declaration in "+location+" and generate a new migration for any change.")
		source.Set("suggestion", "Review the Drizzle declaration and generate a new migration for any change.")
	}
}
