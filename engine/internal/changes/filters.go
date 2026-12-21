package changes

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	declarationFilePattern = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
	sourceInputPattern     = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	markupSuffixPattern    = regexp.MustCompile(`(?i)\.(?:prisma|vue|svelte)$`)
)

var sourceSuffixes = []string{"ts", "tsx", "mts", "cts", "js", "jsx", "mjs", "cjs", "prisma", "vue", "svelte"}

var sourcePathspecs = func() []string {
	out := make([]string, len(sourceSuffixes))
	for i, s := range sourceSuffixes {
		out[i] = ":(icase)*." + s
	}
	return out
}()

// nonJsMaintExtensions mirrors Object.keys(nonJsLanguages) from polyglot/maintainability/rules.ts.
var nonJsMaintExtensions = []string{
	".py", ".go", ".java", ".cs", ".rs", ".php", ".rb",
	".kt", ".kts",
	".c", ".h",
	".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx",
}

var maintPathspecs = func() []string {
	jsExts := []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts"}
	out := make([]string, 0, len(jsExts)+len(nonJsMaintExtensions)+4)
	for _, ext := range jsExts {
		out = append(out, ":(icase)*"+ext)
	}
	for _, ext := range nonJsMaintExtensions {
		out = append(out, ":(icase)*"+ext)
	}
	out = append(out,
		":(icase)tsconfig*.json",
		":(icase)**/tsconfig*.json",
		":(icase)jsconfig*.json",
		":(icase)**/jsconfig*.json",
	)
	return out
}()

var maintFileLevelRules = map[string]bool{
	"file-placement": true,
}

// SourceChangeOptions matches ChangeOptions in lib/performance/cli/changed-lines.ts.
type SourceChangeOptions struct {
	Staged      bool
	Ref         string
	AllFiles    bool
	NoticedRefs map[string]bool
}

func isSourceInput(filename string) bool {
	return sourceInputPattern.MatchString(filename) && !declarationFilePattern.MatchString(filename)
}

// CollectChangedLines matches collectChangedLines in lib/performance/cli/changed-lines.ts.
// Returned map keys are system.FileKey(filepath.Join(directory, file)).
func CollectChangedLines(opts SourceChangeOptions, directory string) (map[string][]LineRange, []string, error) {
	pathspecs := sourcePathspecs
	if opts.AllFiles {
		pathspecs = []string{"."}
	}
	changes, notices, err := ReadChangedRanges(directory, Selection{
		Staged: opts.Staged,
		Since:  opts.Ref,
	}, ReadOptions{
		Pathspecs:            pathspecs,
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

// CollectProjectChangedLines matches collectProjectChangedLines in lib/performance/cli/changed-lines.ts.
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
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		directory = target
	}
	var repository string
	if cdup, err := RunGit(directory, []string{"rev-parse", "--show-cdup"}, "--project"); err == nil {
		trimmed := strings.TrimSpace(cdup)
		if trimmed == "" {
			repository = directory
		} else {
			repository = filepath.Clean(filepath.Join(directory, trimmed))
		}
	}
	if repository == "" {
		repository = directory
	}
	return CollectChangedLines(opts, repository)
}

// KeepChangedFindings matches keepChangedFindings in lib/performance/cli/changed-lines.ts.
func KeepChangedFindings(findings []*jsv.Object, changed map[string][]LineRange, directory string, flavor nodepath.Flavor) []*jsv.Object {
	kept := make([]*jsv.Object, 0, len(findings))
	for _, finding := range findings {
		file, ok := finding.Get("file").(string)
		if !ok || file == "" {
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
		resolved := flavor.Resolve(directory, file)
		ranges, exists := changed[system.FileKey(resolved)]
		if exists && OverlapsChangedRange(ranges, line, lastLine) {
			kept = append(kept, finding)
		}
	}
	return kept
}

// ReadMaintChangedRanges matches readChangedRanges in lib/maintainability/cli/changed-lines.ts.
func ReadMaintChangedRanges(root string, sel Selection, noticed map[string]bool) (Changes, []string, error) {
	changes, notices, err := ReadChangedRanges(root, sel, ReadOptions{
		Pathspecs:            maintPathspecs,
		KeepUnchangedRenames: true,
		NoticedRefs:          noticed,
	})
	if err != nil {
		return Changes{}, notices, err
	}
	for _, file := range append([]string(nil), changes.Files...) {
		if declarationFilePattern.MatchString(file) {
			changes.Delete(file)
		}
	}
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

// FilterMaintToChangedLines matches filterToChangedLines in lib/maintainability/cli/changed-lines.ts.
func FilterMaintToChangedLines(findings []*jsv.Object, changes Changes) []*jsv.Object {
	kept := make([]*jsv.Object, 0, len(findings))
	for _, finding := range findings {
		file, ok := finding.Get("file").(string)
		if !ok {
			continue
		}
		ranges, exists := changes.Ranges[file]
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
