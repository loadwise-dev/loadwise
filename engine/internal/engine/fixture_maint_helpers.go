package engine

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func replayMaintHelpers(golden *fixtureGolden, fileSystem vfs.FS, root string) ([]json.RawMessage, error) {
	switch golden.Entry {
	case "createDuplicateIndex":
		return replayDuplicateIndex(golden, fileSystem)
	case "extractImplementations":
		return replayImplementations(golden, fileSystem)
	case "createResolver":
		return replayResolver(golden, fileSystem, root)
	case "listFiles":
		return replayListFiles(golden, fileSystem, root)
	default:
		return nil, unsupported("unknown maintainability helper %s", golden.Entry)
	}
}

// JSON strings are JavaScript string literals. The compiler scanner preserves lone
// UTF-16 surrogates, which encoding/json would collapse to the same replacement character.
type fixtureSourceText string

func (text *fixtureSourceText) UnmarshalJSON(raw []byte) error {
	lexer := scanner.NewScanner()
	lexer.SetText(string(raw))
	if lexer.Scan() != ast.KindStringLiteral {
		return unsupported("expected source text as a JSON string")
	}
	*text = fixtureSourceText(lexer.TokenValue())
	return nil
}

func replayDuplicateIndex(golden *fixtureGolden, fileSystem vfs.FS) ([]json.RawMessage, error) {
	var operations []struct {
		Method, FileName, RelativePath string
		Text                           fixtureSourceText
		Compiler                       map[string]json.RawMessage
	}
	if err := json.Unmarshal(golden.Policy["operations"], &operations); err != nil {
		return nil, err
	}
	index := analysis.CreateDuplicateIndexOn(fileSystem)
	var findings []*rule.Finding
	for _, operation := range operations {
		switch operation.Method {
		case "add":
			source := parseFixtureFile(&fixtureGolden{Compiler: operation.Compiler}, maintPath(operation.FileName), string(operation.Text))
			index.Add(source, operation.RelativePath)
		case "findings":
			findings = index.Findings()
		default:
			return nil, unsupported("duplicate index operation %s", operation.Method)
		}
	}
	return maintFindings(findings)
}

func replayImplementations(golden *fixtureGolden, fileSystem vfs.FS) ([]json.RawMessage, error) {
	var relative string
	var generated *bool
	var minimum *int
	for key, target := range map[string]any{"relativePath": &relative, "isGenerated": &generated, "minimumBodyNodes": &minimum} {
		if raw := golden.Policy[key]; raw != nil {
			if err := json.Unmarshal(raw, target); err != nil {
				return nil, err
			}
		}
	}
	extracted := analysis.ExtractImplementations(fileSystem, maintSource(golden), relative, generated, minimum)
	if extracted == nil {
		return maintData(nil)
	}
	implementations := make([]any, 0, len(extracted.Implementations))
	for _, item := range extracted.Implementations {
		implementations = append(implementations, rule.NewObject().Set("key", item.Key).Set("line", item.Line).Set("column", item.Column))
	}
	return maintData(rule.NewObject().Set("implementations", implementations).Set("documentsReference", extracted.DocumentsReference))
}

type helperSet struct {
	Values []string `json:"$set"`
}

func replayListFiles(golden *fixtureGolden, fileSystem vfs.FS, root string) ([]json.RawMessage, error) {
	var exclude []string
	var inventory recordedFunction
	var coverage *system.InventoryCoverage
	for key, target := range map[string]any{"exclude": &exclude, "gitEntries": &inventory, "coverage": &coverage} {
		if raw := golden.Policy[key]; raw != nil {
			if err := json.Unmarshal(raw, target); err != nil {
				return nil, err
			}
		}
	}
	entries := map[string]*model.GitEntries{}
	for _, call := range inventory.Calls {
		if len(call.Args) == 0 || call.Result == nil {
			continue
		}
		var directory string
		var result struct {
			Entries []string
			Links   helperSet
		}
		if err := json.Unmarshal(call.Args[0], &directory); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(call.Result, &result); err != nil {
			return nil, err
		}
		directory = strings.ReplaceAll(directory, "\\", "/")
		entries[directory] = &model.GitEntries{Entries: result.Entries, Links: jskit.NewSet(result.Links.Values...)}
	}
	source := func(directory string) *model.GitEntries { return entries[directory] }
	files, err := system.ListFilesWithoutGit(fileSystem, root, system.InventoryOptions{Exclude: exclude, GitEntries: source, Coverage: coverage})
	if err != nil {
		return nil, err
	}
	var after any
	if coverage != nil {
		after = map[string]bool{"skippedLink": coverage.SkippedLink}
	}
	return maintData(rule.NewObject().Set("value", files).Set("after", []any{after}))
}

type resolverInvocation struct {
	Method string
	Args   []json.RawMessage
}

func replayResolver(golden *fixtureGolden, fileSystem vfs.FS, root string) ([]json.RawMessage, error) {
	var files helperSet
	var invocations []resolverInvocation
	raw := golden.Policy["fileSet"]
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &files.Values); err != nil {
			return nil, err
		}
	} else if err := json.Unmarshal(raw, &files); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(golden.MaintConfig["calls"], &invocations); err != nil {
		return nil, err
	}
	resolver := maintinputs.CreateResolver(fileSystem, root, files.Values, nil, nil)
	calls := make([]any, 0, len(invocations))
	occurrences := map[string]int{}
	for _, invocation := range invocations {
		call, err := replayResolveCall(resolver, golden, invocation, occurrences)
		if err != nil {
			return nil, err
		}
		calls = append(calls, call)
	}
	return maintData(map[string]any{"calls": calls})
}

func replayResolveCall(resolver model.ModuleResolver, golden *fixtureGolden, invocation resolverInvocation, occurrences map[string]int) (call *rule.Object, err error) {
	call = rule.NewObject()
	var fileName string
	// The exporter records a thrown configuration error on the individual call.
	defer func() {
		if failure := recover(); failure != nil {
			diagnostic, ok := failure.(maintinputs.ConfigError)
			if !ok {
				panic(failure)
			}
			// The test uses the host path for the config and compiler paths in the diagnostic.
			if strings.Contains(fileName, "\\") && strings.HasPrefix(diagnostic.Filename, maintBase+"/") {
				diagnostic.Filename = maintBase + strings.ReplaceAll(strings.TrimPrefix(diagnostic.Filename, maintBase), "/", "\\")
			}
			call.Set("threw", diagnostic.Error())
		}
	}()
	args := invocation.Args
	if invocation.Method == "optionsFor" {
		if err := json.Unmarshal(args[0], &fileName); err != nil {
			return nil, err
		}
		call.Set("method", invocation.Method).Set("args", args)
		if options := resolver.OptionsFor(strings.ReplaceAll(fileName, "\\", "/")); options != nil {
			call.Set("result", recordedResolverOptions(options))
		}
		return call, nil
	}
	var specifier string
	if err := json.Unmarshal(args[0], &specifier); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(args[1], &fileName); err != nil {
		return nil, err
	}
	normalized := strings.ReplaceAll(fileName, "\\", "/")
	var usage *ast.Node
	if len(args) > 2 && string(args[2]) != "null" {
		key := normalized + "\x00" + specifier
		usage = resolverUsage(golden, normalized, specifier, occurrences[key])
		occurrences[key]++
	}
	var callback func(model.UnscannedLocation)
	call.Set("args", args)
	if len(args) > 3 {
		var observed recordedFunction
		if err := json.Unmarshal(args[3], &observed); err != nil {
			return nil, err
		}
		actual := []any{}
		callbackRecord := rule.NewObject().Set("$function", observed.Name).Set("calls", actual)
		call.Set("args", []any{args[0], args[1], args[2], callbackRecord})
		callback = func(location model.UnscannedLocation) {
			invocation := rule.NewObject().Set("args", []string{string(location)})
			if len(actual) < len(observed.Calls) && observed.Calls[len(actual)].Result != nil {
				invocation.Set("result", observed.Calls[len(actual)].Result)
			}
			actual = append(actual, invocation)
			callbackRecord.Set("calls", actual)
		}
	}
	if resolved, ok := resolver.Resolve(specifier, normalized, usage, callback); ok {
		call.Set("result", resolved)
	}
	return call, nil
}

// Repeated specifiers can select different export conditions in import and require expressions.
func resolverUsage(golden *fixtureGolden, fileName, specifier string, index int) *ast.Node {
	text := golden.Files[strings.TrimPrefix(fileName, maintBase+"/")]
	source := parseFixtureFile(golden, fileName, text)
	var selected *ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsStringLiteralLike(node) && node.Text() == specifier {
			selected = node
			if index == 0 {
				return true
			}
			index--
		}
		return node.ForEachChild(visit)
	}
	source.ForEachChild(visit)
	return selected
}

// Serialize the public resolver options in TypeScript's order, omitting unset flags.
func recordedResolverOptions(options *core.CompilerOptions) *rule.Object {
	result := rule.NewObject()
	if options.Module != 0 {
		result.Set("module", options.Module)
	}
	if options.ModuleResolution != 0 {
		result.Set("moduleResolution", options.ModuleResolution)
	}
	if baseURL := options.BaseUrl; baseURL != "" {
		result.Set("baseUrl", baseURL)
	}
	if options.Paths != nil {
		paths := rule.NewObject()
		for key, targets := range options.Paths.Entries() {
			paths.Set(key, targets)
		}
		result.Set("paths", paths)
	}
	if options.PathsBasePath != "" {
		result.Set("pathsBasePath", options.PathsBasePath)
	}
	setFlag := func(key string, flag core.Tristate) {
		if !flag.IsUnknown() {
			result.Set(key, flag.IsTrue())
		}
	}
	setFlag("allowJs", options.AllowJs)
	if options.MaxNodeModuleJsDepth != nil {
		result.Set("maxNodeModuleJsDepth", *options.MaxNodeModuleJsDepth)
	}
	setFlag("allowSyntheticDefaultImports", options.AllowSyntheticDefaultImports)
	setFlag("skipLibCheck", options.SkipLibCheck)
	setFlag("noEmit", options.NoEmit)
	setFlag("verbatimModuleSyntax", options.VerbatimModuleSyntax)
	if options.ConfigFilePath != "" {
		result.Set("configFilePath", options.ConfigFilePath)
	}
	return result
}
