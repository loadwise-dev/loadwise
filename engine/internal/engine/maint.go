package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysismodule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes/flowskips"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func init() {
	RegisterScanKind(ScanKind{Name: "maint", UsesGit: true, Handler: runMaint})
}

// ReadRegularUTF8 lets maintainability workers reuse the immutable compiler text and the stat of the same handle.
func (files *kindFS) ReadRegularUTF8(filename string) (string, bool) {
	content := files.content(filename)
	if content.info == nil || !content.info.Mode().IsRegular() || !content.unchangedUTF8() {
		return "", false
	}
	return content.text, true
}

// maintPayload is a MaintRequest whose polyglot analysis may still be running in this process.
type maintPayload struct {
	protocol.MaintRequest
	// PolyglotToken names an analysis given to Session.HoldPolyglot; Polyglot is then ignored.
	PolyglotToken string
}

// heldPolyglot blocks until the analysis is done and returns its JSON; false when it failed.
type heldPolyglot func() (json.RawMessage, bool)

// HoldPolyglot lets the maint scan whose payload names token start before its polyglot analysis is done.
func (s *Session) HoldPolyglot(token string, await func() (json.RawMessage, bool)) {
	s.parses.held.Store(token, heldPolyglot(await))
}

// takePolyglot is the scan's wait for the analysis held under token.
func takePolyglot(parses *sharedParses, token string) (func() (model.PolyglotAnalysis, error), error) {
	if parses != nil {
		if held, found := parses.held.LoadAndDelete(token); found {
			return func() (model.PolyglotAnalysis, error) {
				raw, ok := held.(heldPolyglot)()
				if !ok {
					// The holder reports its own failure instead of this scan's reply.
					return model.PolyglotAnalysis{}, errors.New("the polyglot analysis failed")
				}
				var analysis protocol.MaintRequest
				if err := json.Unmarshal(raw, &analysis.Polyglot); err != nil {
					return model.PolyglotAnalysis{}, err
				}
				return polyglotAnalysis(&analysis)
			}, nil
		}
	}
	return nil, fmt.Errorf("no polyglot analysis is held for %q", token)
}

func polyglotAnalysis(request *protocol.MaintRequest) (model.PolyglotAnalysis, error) {
	analysis := model.PolyglotAnalysis{Unparsable: request.Polyglot.Unparsable}
	for _, raw := range request.Polyglot.Findings {
		finding, err := polyglotFinding(raw)
		if err != nil {
			return model.PolyglotAnalysis{}, err
		}
		analysis.Findings = append(analysis.Findings, finding)
	}
	return analysis, nil
}

func runMaint(run *KindRun, payload json.RawMessage) (any, error) {
	var decoded maintPayload
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, err
	}
	request := decoded.MaintRequest
	var await func() (model.PolyglotAnalysis, error)
	if decoded.PolyglotToken != "" {
		var err error
		if await, err = takePolyglot(run.parses, decoded.PolyglotToken); err != nil {
			return nil, err
		}
	}
	// The maintainability kind reads through its note-collecting FS. Use that same
	// identity for its program-local path probes throughout this scan.
	run.Program.FS = run.FS
	files, _ := run.FS.(*kindFS)
	preview := files != nil && canPreviewIdentifiers(&request)
	if preview {
		request.Options.IndexIdentifiers = false
	}
	result, err := scanMaintHeld(run.Program, request, run.parses, await)
	if diagnostic, ok := err.(maintinputs.ConfigError); ok {
		diagnostic.Filename = filepath.FromSlash(diagnostic.Filename)
		return nil, diagnostic
	}
	if err != nil {
		return nil, err
	}
	reply := maintReply(result)
	if preview && len(result.SkippedFiles) == 0 {
		if witnesses := identifierWitnesses(files, &request, result.Findings); witnesses != nil {
			reply.Set("identifierWitnesses", witnesses)
		}
	}
	return reply, nil
}

func maintPolicy(input protocol.MaintPolicy) model.MaintainabilityPolicy {
	policy := model.MaintainabilityPolicy{
		Exclude: input.Exclude, Boundaries: input.Boundaries, Placement: input.Placement,
		DeclarativeRules: input.DeclarativeRules, Limits: input.Limits.SizeLimits,
	}
	if access := input.DataAccess; access != nil {
		policy.DataAccess = &model.DataAccessPolicy{
			Modules: jskit.NewSet(access.Modules...), LocalPaths: access.LocalPaths,
			AllowedPaths: access.AllowedPaths, TypescriptExecution: access.TypescriptExecution,
		}
	}
	// Programmatic callers can supply analysis thresholds directly on limits.
	policy.LimitsFor = func(file string) model.AnalysisLimits {
		if limits, ok := input.LimitsFor[file]; ok {
			return limits
		}
		return input.Limits
	}
	if input.Ignored != nil {
		policy.IsIgnored = func(file string, subtree bool) bool {
			if subtree {
				return input.IgnoredSubtrees[file]
			}
			return input.Ignored[file]
		}
	}
	return policy
}

// Keep the original property order and nested JSON of the Node findings. Only the
// location and rule keys are inspected while attaching contextual reasons.
func polyglotFinding(raw json.RawMessage) (*rule.Finding, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("invalid polyglot finding")
	}
	finding := rule.EmptyFinding()
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		name := key.(string)
		// Keep optional nulls and unknown values exactly as supplied.
		finding.Set(name, value)
		if string(value) == "null" {
			continue
		}
		switch name {
		case "file", "ruleId", "contextualReason":
			var text string
			if json.Unmarshal(value, &text) == nil {
				finding.Set(name, text)
			}
		case "related":
			var locations []json.RawMessage
			if err := json.Unmarshal(value, &locations); err != nil {
				return nil, err
			}
			related := make([]*rule.Finding, len(locations))
			for index, location := range locations {
				entry, err := polyglotFinding(location)
				if err != nil {
					return nil, err
				}
				related[index] = entry
			}
			finding.Set(name, related)
		case "line", "column":
			var position float64
			if json.Unmarshal(value, &position) == nil && float64(int(position)) == position {
				finding.Set(name, int(position))
			}
		}
	}
	return finding, nil
}

func (fileSystem *scanFS) UncachedFS() vfs.FS {
	direct := fileSystem.FS
	if fileSystem.onDisk {
		// The exercise stability check needs fresh metadata and listings, even below scanFS.
		direct = bundled.WrapFS(observed.FS())
	}
	if fileSystem.watch != nil {
		return &observedFS{FS: direct, watch: fileSystem.watch}
	}
	return direct
}

func scanMaint(program *rule.Program, request protocol.MaintRequest) (model.SourceScan, error) {
	return scanMaintWithPolicyAndParses(program, request, maintPolicy(request.Policy), nil, nil)
}

func scanMaintHeld(program *rule.Program, request protocol.MaintRequest, parses *sharedParses, await func() (model.PolyglotAnalysis, error)) (model.SourceScan, error) {
	return scanMaintWithPolicyAndParses(program, request, maintPolicy(request.Policy), parses, await)
}

func scanMaintWithPolicy(program *rule.Program, request protocol.MaintRequest, policy model.MaintainabilityPolicy) (result model.SourceScan, err error) {
	return scanMaintWithPolicyAndParses(program, request, policy, nil, nil)
}

func scanMaintWithPolicyAndParses(program *rule.Program, request protocol.MaintRequest, policy model.MaintainabilityPolicy, parses *sharedParses, await func() (model.PolyglotAnalysis, error)) (result model.SourceScan, err error) {
	// The JS scan throws for input errors. Only internal faults should reach the engine's panic reporter.
	defer func() {
		switch failure := recover().(type) {
		case nil:
		case maintinputs.ConfigError:
			err = failure
		case analysismodule.UnreadableSource:
			err = failure
		default:
			panic(failure)
		}
	}()
	fileSystem := program.Scan.FS
	environment := &flowskips.Environment{FS: fileSystem, CurrentDirectory: program.Scan.CurrentDirectory}
	skipped := &coveragenotes.SkippedFiles{}
	broken := &brokenConfigs{program: program, root: request.Root}
	host := analysismodule.ScanHost{
		ChangedFiles:         request.ChangedFiles,
		NoteOnce:             program.NoteOnce,
		WithoutGit:           request.Inventory == nil,
		Inventory:            request.Inventory,
		InventorySkips:       request.InventorySkips,
		InventorySkippedLink: request.InventorySkippedLink,
		CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
			return maintinputs.CreateResolver(fileSystem, root, files, declarations, broken.record)
		},
		LanguageOf: func(file string) (string, bool) {
			if language, header := request.HeaderLanguages[file]; header {
				return language, language != ""
			}
			language, found := request.Languages[jskit.ToLowerCase(nodepath.Posix.Extname(file))]
			return language, found
		},
		RecordUnparsedFile: func(files *[]model.SkippedFile, filename string, failures []model.UnparsedError, describe func(int) (model.SkippedFile, string)) {
			skipped.Entries = *files
			diagnostics := make([]flowskips.SyntaxFailure, len(failures))
			for index, failure := range failures {
				if failure.Line != nil {
					diagnostics[index].Line = *failure.Line
				}
				if failure.Code != nil {
					diagnostics[index].Code = *failure.Code
				}
			}
			flowskips.RecordUnparsedFile(environment, program, skipped, flowskips.UnparsedFile{Filename: filename, Failures: diagnostics, Describe: func(index int) flowskips.UnparsedNote {
				file, note := describe(index)
				// The scan names files below its root; every note of a check names them below the working directory.
				if place, named := strings.CutPrefix(note, file.File); named {
					note = program.Scan.RelativeToWorkingDirectory(filename) + place
				}
				return flowskips.UnparsedNote{Skipped: file, Note: note}
			}})
			*files = skipped.Entries
		},
		NoteFlowSkips: func(files []model.SkippedFile) {
			skipped.Entries = files
			flowskips.NoteFlowSkips(program, skipped)
		},
	}
	if files, ok := fileSystem.(*kindFS); ok && request.WorkerLimit > 1 {
		// Bind project settings on the owner before letting a worker finish
		// its source with a private program and classification cache.
		shared, scan := files.scanFS, program.Scan
		host.WorkerLimit = request.WorkerLimit
		host.CreateFileResolver = func(root string, files []string) (model.ModuleResolver, func(string) model.ModuleResolver) {
			return maintinputs.CreateFileResolver(fileSystem, root, files, broken.record)
		}
		host.NewWorkerFS = func() vfs.FS {
			worker := &kindFS{scanFS: shared, program: &rule.Program{Scan: scan}}
			worker.program.FS = worker
			return worker
		}
		host.ReadAhead = func(filename string) { shared.content(filename) }
		host.Beside = func() analysismodule.BesideOwner {
			held := &heldReports{program: &rule.Program{Scan: scan}}
			beside := &kindFS{scanFS: shared, program: held.program}
			held.program.FS = beside
			return analysismodule.BesideOwner{
				FS: beside,
				CreateResolver: func(root string, files, declarations []string) model.ModuleResolver {
					return maintinputs.CreateResolver(beside, root, files, declarations, held.record)
				},
				Report: func() { held.replay(program, broken) },
			}
		}
	}
	var tsxFiles []string
	if parses != nil {
		var tsxMu sync.Mutex
		caseSensitive := fileSystem.UseCaseSensitiveFileNames()
		host.ParseFile = func(fileName string, text string) *ast.SourceFile {
			normalized := tspath.NormalizePath(fileName)
			scriptKind := core.GetScriptKindFromFileName(normalized)
			if scriptKind == core.ScriptKindUnknown {
				return nil
			}
			path := tspath.ToPath(normalized, "", caseSensitive)
			file := parses.get(ast.SourceFileParseOptions{FileName: normalized, Path: path}, text, scriptKind)
			if scannedAsTSX(file) {
				tsxMu.Lock()
				tsxFiles = append(tsxFiles, normalized)
				tsxMu.Unlock()
			}
			return file
		}
	}
	if host.AwaitPolyglot = await; await == nil {
		if host.Polyglot, err = polyglotAnalysis(&request); err != nil {
			return model.SourceScan{}, err
		}
	}
	options := model.ScanOptions{IndexIdentifiers: request.Options.IndexIdentifiers}
	if scope := request.Options.InScope; scope != nil {
		options.InScope = func(file string) bool { return scope[file] }
	}
	if enabled := request.Options.MayEnableRule; enabled != nil {
		options.MayEnableRule = func(ruleID string) bool { return enabled[ruleID] }
	}
	result, err = analysismodule.Scan(fileSystem, host, request.Root, policy, options)
	// Parse callbacks run in parallel. Only the owner can safely emit notes in a stable order.
	slices.Sort(tsxFiles)
	for _, name := range tsxFiles {
		note := tsxNote(program.Scan.RelativeToWorkingDirectory(name))
		program.NoteOnce(note, note)
	}
	if err == nil {
		result.SkippedFiles = append(result.SkippedFiles, broken.skipped...)
	}
	return result, err
}

func maintReply(scan model.SourceScan) *rule.Object {
	counts := rule.NewObject()
	scan.LanguageCounts.Each(func(language string, count int) { counts.Set(language, count) })
	findings := scan.Findings
	if findings == nil {
		findings = []*rule.Finding{}
	}
	result := rule.NewObject().Set("mode", "source").
		Set("discoveredFiles", scan.DiscoveredFiles).Set("scannedFiles", scan.ScannedFiles).
		Set("dependencyFiles", scan.DependencyFiles).Set("placementFiles", scan.PlacementFiles).
		Set("resolvedInternalEdges", scan.ResolvedInternalEdges).Set("languageCounts", counts).
		Set("findings", findings)
	if len(scan.SkippedFiles) > 0 {
		skipped := make([]*rule.Object, len(scan.SkippedFiles))
		for index, file := range scan.SkippedFiles {
			skipped[index] = rule.NewObject().Set("file", file.File).Set("reason", file.Reason)
		}
		result.Set("skippedFiles", skipped)
	}
	result.SetIf(len(scan.SkippedRules) > 0, "skippedRules", scan.SkippedRules).SetIf(len(scan.PartialRules) > 0, "partialRules", scan.PartialRules)
	result.SetIf(scan.IgnoredAllSources, "ignoredAllSources", true)
	result.SetIf(len(scan.Defects) > 0, "defects", scan.Defects)
	if scan.IdentifierIndex != nil {
		entries := make([][2]string, 0, scan.IdentifierIndex.Len())
		scan.IdentifierIndex.Each(func(file, index string) { entries = append(entries, [2]string{file, index}) })
		result.Set("identifierIndex", entries)
	}
	return result
}
