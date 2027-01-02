package changes

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	declarationFilePattern = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
	sourceInputPattern     = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	markupSuffixPattern    = regexp.MustCompile(`(?i)\.(?:prisma|vue|svelte)$`)
)

var jsExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
var sourceExtensions = slices.Concat(jsExtensions, []string{".prisma", ".vue", ".svelte"})
var sourcePathspecs = extensionPathspecs(sourceExtensions)

func extensionPathspecs(extensions []string) []string {
	out := make([]string, len(extensions))
	for i, extension := range extensions {
		out[i] = ":(icase)*" + extension
	}
	return out
}

// nonJsMaintExtensions lists the source extensions of the non-JavaScript languages maintainability reads.
var nonJsMaintExtensions = []string{
	".py", ".go", ".java", ".cs", ".rs", ".php", ".rb",
	".kt", ".kts",
	".c", ".h",
	".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx",
}

var maintExtensions = slices.Concat(jsExtensions, nonJsMaintExtensions)
var maintPathspecs = append(extensionPathspecs(maintExtensions),
	":(icase)tsconfig*.json",
	":(icase)**/tsconfig*.json",
	":(icase)jsconfig*.json",
	":(icase)**/jsconfig*.json",
)

func sourceDestination(file string) bool {
	return slices.Contains(sourceExtensions, strings.ToLower(filepath.Ext(file)))
}

func maintDestination(file string) bool {
	extension := strings.ToLower(filepath.Ext(file))
	if extension != ".json" {
		return slices.Contains(maintExtensions, extension)
	}
	// In Git's default pathspec syntax '*' can also span directory separators.
	path := "/" + strings.ToLower(file)
	return strings.Contains(path, "/tsconfig") || strings.Contains(path, "/jsconfig")
}

var maintFileLevelRules = map[string]bool{
	"file-placement": true,
}

// SourceChangeOptions selects which changed lines a source scan reports.
type SourceChangeOptions struct {
	Staged      bool
	Ref         string
	AllFiles    bool
	NoticedRefs map[string]bool
}

func isSourceInput(filename string) bool {
	return sourceInputPattern.MatchString(filename) && !declarationFilePattern.MatchString(filename)
}

// CollectChangedLines returns the changed line ranges under directory.
// Returned map keys are system.FileKey(filepath.Join(directory, file)).
func CollectChangedLines(opts SourceChangeOptions, directory string) (map[string][]LineRange, []string, error) {
	pathspecs := sourcePathspecs
	trackedFile := sourceDestination
	if opts.AllFiles {
		pathspecs = []string{"."}
		trackedFile = nil
	}
	changes, notices, err := ReadChangedRanges(directory, Selection{
		Staged: opts.Staged,
		Since:  opts.Ref,
	}, ReadOptions{
		Pathspecs:            pathspecs,
		trackedFile:          trackedFile,
		KeepUnchangedRenames: false,
		NoticedRefs:          opts.NoticedRefs,
	})
	if err != nil {
		return nil, notices, err
	}
	changed := make(map[string][]LineRange, len(changes.Files))
	for _, file := range changes.Files {
		key := system.FileKey(filepath.Join(directory, file))
		if opts.AllFiles || isSourceInput(key) || markupSuffixPattern.MatchString(key) {
			changed[key] = changes.Ranges[file]
		}
	}
	return changed, notices, nil
}

func CollectProjectChangedLines(opts SourceChangeOptions, project string, cwd string) (map[string][]LineRange, []string, error) {
	if project == "" {
		return CollectChangedLines(opts, cwd)
	}
	target := project
	if !filepath.IsAbs(target) {
		target = filepath.Join(cwd, target)
	}
	target = filepath.Clean(target)
	directory := filepath.Dir(target)
	if info, err := observed.Stat(target); err == nil && info.IsDir() {
		directory = target
	}
	// Git counts parent directories from the physical project, which may be deeper than its link.
	requested := directory
	if physical, err := observed.Realpath(directory); err == nil {
		directory = physical
	}
	cdup := readGit(directory, []string{"rev-parse", "--show-cdup"})
	if cdup.Error != nil && !cdup.NotFound {
		// Without an answer the changes above the folder would go unread.
		flag := "--changed-since"
		if opts.Staged {
			flag = "--staged"
		}
		return nil, nil, readFailure(flag, cdup.Error.Error())
	}
	repository := directory
	if cdup.OK {
		repository = filepath.Join(directory, strings.TrimSpace(cdup.Stdout))
	}
	changed, notices, err := CollectChangedLines(opts, repository)
	if err == nil && system.FileKey(requested) != system.FileKey(directory) {
		// Standalone checkers may report files under the requested link or under the resolved project.
		for file, ranges := range maps.Clone(changed) {
			if relative, err := filepath.Rel(directory, file); err == nil && filepath.IsLocal(relative) {
				changed[system.FileKey(filepath.Join(requested, relative))] = ranges
			}
		}
	}
	return changed, notices, err
}

func KeepChangedFindings(findings []*jsv.Object, changed map[string][]LineRange, directory string, flavor nodepath.Flavor) []*jsv.Object {
	kept := make([]*jsv.Object, 0, len(findings))
	// Sorted findings often share a file. Reuse its resolved ranges, including a miss.
	var previousFile string
	var ranges []LineRange
	for _, finding := range findings {
		file, ok := finding.Get("file").(string)
		if !ok || file == "" {
			continue
		}
		if file != previousFile {
			ranges = changed[system.FileKey(flavor.Resolve(directory, file))]
			previousFile = file
		}
		if len(ranges) == 0 {
			continue
		}
		lineNum, ok := finding.Get("line").(float64)
		if !ok {
			continue
		}
		line := int(lineNum)
		lastLine := line
		if endNum, ok := finding.Get("endLine").(float64); ok {
			lastLine = int(endNum)
		}
		if OverlapsChangedRange(ranges, line, lastLine) {
			kept = append(kept, finding)
		}
	}
	return kept
}

func ReadMaintChangedRanges(root string, sel Selection, noticed map[string]bool) (Changes, []string, error) {
	changes, notices, err := ReadChangedRanges(root, sel, ReadOptions{
		Pathspecs:            maintPathspecs,
		trackedFile:          maintDestination,
		KeepUnchangedRenames: true,
		NoticedRefs:          noticed,
	})
	if err != nil {
		return Changes{}, notices, err
	}
	changes.DeleteWhere(declarationFilePattern.MatchString)
	return changes, notices, nil
}

func maintFindingLines(finding *jsv.Object) (int, int) {
	var hasLine, hasStart, hasEnd bool
	var line, start, end int
	if v, ok := finding.Get("line").(float64); ok {
		line, hasLine = int(v), true
	}
	if v, ok := finding.Get("rangeStartLine").(float64); ok {
		start, hasStart = int(v), true
	}
	if v, ok := finding.Get("rangeEndLine").(float64); ok {
		end, hasEnd = int(v), true
	}
	fallback := 0
	if hasLine {
		fallback = line
	} else if hasStart {
		fallback = start
	} else if hasEnd {
		fallback = end
	}
	firstLine := fallback
	if hasStart && start < firstLine {
		firstLine = start
	}
	lastLine := fallback
	if hasEnd && end > lastLine {
		lastLine = end
	}
	return firstLine, lastLine
}

func FilterMaintToChangedLines(findings []*jsv.Object, changes Changes) []*jsv.Object {
	kept := make([]*jsv.Object, 0, len(findings))
	if len(findings) == 0 || len(changes.Ranges) == 0 {
		return kept
	}
	// Both paths are project-relative. Git and the compiler may spell the same path differently.
	byFile := make(map[string][]LineRange, len(changes.Ranges))
	for file, ranges := range changes.Ranges {
		key := system.FileKey(file)
		if previous, exists := byFile[key]; exists {
			ranges = slices.Concat(previous, ranges)
		}
		byFile[key] = ranges
	}
	for _, finding := range findings {
		file, ok := finding.Get("file").(string)
		if !ok || file == "" {
			continue
		}
		ranges, exists := byFile[system.FileKey(file)]
		if !exists {
			continue
		}
		ruleID, _ := finding.Get("ruleId").(string)
		if maintFileLevelRules[ruleID] {
			kept = append(kept, finding)
			continue
		}
		firstLine, lastLine := maintFindingLines(finding)
		if OverlapsChangedRange(ranges, firstLine, lastLine) {
			kept = append(kept, finding)
		}
	}
	return kept
}
