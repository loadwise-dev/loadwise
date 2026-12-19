// Port of lib/reliability/standalone-sources.ts.
// The swallowed-error rule only reads syntax, so it can also check the project's source files that no
// TypeScript program analyzed (plain JavaScript without `allowJs`, scripts outside `include`)
// without building a second program. The scan runs this once, after every program has run.

package orm

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/coresuspicious"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// reliabilityPillar is the analyzer the standalone sweep runs under.
const reliabilityPillar = "reliability"

var implementationFile = jsre.MustCompile(`(?<!\.d)\.[cm]?[jt]sx?$`, "i")

// resolvePath is path.resolve(segments...) with forward slashes: a later absolute segment replaces what came before.
func resolvePath(segments ...string) string {
	resolved := ""
	for _, segment := range segments {
		if resolved == "" || filepath.IsAbs(segment) {
			resolved = segment
		} else {
			resolved = filepath.Join(resolved, segment)
		}
	}
	absolute, err := filepath.Abs(resolved)
	if err != nil {
		absolute = filepath.Clean(resolved)
	}
	return filepath.ToSlash(absolute)
}

// currentDirectory is process.cwd() with forward slashes.
func currentDirectory() string {
	directory, err := os.Getwd()
	if err != nil {
		return ""
	}
	return filepath.ToSlash(directory)
}

func standaloneKey(fileSystem vfs.FS, file string) string {
	key := system.FileKey(file)
	if fileSystem.UseCaseSensitiveFileNames() {
		return key
	}
	return jskit.ToLowerCase(key)
}

// pathExists is fs.existsSync(file): a file or a folder.
func pathExists(fileSystem vfs.FS, file string) bool {
	return fileSystem.FileExists(file) || fileSystem.DirectoryExists(file)
}

// Scripts and bundles can sit in folders with no tsconfig of their own, so the repository is the
// unit, not the config folder.
func repositoryRoot(fileSystem vfs.FS, configFolder string) string {
	for folder := configFolder; ; folder = tspath.GetDirectoryPath(folder) {
		if pathExists(fileSystem, tspath.CombinePaths(folder, ".git")) {
			return folder
		}
		if tspath.GetDirectoryPath(folder) == folder {
			return configFolder
		}
	}
}

// The shallowest folders that hold the given files.
func holdingFolders(fileSystem vfs.FS, files []string) []string {
	unique := jskit.NewSet[string]()
	for _, file := range files {
		unique.Add(tspath.GetDirectoryPath(resolvePath(file)))
	}
	folders := unique.Values()
	jskit.SortStable(folders, func(left string, right string) int {
		return tsx.UTF16Len(left) - tsx.UTF16Len(right)
	})
	// Check path ancestors instead of comparing every pair of sibling directories.
	kept := map[string]bool{}
	holding := []string{}
	for _, folder := range folders {
		key := standaloneKey(fileSystem, folder)
		current := key
		isHolding := false
		for !kept[current] {
			parent := tspath.GetDirectoryPath(current)
			if parent == current {
				kept[key] = true
				isHolding = true
				break
			}
			current = parent
		}
		if isHolding {
			holding = append(holding, folder)
		}
	}
	return holding
}

// VisitedConfig is the TypeScript interface of the same name, exported because callers build it for SweptFolders.
type VisitedConfig struct {
	Config string
	// Scope is empty when undefined.
	Scope string
	// Explicit is a config file named on the command line.
	Explicit  bool
	FileNames []string
}

// SweptFolders returns the folders to sweep for one visited config. A folder input sweeps that folder. A config named
// on the command line lists exactly what it checks, so only the folders holding its sources are swept. An unfiltered
// monorepo sweeps the repository, including scripts between the packages.
func SweptFolders(fileSystem vfs.FS, visited VisitedConfig) []string {
	if visited.Explicit {
		candidates := []string{}
		for _, file := range visited.FileNames {
			if implementationFile.Test(file) && (visited.Scope == "" || system.IsPathInsideOrEqual(visited.Scope, file)) {
				candidates = append(candidates, file)
			}
		}
		return holdingFolders(fileSystem, candidates)
	}
	if visited.Scope != "" {
		return []string{visited.Scope}
	}
	return []string{repositoryRoot(fileSystem, tspath.GetDirectoryPath(resolvePath(visited.Config)))}
}

// recordSkippedFile is recordSkippedFile of shared/reporting/coverage-notes.ts: a skipped file is coverage the report
// lacks, so it is listed once and the run can never look like a pass.
// TODO(F-scan-program): Node prints `Note: <note>` on stderr for a newly listed file; the Go side only lists it.
func recordSkippedFile(skippedFiles *[]model.SkippedFile, skipped model.SkippedFile, note string) {
	for _, recorded := range *skippedFiles {
		if recorded == skipped {
			return
		}
	}
	*skippedFiles = append(*skippedFiles, skipped)
}

// unparsedNote is the UnparsedNote of shared/reporting/flow-skips.ts.
type unparsedNote struct {
	skipped model.SkippedFile
	note    string
}

// recordUnparsedFile is recordUnparsedFile of shared/reporting/flow-skips.ts, which stays in Node.
// TODO(F-scan-program): Node classifies the failures (Flow-typed files share one note and are listed silently; a
// test or fixture file is noted but not listed). The Go side lists the first diagnostic of every file, which is what
// Node does for an ordinary production file.
func recordUnparsedFile(skippedFiles *[]model.SkippedFile, describe func(index int) unparsedNote) {
	described := describe(0)
	recordSkippedFile(skippedFiles, described.skipped, described.note)
}

// utf8Text is buffer.toString('utf8'): every maximal invalid subsequence becomes one U+FFFD (the WHATWG decoder),
// where a rune loop counts each byte. system.ReadBoundedSource decodes the same way but cannot take the oversized-source
// reader this module passes.
func utf8Text(contents []byte) string {
	if utf8.Valid(contents) {
		return string(contents)
	}
	decoded := make([]byte, 0, len(contents)+8)
	for index := 0; index < len(contents); {
		lead := contents[index]
		if lead < utf8.RuneSelf {
			decoded = append(decoded, lead)
			index++
			continue
		}
		continuations, lowest, highest := utf8SequenceShape(lead)
		if continuations == 0 {
			decoded = utf8.AppendRune(decoded, utf8.RuneError)
			index++
			continue
		}
		end := index + 1
		for taken := 0; taken < continuations && end < len(contents); taken++ {
			if contents[end] < lowest || contents[end] > highest {
				break
			}
			lowest, highest = 0x80, 0xBF
			end++
		}
		if end-index == continuations+1 {
			decoded = append(decoded, contents[index:end]...)
		} else {
			decoded = utf8.AppendRune(decoded, utf8.RuneError)
		}
		index = end
	}
	return string(decoded)
}

// utf8SequenceShape is how many continuation bytes follow lead and the range allowed for the first of them, zero
// continuations for a byte that cannot start a sequence.
func utf8SequenceShape(lead byte) (continuations int, lowest byte, highest byte) {
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		return 1, 0x80, 0xBF
	case lead == 0xE0:
		return 2, 0xA0, 0xBF
	case lead == 0xED:
		return 2, 0x80, 0x9F
	case lead >= 0xE1 && lead <= 0xEF:
		return 2, 0x80, 0xBF
	case lead == 0xF0:
		return 3, 0x90, 0xBF
	case lead == 0xF4:
		return 3, 0x80, 0x8F
	case lead >= 0xF1 && lead <= 0xF3:
		return 3, 0x80, 0xBF
	}
	return 0, 0, 0
}

// compactInlineImages adapts relmisc.CompactInlineImages, which reads the opened file, to the whole contents the
// virtual file system gives.
func compactInlineImages(contents []byte, size int, limit int) []byte {
	compact, ok := relmisc.CompactInlineImages(bytes.NewReader(contents), size, limit)
	if !ok {
		return nil
	}
	return compact
}

// parseStandaloneSource is ts.createSourceFile(fileName, text, ScriptTarget.Latest, true).
func parseStandaloneSource(fileName string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/", false)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(fileName))
}

func checkStandaloneFile(scan *rule.Scan, absolute string, skippedFiles *[]model.SkippedFile) []*rule.Finding {
	contents, err := system.ReadBoundedSourceBytes(scan.FS, absolute, "Standalone", compactInlineImages)
	if err != nil {
		file := system.RelativePosix(currentDirectory(), absolute)
		code := system.ErrorCode(err)
		reason := "Could not read standalone source"
		if code != "" {
			reason += " (" + code + ")"
		}
		if rangeError, isRangeError := err.(*system.RangeError); isRangeError {
			reason = rangeError.Message
		}
		recordSkippedFile(skippedFiles, model.SkippedFile{File: file, Reason: reason}, file+": "+reason+". Skipped that file.")
		return []*rule.Finding{}
	}
	text := utf8Text(contents)
	fileName := tspath.NormalizeSlashes(absolute)
	sourceFile := parseStandaloneSource(fileName, text)
	relative := system.NormalizeSlashes(requestnode.RelativeToProject(scan.FS, absolute, false))
	diagnostics := coresyntaxast.RemainingSyntaxFailures(scan.FS, absolute, sourceFile.Diagnostics(), coresyntaxast.LocateDiagnostic, &text)
	context := rule.NewContext(scan, nil, sourceFile, reliabilityPillar)
	if len(diagnostics) > 0 {
		if !coresuspicious.SwallowedErrorApplies(context, relative, nil) {
			return []*rule.Finding{}
		}
		file := system.RelativePosix(currentDirectory(), absolute)
		recordUnparsedFile(skippedFiles, func(index int) unparsedNote {
			diagnostic := diagnostics[index]
			line, character := tsx.ECMALineAndCharacter(sourceFile, diagnostic.Pos())
			message := coresyntaxast.SyntaxFailureMessage(sourceFile, diagnostic, nil)
			reason := file + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + ") " + message
			return unparsedNote{
				skipped: model.SkippedFile{File: file, Reason: reason},
				note:    reason + " Skipped that file, which does not parse.",
			}
		})
		return []*rule.Finding{}
	}
	findings := coresuspicious.CheckSwallowedErrors(context, relative, nil)
	hasReviewComments := false
	for _, marker := range requestnode.ReviewMarkers {
		if strings.Contains(sourceFile.Text(), marker) {
			hasReviewComments = true
		}
	}
	for _, finding := range findings {
		reason := ""
		if hasReviewComments {
			reason = requestnode.ReviewedReason(sourceFile, finding.Line()-1, finding.RuleID())
		}
		finding.Set("file", absolute)
		if reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
	return findings
}

// StandaloneOptions is the TypeScript interface of the same name. SkippedFiles and Coverage are mutated by
// StandaloneFindings, so they are pointers.
type StandaloneOptions struct {
	Roots []string
	// FilesIn is nil when undefined (the default lists the folder with the project file lister).
	FilesIn   func(directory string) []string
	IsScanned func(file string) bool
	// SkippedFiles points at the caller's slice, which StandaloneFindings appends to.
	SkippedFiles  *[]model.SkippedFile
	ExcludedFiles []string
	// Coverage is nil when undefined (a fresh zero value is used).
	Coverage *model.StandaloneCoverage
	// OnlyFiles is nil when undefined.
	OnlyFiles func(filename string) bool
}

// CountsWithStandalone returns the scannedFiles and standaloneCoverage of Pick<ScanResult, ...>; the coverage is nil
// when the TypeScript omits the key.
func CountsWithStandalone(scannedFiles int, standaloneCoverage *model.StandaloneCoverage) (int, *model.StandaloneCoverage) {
	coverage := model.StandaloneCoverage{}
	if standaloneCoverage != nil {
		coverage = *standaloneCoverage
	}
	if coverage.Checked != 0 || coverage.Skipped != 0 || coverage.Excluded != 0 {
		return scannedFiles + coverage.Checked, standaloneCoverage
	}
	return scannedFiles + coverage.Checked, nil
}

// StandaloneFindings takes a leading fileSystem because the default folder lister and the source reads touch the
// file system.
// `roots` are the folders to list; `isScanned` takes an absolute file name and says whether any
// program analyzed it. A file filter limits individual candidates, never the entire sweep.
//
// TODO(F-scan-program): the TypeScript hands the files to the Go engine in one call when the planned engine is Go; this
// port is the engine's side, so it always checks the files itself. The scan, with its policy, comes from Node.
func StandaloneFindings(fileSystem vfs.FS, options StandaloneOptions) []*rule.Finding {
	scan := &rule.Scan{CurrentDirectory: currentDirectory(), FS: fileSystem}
	skippedFiles := options.SkippedFiles
	if skippedFiles == nil {
		skippedFiles = &[]model.SkippedFile{}
	}
	filesIn := options.FilesIn
	if filesIn == nil {
		filesIn = func(directory string) []string {
			files, err := system.ListFiles(fileSystem, directory, nil, nil, nil, nil)
			if err != nil {
				panic(err)
			}
			return files
		}
	}
	coverage := options.Coverage
	if coverage == nil {
		coverage = &model.StandaloneCoverage{}
	}
	checked := map[string]bool{}
	for _, file := range options.ExcludedFiles {
		checked[standaloneKey(fileSystem, file)] = true
	}
	for _, skipped := range *skippedFiles {
		checked[standaloneKey(fileSystem, skipped.File)] = true
	}
	findings := []*rule.Finding{}
	for _, root := range options.Roots {
		for _, relative := range filesIn(root) {
			if !implementationFile.Test(relative) {
				continue
			}
			absolute := resolvePath(root, relative)
			key := standaloneKey(fileSystem, absolute)
			if checked[key] || options.IsScanned(absolute) || sharedmisc.IsVendoredMinified(absolute) {
				continue
			}
			checked[key] = true
			if (options.OnlyFiles != nil && !options.OnlyFiles(absolute)) ||
				sharedmisc.IsGeneratedPath(requestnode.RelativeToProject(fileSystem, absolute, false)) {
				coverage.Excluded++
				continue
			}
			previousSkips := len(*skippedFiles)
			findings = append(findings, checkStandaloneFile(scan, absolute, skippedFiles)...)
			if len(*skippedFiles) == previousSkips {
				coverage.Checked++
			} else {
				coverage.Skipped++
			}
		}
	}
	return findings
}
