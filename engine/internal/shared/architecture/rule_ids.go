// Port of lib/maintainability/rule-ids.ts.
package architecture

import (
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// Namespace stands for the TS module's exports (`*`): KnownRules, ImpactByRule, DescriptionByRule, CrossFileRules and
// PartiallyCheckedRules below. Go has no package-level immutable maps, so each is a function.
const Namespace = "lib/maintainability/rule-ids"

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
// KnownRules is the TS knownRules Set, in insertion order.
func KnownRules() []string {
	return []string{
		"arguments-object",
		"data-access-boundary",
		"deep-control-flow",
		"dependency-cycle",
		"deprecated-node-api",
		"double-type-assertion",
		"duplicate-implementation",
		"explicit-any",
		"file-placement",
		"focused-test-committed",
		"folder-boundary",
		"high-branch-complexity",
		"large-class",
		"large-module",
		"long-parameter-list",
		"node-callback-api",
		"python-interactive-debugger",
		"query-mutates-state",
		"redundant-promise-wrapper",
		"stray-console",
		"then-chain-in-async",
		"ts-suppression-without-reason",
		"tsconfig-strict-disabled",
		"unreferenced-file",
		"unsafe-wide-type",
		"unused-dependency",
		"unused-export",
		"unused-import",
		"unused-local-function",
		"unused-local-variable",
		"var-declaration",
	}
}

// Impact levels (see lib/shared/reporting/impact-levels.ts) for every rule id a maintainability finding can
// carry. README
// criteria: high is a cycle that changes load-time behaviour, medium significant maintainability
// debt, low readability.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func ImpactByRule() map[string]model.ImpactLevel {
	return map[string]model.ImpactLevel{
		"arguments-object":              model.ImpactLevelLow,
		"data-access-boundary":          model.ImpactLevelMedium,
		"deep-control-flow":             model.ImpactLevelLow,
		"dependency-cycle":              model.ImpactLevelHigh,
		"deprecated-node-api":           model.ImpactLevelMedium,
		"double-type-assertion":         model.ImpactLevelLow,
		"duplicate-implementation":      model.ImpactLevelMedium,
		"explicit-any":                  model.ImpactLevelLow,
		"file-placement":                model.ImpactLevelLow,
		"focused-test-committed":        model.ImpactLevelMedium,
		"folder-boundary":               model.ImpactLevelMedium,
		"high-branch-complexity":        model.ImpactLevelMedium,
		"large-class":                   model.ImpactLevelLow,
		"large-module":                  model.ImpactLevelLow,
		"long-parameter-list":           model.ImpactLevelLow,
		"node-callback-api":             model.ImpactLevelLow,
		"python-interactive-debugger":   model.ImpactLevelMedium,
		"query-mutates-state":           model.ImpactLevelMedium,
		"redundant-promise-wrapper":     model.ImpactLevelLow,
		"stray-console":                 model.ImpactLevelLow,
		"syntax-error":                  model.ImpactLevelMedium,
		"then-chain-in-async":           model.ImpactLevelLow,
		"ts-suppression-without-reason": model.ImpactLevelLow,
		"tsconfig-strict-disabled":      model.ImpactLevelMedium,
		"unreferenced-file":             model.ImpactLevelLow,
		"unsafe-wide-type":              model.ImpactLevelLow,
		"unused-dependency":             model.ImpactLevelLow,
		"unused-export":                 model.ImpactLevelLow,
		"unused-import":                 model.ImpactLevelLow,
		"unused-local-function":         model.ImpactLevelLow,
		"unused-local-variable":         model.ImpactLevelLow,
		"var-declaration":               model.ImpactLevelLow,
	}
}

// One-line summaries of every rule above, used where a rule needs a fixed name (SARIF
// shortDescription) rather than the per-site finding message. The README row for each rule has the
// full evidence.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func DescriptionByRule() map[string]string {
	return map[string]string{
		"arguments-object":              "A function reads the arguments object instead of declaring a rest parameter.",
		"data-access-boundary":          "A file outside the approved paths imports a configured database driver or ORM.",
		"deep-control-flow":             "Control structures are nested four levels deep.",
		"dependency-cycle":              "An eager chain of internal imports leads back to the module it started from.",
		"deprecated-node-api":           "A deprecated Node.js API is used: new Buffer(), url.parse() or fs.exists().",
		"double-type-assertion":         "A value is cast through unknown or any to a second type, bypassing the type checker.",
		"duplicate-implementation":      "Substantial functions share the same implementation.",
		"explicit-any":                  "An explicit any type turns off type checking for a value.",
		"file-placement":                "A file with a configured suffix sits outside its allowed folders.",
		"focused-test-committed":        "A committed .only, only: true, fit or fdescribe can make the test runner skip other tests.",
		"folder-boundary":               "An import crosses a folder boundary the team declared.",
		"high-branch-complexity":        "A function scores at least 15 by default or exceeds the configured maxComplexity limit.",
		"large-class":                   "A class has more methods, accessors, constructors or function-valued fields than the configured limit.",
		"large-module":                  "A file has more lines of code than the configured limit.",
		"long-parameter-list":           "A function takes more positional parameters than the configured limit.",
		"node-callback-api":             "A Node.js fs, dns, crypto or zlib API is called with a callback instead of its promise form.",
		"python-interactive-debugger":   "A Python call enters an interactive debugger in production source.",
		"query-mutates-state":           "A method marked @maintainabilityQuery writes through this.",
		"redundant-promise-wrapper":     "A new Promise only forwards another promise to resolve and reject.",
		"stray-console":                 "A console call in production code bypasses the logger, so its output has no level or structure.",
		"syntax-error":                  "A native parser could not read the file, so it is skipped and listed and the scan exits 2.",
		"then-chain-in-async":           "An async function awaits or returns a .then() chain instead of using await.",
		"ts-suppression-without-reason": "A @ts-ignore, @ts-expect-error or @ts-nocheck directive has no explanation.",
		"tsconfig-strict-disabled":      "A tsconfig turns off strict type checking.",
		"unreferenced-file":             "A source file that nothing imports and that is not an entry point.",
		"unsafe-wide-type":              "A Function, Object or {} type accepts almost any value, so the compiler checks little.",
		"unused-dependency":             "An installed runtime dependency has no references in a private project.",
		"unused-export":                 "An export that no scanned file imports.",
		"unused-import":                 "An imported name is never used in the file.",
		"unused-local-function":         "A private function declaration has no references.",
		"unused-local-variable":         "A local variable is assigned but never read.",
		"var-declaration":               "A var declaration in a module or TypeScript file, where let or const would be block-scoped.",
	}
}

// Results depend on imports, exports, or bodies from the whole project.
func CrossFileRules() []string {
	return []string{"duplicate-implementation", "unreferenced-file", "unused-dependency", "unused-export"}
}

func PartiallyCheckedRules() []string {
	return []string{"dependency-cycle"}
}
