// Port of lib/performance/analysis/source-inputs.ts.
package coresyntaxast

import (
	"regexp"

	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// ScanEntry is one config to scan; scope is the folder whose files it reports, companion marks a jsconfig that only
// adds files. Declared in model so that the report context can use it.
type ScanEntry = model.ScanEntry

// WorkspaceSourceOwnership is the config and scopes a workspace root owns.
type WorkspaceSourceOwnership struct {
	RootConfig     string
	RootExclusions *jskit.Set[string]
	PromotedScopes *jskit.Map[string, string]
}

// Both patterns use no \s \w \b `.` or lookaround, so Go's regexp matches as JavaScript does. The `i` flag is spelled
// out as ASCII classes: Go's (?i) also folds U+017F and U+212A onto `s` and `k`, which JavaScript's does not.
var (
	sourceInputPattern = regexp.MustCompile(`\.[cCmM]?[jJtT][sS][xX]?$`)
	declarationFile    = regexp.MustCompile(`\.[dD]\.[cCmM]?[tT][sS]$`)
)

const (
	primaryConfigName    = "tsconfig.json"
	companionConfigName  = "jsconfig.json"
	defaultProjectFolder = "."
)

// IsSourceInput is isSourceInput of source-inputs.ts.
func IsSourceInput(filename string) bool {
	return sourceInputPattern.MatchString(filename) && !declarationFile.MatchString(filename)
}

// ScopedProjectRoots: unimported declarations can contribute globals and module augmentations to selected sources. A
// nil onlyFiles is the omitted argument.
func ScopedProjectRoots(roots []string, onlyFiles func(filename string) bool) []string {
	if onlyFiles == nil {
		return roots
	}
	kept := []string{}
	for _, file := range roots {
		if declarationFile.MatchString(file) || onlyFiles(file) {
			kept = append(kept, file)
		}
	}
	return kept
}

// CompareFindings is compareFindings of source-inputs.ts.
func CompareFindings(left *rule.Finding, right *rule.Finding) int {
	if byFile := jskit.LocaleCompare(left.File(), right.File()); byFile != 0 {
		return byFile
	}
	if byLine := left.Line() - right.Line(); byLine != 0 {
		return byLine
	}
	if byColumn := left.Column() - right.Column(); byColumn != 0 {
		return byColumn
	}
	return jskit.LocaleCompare(left.RuleID(), right.RuleID())
}

// MergeFinding: a shared source can be a test callback under one config and a request handler under another.
func MergeFinding(byKey *jskit.Map[string, *rule.Finding], key string, finding *rule.Finding) {
	existing, found := byKey.Get(key)
	if !found {
		byKey.Set(key, finding)
		return
	}
	existingReason := existing.String("contextualReason")
	findingReason := finding.String("contextualReason")
	if existingReason != "" && (findingReason == "" || jskit.CompareStrings(findingReason, existingReason) < 0) {
		byKey.Set(key, finding)
	}
}

// SourceFileInputError: a folder where a source file belongs is most likely a project to scan with -p.
func SourceFileInputError(fileSystem vfs.FS, filename string) *template.CliUsageError {
	if fileSystem.DirectoryExists(filename) {
		return &template.CliUsageError{Message: filename + " is a directory; pass it with -p " + filename + " to scan a project."}
	}
	return &template.CliUsageError{Message: "Expected an existing JS or TS source file: " + filename}
}

// ResolveConfig is resolveConfig of source-inputs.ts. The error is the CliUsageError TypeScript throws.
// currentDirectory is what path.resolve reads from the process.
func ResolveConfig(fileSystem vfs.FS, currentDirectory string, input string) (string, error) {
	absolute := tspath.GetNormalizedAbsolutePath(input, currentDirectory)
	if fileSystem.FileExists(absolute) {
		return absolute, nil
	}
	if !fileSystem.DirectoryExists(absolute) {
		return "", &template.CliUsageError{Message: "Project config does not exist: " + input}
	}
	for _, filename := range []string{primaryConfigName, companionConfigName} {
		candidate := tspath.CombinePaths(absolute, filename)
		if fileSystem.FileExists(candidate) {
			return candidate, nil
		}
	}
	if ancestor, found := sharedcore.CoveringConfig(fileSystem, absolute); found {
		return ancestor, nil
	}
	return "", &template.CliUsageError{Message: "No tsconfig.json or jsconfig.json in " + input + ". Pass source files explicitly."}
}

// projectConfigs are the configs to scan for one `-p` input, each with the folder whose files it reports: the input
// folder, or the config's own folder. Files a config pulls in from outside that folder still load for types.
// A folder whose tsconfig.json leaves out the JavaScript a sibling jsconfig.json covers is scanned with both;
// `companion` marks the jsconfig, which only adds the files the tsconfig did not already scan.
func projectConfigs(fileSystem vfs.FS, currentDirectory string, input string) ([]ScanEntry, error) {
	config, err := ResolveConfig(fileSystem, currentDirectory, input)
	if err != nil {
		return nil, err
	}
	absolute := tspath.GetNormalizedAbsolutePath(input, currentDirectory)
	isFolder := fileSystem.DirectoryExists(absolute)
	scope := tspath.GetDirectoryPath(config)
	if isFolder {
		scope = absolute
	}
	configs := []ScanEntry{{Config: config, Scope: scope, Explicit: !isFolder}}
	if companion, found := companionOf(fileSystem, config); isFolder && found {
		configs = append(configs, ScanEntry{Config: companion, Scope: scope, Companion: true})
	}
	return configs, nil
}

func companionOf(fileSystem vfs.FS, config string) (string, bool) {
	jsconfig := tspath.CombinePaths(tspath.GetDirectoryPath(config), companionConfigName)
	// fs.existsSync is true for a folder too.
	if tspath.GetBaseFileName(config) == primaryConfigName && (fileSystem.FileExists(jsconfig) || fileSystem.DirectoryExists(jsconfig)) {
		return jsconfig, true
	}
	return "", false
}

// workspaceEntries gives a workspace package's tsconfig its sibling jsconfig as a companion too, keeping the
// workspace's cross-package scope. A folder is the workspace root's own project, which reports only the files inside
// it, as a single-project scan of that folder does.
func workspaceEntries(fileSystem vfs.FS, currentDirectory string, configs []string, ownership *WorkspaceSourceOwnership) ([]ScanEntry, error) {
	entries := []ScanEntry{}
	for _, input := range configs {
		if fileSystem.DirectoryExists(tspath.GetNormalizedAbsolutePath(input, currentDirectory)) {
			projectEntries, err := projectConfigs(fileSystem, currentDirectory, input)
			if err != nil {
				return nil, err
			}
			for _, entry := range projectEntries {
				if ownership != nil && system.FileKey(entry.Config) == ownership.RootConfig {
					entry.ExcludedRoots = ownership.RootExclusions
				}
				entries = append(entries, entry)
			}
			continue
		}
		config, err := ResolveConfig(fileSystem, currentDirectory, input)
		if err != nil {
			return nil, err
		}
		if ownership != nil {
			// Promoted configs report only their own package's roots. Root jsconfig owns the other inputs.
			if ownedScope, found := ownership.PromotedScopes.Get(system.FileKey(config)); found && ownedScope != "" {
				entries = append(entries, ScanEntry{Config: config, Scope: ownedScope, Explicit: true})
				continue
			}
		}
		if companion, found := companionOf(fileSystem, config); found {
			entries = append(entries, ScanEntry{Config: config}, ScanEntry{Config: companion, Companion: true})
		} else {
			entries = append(entries, ScanEntry{Config: config})
		}
	}
	return entries, nil
}

// ScanEntries is scanEntries(project, ownership). project is the `string | string[] | undefined` of the TypeScript:
// a non-nil projects (even empty) is the array form, otherwise project is the single input, nil for undefined.
// `project` is one `-p` input, or the configs of the selected packages of a monorepo. Those report every file they
// include: the workspace root that was scanned contains them, and a file shared by two packages reports once.
func ScanEntries(fileSystem vfs.FS, currentDirectory string, project *string, projects []string, ownership *WorkspaceSourceOwnership) ([]ScanEntry, error) {
	if projects != nil {
		return workspaceEntries(fileSystem, currentDirectory, projects, ownership)
	}
	if project == nil {
		return projectConfigs(fileSystem, currentDirectory, defaultProjectFolder)
	}
	return projectConfigs(fileSystem, currentDirectory, *project)
}

// IsInScope is isInScope of source-inputs.ts; an empty scope is the missing scope.
func IsInScope(scope string, filename string) bool {
	return scope == "" || system.IsPathInsideOrEqual(scope, filename)
}
