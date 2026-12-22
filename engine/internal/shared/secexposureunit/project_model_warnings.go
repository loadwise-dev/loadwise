// Port of lib/security/project-model-warnings.ts.
// Warns about `security.models` declarations that cannot do anything in the scan: a module or export
// that does not exist in the project, or (on a full scan) a declaration no code uses. Each program
// reports what it saw and the warnings are written once, when the process exits, so a declaration
// that only one program of a monorepo uses is not reported for the others.
package secexposureunit

import (
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// DeclarationState is what the scan learned about one security.models declaration.
type DeclarationState struct {
	Label string
	// Resolved is true when the module and export exist in at least one scanned program.
	Resolved bool
	// Used is true when some code in a scanned program uses the declared function.
	Used bool
	// CompleteScan is true when at least one program was scanned in full, so an unused declaration is worth a warning.
	CompleteScan bool
}

var sourceExtension = jsre.MustCompile(`(?:\.d)?\.[cm]?[jt]sx?$`, "")
var trailingIndex = jsre.MustCompile(`\/index$`, "")

// recordedUsage is `declarationsByRoot` of project-model-warnings.ts: one table for the whole process, which the
// exported functions below share. The signatures of the exported functions carry no scan, so the table cannot be a
// rule.Key.
// TODO(F-scan-program): per-scan state once RecordModelUsage, TakeModelUsage, AddModelUsage and FlushModelWarnings
// receive the scan; programs run on parallel goroutines, so the table is guarded by its mutex.
var recordedUsage = struct {
	sync.Mutex
	byRoot *jskit.Map[string, *jskit.Map[string, *DeclarationState]]
}{byRoot: jskit.NewMap[string, *jskit.Map[string, *DeclarationState]]()}

// `./src/urls`, `./src/urls.ts` and `./src/urls/index.ts` name the same module.
func moduleKey(fileName string) string {
	key := system.NormalizeSlashes(tspath.GetNormalizedAbsolutePath(fileName, ""))
	key = sourceExtension.Replace(key, func(*jsre.Match) string { return "" })
	key = trailingIndex.Replace(key, func(*jsre.Match) string { return "" })
	if runtime.GOOS == "windows" {
		return jskit.ToLowerCase(key)
	}
	return key
}

func isDeclarationName(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return parent != nil && parent.Name() == node && !ast.IsPropertyAccessExpression(parent)
}

func isModuleSyntax(node *ast.Node) bool {
	return ast.IsImportDeclaration(node) ||
		ast.IsExportDeclaration(node) ||
		ast.IsImportEqualsDeclaration(node) ||
		ast.IsImportTypeNode(node)
}

func usedConfigPaths(program *compiler.Program, models coreproject.ProjectModels) map[string]bool {
	used := map[string]bool{}
	var groups []authcryptoplaintext.ModelGroup
	for _, group := range authcryptoplaintext.ModelGroups() {
		if models.Has(group) {
			groups = append(groups, group)
		}
	}
	for _, source := range coreproject.ProjectSources(program) {
		var needles []string
		for _, group := range groups {
			needles = append(needles, models.Needles(group)...)
		}
		text := source.Text()
		mentioned := false
		for _, needle := range needles {
			if strings.Contains(text, needle) {
				mentioned = true
				break
			}
		}
		if !mentioned {
			continue
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if isModuleSyntax(node) {
				return
			}
			if (ast.IsIdentifier(node) && !isDeclarationName(node)) || ast.IsPropertyAccessExpression(node) {
				for _, group := range groups {
					for _, declared := range models.DeclaredAt(node, group) {
						used[declared.ConfigPath] = true
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(source.AsNode())
	}
	return used
}

// A package is resolved by the imports that name it, so only a project path can be missing here.
func resolvesInProject(module string, exported string, root string, sources []*ast.SourceFile) bool {
	if !authcryptoplaintext.IsProjectPath(module) {
		return true
	}
	key := moduleKey(tspath.GetNormalizedAbsolutePath(module, root))
	var file *ast.SourceFile
	for _, source := range sources {
		if moduleKey(source.FileName()) == key {
			file = source
			break
		}
	}
	if file == nil {
		return false
	}
	if exported == "default" {
		return true
	}
	return jsre.MustCompile(`\b`+strings.ReplaceAll(exported, "$", `\$`)+`\b`, "").Test(file.Text())
}

// labelOf's method is "" when undefined.
func labelOf(group authcryptoplaintext.ModelGroup, index int, module string, exported string, method string) string {
	suffix := ""
	if method != "" {
		suffix = "." + method
	}
	return "security.models." + string(group) + "[" + strconv.Itoa(index) + "] (" + module + "#" + exported + suffix + ")"
}

// declarationsOf is `declared[group] ?? []`.
func declarationsOf(declared *model.SecurityModels, group authcryptoplaintext.ModelGroup) []model.SinkModelTarget {
	var targets []model.SinkModelTarget
	switch group {
	case authcryptoplaintext.ModelGroupSanitizers:
		for _, sanitizer := range declared.Sanitizers {
			targets = append(targets, sanitizer.SinkModelTarget)
		}
	case authcryptoplaintext.ModelGroupValidators:
		for _, validator := range declared.Validators {
			targets = append(targets, validator.SinkModelTarget)
		}
	case authcryptoplaintext.ModelGroupRateLimiters:
		targets = declared.RateLimiters
	case authcryptoplaintext.ModelGroupCsrfProtections:
		targets = declared.CsrfProtections
	case authcryptoplaintext.ModelGroupAuthChecks:
		targets = declared.AuthChecks
	}
	return targets
}

// ModelUsageScan is the `scan` parameter of recordModelUsage.
type ModelUsageScan struct {
	Root         string
	CompleteScan bool
}

// RecordModelUsage records what `program` shows about each declaration; call once per program.
func RecordModelUsage(program *compiler.Program, models *coreproject.ProjectModels, declared *model.SecurityModels, scan ModelUsageScan) {
	recordedUsage.Lock()
	defer recordedUsage.Unlock()
	states, known := recordedUsage.byRoot.Get(scan.Root)
	if !known {
		states = jskit.NewMap[string, *DeclarationState]()
	}
	recordedUsage.byRoot.Set(scan.Root, states)
	sources := coreproject.ProjectSources(program)
	// Walking every file is only worth it when an unused declaration would be reported.
	used := map[string]bool{}
	if scan.CompleteScan {
		used = usedConfigPaths(program, *models)
	}
	for _, group := range authcryptoplaintext.ModelGroups() {
		for index, target := range declarationsOf(declared, group) {
			configPath := "security.models." + string(group) + "[" + strconv.Itoa(index) + "]"
			state, found := states.Get(configPath)
			if !found {
				state = &DeclarationState{Label: labelOf(group, index, target.Module, target.Export, target.Method)}
			}
			isUsed := used[configPath]
			state.Used = state.Used || isUsed
			state.Resolved = state.Resolved || isUsed || resolvesInProject(target.Module, target.Export, scan.Root, sources)
			state.CompleteScan = state.CompleteScan || scan.CompleteScan
			states.Set(configPath, state)
		}
	}
	// registerFlush: Node writes the warnings when the process exits; the Go engine has no exit hook of its own.
}

// ModelUsageDeclaration is one [configPath, state] pair of a ModelUsage root.
type ModelUsageDeclaration struct {
	ConfigPath string
	State      DeclarationState
}

// ModelUsageRoot is one [root, states] pair of a ModelUsage, the states in recording order.
type ModelUsageRoot struct {
	Root         string
	Declarations []ModelUsageDeclaration
}

// ModelUsage is what one thread recorded, in recording order.
type ModelUsage []ModelUsageRoot

// TakeModelUsage is what this thread recorded since the last call, in recording order, which it then forgets.
func TakeModelUsage() ModelUsage {
	recordedUsage.Lock()
	defer recordedUsage.Unlock()
	usage := ModelUsage{}
	recordedUsage.byRoot.Each(func(root string, states *jskit.Map[string, *DeclarationState]) {
		declarations := []ModelUsageDeclaration{}
		states.Each(func(configPath string, state *DeclarationState) {
			declarations = append(declarations, ModelUsageDeclaration{ConfigPath: configPath, State: *state})
		})
		usage = append(usage, ModelUsageRoot{Root: root, Declarations: declarations})
	})
	recordedUsage.byRoot = jskit.NewMap[string, *jskit.Map[string, *DeclarationState]]()
	return usage
}

// TakeModelUsageJSON is TakeModelUsage as the `modelUsage` of a program outcome: one `[root, [[configPath, state]]]`
// entry per root, the state keys in the order of the TS object literal.
func TakeModelUsageJSON() []json.RawMessage {
	type state struct {
		Label        string `json:"label"`
		Resolved     bool   `json:"resolved"`
		Used         bool   `json:"used"`
		CompleteScan bool   `json:"completeScan"`
	}
	entries := []json.RawMessage{}
	for _, root := range TakeModelUsage() {
		declarations := make([][2]any, len(root.Declarations))
		for index, declaration := range root.Declarations {
			recorded := declaration.State
			declarations[index] = [2]any{declaration.ConfigPath, state{recorded.Label, recorded.Resolved, recorded.Used, recorded.CompleteScan}}
		}
		encoded, _ := json.Marshal([2]any{root.Root, declarations})
		entries = append(entries, encoded)
	}
	return entries
}

// AddModelUsage adds what another thread recorded, as if this thread had scanned its programs.
func AddModelUsage(usage ModelUsage) {
	recordedUsage.Lock()
	defer recordedUsage.Unlock()
	for _, recorded := range usage {
		states, known := recordedUsage.byRoot.Get(recorded.Root)
		if !known {
			states = jskit.NewMap[string, *DeclarationState]()
		}
		recordedUsage.byRoot.Set(recorded.Root, states)
		for _, declaration := range recorded.Declarations {
			other := declaration.State
			state, found := states.Get(declaration.ConfigPath)
			if !found {
				state = &DeclarationState{Label: other.Label}
			}
			state.Used = state.Used || other.Used
			state.Resolved = state.Resolved || other.Resolved
			state.CompleteScan = state.CompleteScan || other.CompleteScan
			states.Set(declaration.ConfigPath, state)
		}
	}
	// registerFlush: see RecordModelUsage.
}

// FlushModelWarnings writes one warning per declaration that matched nothing, then forgets what it recorded. A nil
// write is the TS default, console.error.
func FlushModelWarnings(write func(line string)) {
	if write == nil {
		write = observed.Stderr
	}
	recordedUsage.Lock()
	defer recordedUsage.Unlock()
	recordedUsage.byRoot.Each(func(_ string, states *jskit.Map[string, *DeclarationState]) {
		states.Each(func(_ string, state *DeclarationState) {
			if !state.Resolved || (state.CompleteScan && !state.Used) {
				write(state.Label + " matched nothing in this scan; check the module path and export name.")
			}
		})
	})
	recordedUsage.byRoot = jskit.NewMap[string, *jskit.Map[string, *DeclarationState]]()
}
