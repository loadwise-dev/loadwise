package engine

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysismodule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Maintainability records a tree relative to the test sandbox, sometimes above the scanned project.
const maintBase = "/lw/maint"

// The TypeScript file system decodes UTF-16 automatically. Evidence checks need the bytes before decoding.
type maintFixtureFS struct {
	*scanFS
	files fstest.MapFS
}

func (fileSystem *maintFixtureFS) ReadFileBytes(name string) ([]byte, bool) {
	if file := fileSystem.files[name]; file != nil && file.Mode.IsRegular() {
		return file.Data, true
	}
	return fileSystem.scanFS.ReadFileBytes(name)
}

func maintPath(name string) string {
	if path.IsAbs(name) {
		return name
	}
	return path.Join(maintBase, name)
}

func replayMaint(golden *fixtureGolden, _ *fixtureLayout) ([]json.RawMessage, error) {
	for _, args := range []map[string]json.RawMessage{golden.Policy, golden.MaintConfig} {
		for key, raw := range args {
			args[key] = bytes.ReplaceAll(raw, []byte("<root>"), []byte(maintBase))
		}
	}
	files := make(fstest.MapFS, len(golden.Files))
	for name, text := range golden.Files {
		files[maintPath(name)] = &fstest.MapFile{Data: []byte(text)}
	}
	// Keep the original bytes where decoding the test file as UTF-8 would lose information.
	if raw := golden.MaintConfig["fileBytes"]; raw != nil {
		var originals map[string][]byte
		if err := json.Unmarshal(raw, &originals); err != nil {
			return nil, err
		}
		for name, contents := range originals {
			files[maintPath(name)] = &fstest.MapFile{Data: contents}
		}
	}
	if raw := golden.MaintConfig["emptyDirectories"]; raw != nil {
		var directories []string
		if err := json.Unmarshal(raw, &directories); err != nil {
			return nil, err
		}
		for _, directory := range directories {
			files[maintPath(directory)] = &fstest.MapFile{Mode: fs.ModeDir}
		}
	}
	if raw := golden.MaintConfig["links"]; raw != nil {
		var links []string
		if err := json.Unmarshal(raw, &links); err != nil {
			return nil, err
		}
		// Inventory skips links without reading the destination, which the exporter omits.
		const destination = "/lw/link-target"
		files[destination] = &fstest.MapFile{Mode: fs.ModeDir}
		for _, link := range links {
			files[maintPath(link)] = vfstest.Symlink(destination)
		}
	}
	fileSystem := &maintFixtureFS{scanFS: newScanFS(bundled.WrapFS(vfstest.FromMap(files, true))), files: files}
	root := maintPath(golden.Root)
	fileSystem.scan = &rule.Scan{FS: fileSystem, CurrentDirectory: root}
	switch golden.Entry {
	case "checkGraph", "checkPlacement", "checkDataAccess", "validateDataAccess", "analyzeArchitecture", "collectEdges":
		return replayMaintArchitecture(golden)
	case "createResolver", "listFiles", "createDuplicateIndex", "extractImplementations":
		return replayMaintHelpers(golden, fileSystem, root)
	case "scan", "scanChangedFiles":
		return replayMaintScan(golden, fileSystem, root)
	default:
		return replayMaintQuality(golden, fileSystem, root)
	}
}

func maintSource(golden *fixtureGolden) *ast.SourceFile {
	name := maintPath(golden.Target)
	return parseFixtureFile(golden, name, golden.Files[golden.Target])
}

func maintFindings(findings []*rule.Finding) ([]json.RawMessage, error) {
	result := make([]json.RawMessage, 0, len(findings))
	for _, finding := range findings {
		raw, err := finding.Object.MarshalJSON()
		if err != nil {
			return nil, err
		}
		result = append(result, bytes.ReplaceAll(raw, []byte(maintBase), []byte("<root>")))
	}
	return result, nil
}

func maintData(value any) ([]json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return []json.RawMessage{bytes.ReplaceAll(raw, []byte(maintBase), []byte("<root>"))}, nil
}

func maintCompilerOptions(raw json.RawMessage) (*core.CompilerOptions, error) {
	if raw == nil {
		return nil, nil
	}
	var options core.CompilerOptions
	if err := json.Unmarshal(raw, &options); err != nil {
		return nil, err
	}
	return &options, nil
}

func maintResolver(raw json.RawMessage) model.SpecifierResolver {
	if raw == nil {
		return nil
	}
	var callback struct {
		Calls []struct {
			Args   []json.RawMessage
			Result *string
		}
	}
	if json.Unmarshal(raw, &callback) != nil {
		return nil
	}
	type lookup struct{ specifier, file string }
	results := map[lookup]string{}
	for _, call := range callback.Calls {
		if len(call.Args) < 2 || call.Result == nil {
			continue
		}
		var specifier, file string
		if json.Unmarshal(call.Args[0], &specifier) == nil && json.Unmarshal(call.Args[1], &file) == nil {
			results[lookup{specifier, maintPath(strings.ReplaceAll(file, "\\", "/"))}] = *call.Result
		}
	}
	return func(specifier, file string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		value, ok := results[lookup{specifier, maintPath(strings.ReplaceAll(file, "\\", "/"))}]
		return value, ok
	}
}

func replayMaintQuality(golden *fixtureGolden, fileSystem vfs.FS, root string) ([]json.RawMessage, error) {
	var args struct {
		File, RelativePath        string
		Inventory, AllowedMethods []string
		IsGenerated               *bool
		Limits                    *model.AnalysisLimits
		Resolve                   struct {
			Project struct{ FileSet, DeclarationFiles []string } `json:"$resolver"`
		}
	}
	encoded, err := json.Marshal(golden.Policy)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(encoded, &args); err != nil {
		return nil, err
	}
	switch golden.Entry {
	case "checkTsconfigStrictness":
		return maintFindings(quality.CheckTsconfigStrictness(fileSystem, root, args.Inventory))
	case "analyzeSource":
		project := args.Resolve.Project
		resolver := maintinputs.CreateResolver(fileSystem, root, project.FileSet, project.DeclarationFiles, nil)
		var options model.AnalysisOptions
		if err = json.Unmarshal(golden.Policy["options"], &options); err != nil {
			return nil, err
		}
		text := golden.Files[golden.Target]
		_, source := analysismodule.AnalyzeSource(fileSystem, analysismodule.SourceInput{Root: root, File: args.File, Text: &text}, resolver, options)
		if source == nil {
			return maintFindings(nil)
		}
		return maintFindings(source.Findings)
	case "attachVerifiedPrivateTypes":
		return nil, unsupported("attachVerifiedPrivateTypes is a Node fix attachment")
	}
	options, err := maintCompilerOptions(golden.Policy["options"])
	if err != nil {
		return nil, err
	}
	source := maintSource(golden)
	switch golden.Entry {
	case "analyzeFunctions":
		var limits *architecturequalitydata.FunctionLimits
		if args.Limits != nil {
			limits = &architecturequalitydata.FunctionLimits{MaxDepth: args.Limits.MaxDepth, MaxComplexity: args.Limits.MaxComplexity}
		}
		return maintFindings(architecturequalitydata.AnalyzeFunctions(source, args.RelativePath, limits))
	case "checkSizeLimits":
		return maintFindings(quality.CheckSizeLimits(fileSystem, source, args.File, args.Limits, args.IsGenerated))
	case "checkTypeSafetyHygiene":
		return maintFindings(quality.CheckTypeSafetyHygiene(fileSystem, source, args.File))
	case "checkUnusedBindings":
		return maintFindings(rootunused.CheckUnusedBindings(source, args.File, options))
	case "checkStrayConsole":
		return maintFindings(quality.CheckStrayConsole(fileSystem, source, args.File, quality.ConsolePolicy{
			Options: options, AllowedMethods: args.AllowedMethods, ScanResolver: maintResolver(golden.Policy["scanResolver"]),
		}))
	case "checkModernSyntax":
		isolated := architecturequalitydata.IsolatedChecker(fileSystem, source)
		return maintFindings(architecturequalitydata.CheckModernSyntaxWith(fileSystem, isolated, source, args.File, maintResolver(golden.Policy["resolve"])))
	case "checkDeprecatedApis":
		return maintFindings(architecturequalitydata.CheckDeprecatedApis(source, args.File))
	default:
		return nil, unsupported("unknown maintainability entry %s", golden.Entry)
	}
}
