package finish

import (
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var reviewProtectedRules = map[string]bool{
	"file-placement": true, "folder-boundary": true, "data-access-boundary": true, "query-mutates-state": true,
}

var reviewScriptKinds = map[string]core.ScriptKind{
	".ts": core.ScriptKindTS, ".mts": core.ScriptKindTS, ".cts": core.ScriptKindTS, ".tsx": core.ScriptKindTSX,
	".js": core.ScriptKindJS, ".cjs": core.ScriptKindJS, ".mjs": core.ScriptKindJS, ".jsx": core.ScriptKindJSX,
}

func (e *Env) reviewScriptKind(file string) (core.ScriptKind, bool) {
	kind, ok := reviewScriptKinds[strings.ToLower(e.Path.Extname(file))]
	return kind, ok
}

// holdsReviews: a script or a template, whose comments the checkers read.
func (e *Env) holdsReviews(file string) bool {
	_, isScript := e.reviewScriptKind(file)
	return isScript || reviewcomment.IsMarkupFile(file)
}

// readSource is a script file read for its review comments; not readable for a file that cannot hold any.
type readSource struct {
	absolute string
	readable bool
	lines    []string
	reviews  []reviewcomment.Comment
}

func (e *Env) readReviews(root, file string) readSource {
	if _, ok := e.reviewScriptKind(file); !ok {
		return readSource{}
	}
	absolute := e.Resolve(root, file)
	text, readable := e.Sources.Read(absolute)
	if !readable {
		return readSource{}
	}
	return readSource{absolute: absolute, readable: true, reviews: e.ListReviewDirectives(absolute, text),
		lines: strings.Split(strings.TrimPrefix(text, "\uFEFF"), "\n")}
}

// ApplyReviewDirectives is maintainability/cli/review-directive applyReviewDirectives: a review comment above a finding,
// in the JSX opening tag it is on, or on line 1 for a whole-file finding makes it contextual. It returns the lines it
// split, by absolute path, for AssignMaintIDs.
func (e *Env) ApplyReviewDirectives(findings []*jsv.Object, root string) map[string][]string {
	files, reviewsByFile := []string{}, map[string][]reviewcomment.Comment{}
	reviewable := func(finding *jsv.Object) (ruleID, file string, line int, ok bool) {
		ruleID = JSString(finding.Get("ruleId"))
		file, isString := finding.Get("file").(string)
		line, isNumber := finding.Int("line")
		return ruleID, file, line, isString && isNumber && line >= 1 && !reviewProtectedRules[ruleID]
	}
	for _, finding := range findings {
		_, file, _, ok := reviewable(finding)
		if _, seen := reviewsByFile[file]; ok && !seen {
			reviewsByFile[file] = nil
			files = append(files, file)
		}
	}
	read := make([]readSource, len(files))
	parallel.For(len(files), runtime.GOMAXPROCS(0), func(index int) { read[index] = e.readReviews(root, files[index]) })
	sourceLines := map[string][]string{}
	for index, source := range read {
		reviewsByFile[files[index]] = source.reviews
		if source.readable {
			sourceLines[source.absolute] = source.lines
		}
	}
	for _, finding := range findings {
		ruleID, file, line, ok := reviewable(finding)
		if !ok {
			continue
		}
		for _, review := range reviewsByFile[file] {
			if review.RuleID == ruleID && ReviewCovers(review, line) {
				finding.Set("contextualReason", "Reviewed in source: "+review.Reason)
				break
			}
		}
	}
	return sourceLines
}

// ReviewCovers reports whether a comment dismisses its rule's findings on a line. A finding about the whole file is
// reported on line 1, where the comment is line 1 itself.
func ReviewCovers(review reviewcomment.Comment, line int) bool {
	return review.Dismisses(line) || line == 1 && review.AtFileTop()
}

// ListReviewDirectives is listReviewDirectives: the comments the checkers honour in a file's text, whether or not a
// finding is there.
func (e *Env) ListReviewDirectives(file, contents string) []reviewcomment.Comment {
	return reviewcomment.OnlyDirectives(e.reviewComments(file, contents))
}

// reviewComments lists the review comments of a source file or template, malformed ones included.
func (e *Env) reviewComments(file, contents string) []reviewcomment.Comment {
	if !strings.Contains(contents, reviewcomment.Marker) {
		return nil
	}
	contents = strings.TrimPrefix(contents, "\uFEFF")
	if kind, isScript := e.reviewScriptKind(file); isScript {
		return reviewcomment.In(e.reviewTree(file, contents, kind))
	}
	if reviewcomment.IsMarkupFile(file) {
		return reviewcomment.InMarkupFile(file, contents)
	}
	return nil
}

// reviewPlace tells the text reports where a review comment above a finding would stand. base is the folder finding
// paths are relative to.
func (e *Env) reviewPlace(base string) func(finding *jsv.Object) reviewcomment.Place {
	placesByFile := map[string]func(line int) reviewcomment.Place{}
	return func(finding *jsv.Object) reviewcomment.Place {
		line, hasLine := finding.Int("line")
		if !hasLine {
			return reviewcomment.Statement
		}
		file := finding.Str("file")
		placeAt, seen := placesByFile[file]
		if !seen {
			placeAt = e.reviewPlacesOf(e.Resolve(base, file))
			placesByFile[file] = placeAt
		}
		return placeAt(line)
	}
}

func (e *Env) reviewPlacesOf(file string) func(line int) reviewcomment.Place {
	statement := func(int) reviewcomment.Place { return reviewcomment.Statement }
	kind, isScript := e.reviewScriptKind(file)
	isMarkup := reviewcomment.IsMarkupFile(file)
	if !isMarkup && (!isScript || kind == core.ScriptKindTS) || e.Sources == nil {
		return statement
	}
	text, readable := e.Sources.Read(file)
	text = strings.TrimPrefix(text, "\uFEFF")
	if isMarkup {
		inScript := reviewcomment.ScriptLines(file, text)
		return func(line int) reviewcomment.Place {
			if inScript(line) {
				return reviewcomment.Statement
			}
			return reviewcomment.Markup
		}
	}
	// Only an element with a closing tag has children, so most scripts need no syntax tree here.
	if !readable || !strings.Contains(text, "</") {
		return statement
	}
	tree := e.reviewTree(file, text, kind)
	return func(line int) reviewcomment.Place {
		if reviewcomment.BetweenChildren(tree, line) {
			return reviewcomment.Children
		}
		return reviewcomment.Statement
	}
}

func (e *Env) reviewTree(file, text string, kind core.ScriptKind) *ast.SourceFile {
	// Standalone directive checks can supply a relative file and no working
	// directory. The compiler requires an absolute name even for in-memory text.
	if !tspath.PathIsAbsolute(file) {
		file = tspath.GetNormalizedAbsolutePath(e.Resolve(file), "/")
	}
	if e.Sources != nil {
		if tree := e.Sources.Tree(file); tree != nil && tree.ScriptKind == kind && tree.Text() == text {
			return tree
		}
	}
	return parseWithKind(file, text, kind)
}

func parseWithKind(name, text string, kind core.ScriptKind) *ast.SourceFile {
	normalized := tspath.NormalizePath(name)
	options := ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}
	return parser.ParseSourceFile(options, text, kind)
}

// SortMaintFindings is the maintainability scan's order: file, line, column, then rule, comparing like localeCompare.
func SortMaintFindings(findings []*jsv.Object) {
	text := func(finding *jsv.Object, key string) string {
		if value, ok := finding.Get(key).(string); ok {
			return value
		}
		return ""
	}
	number := func(finding *jsv.Object, key string) float64 { return numberOr(finding.Get(key), 0) }
	ranks := localeRanks(findings, func(finding *jsv.Object) string { return text(finding, "file") })
	jskit.SortStable(findings, func(left, right *jsv.Object) int {
		if order := ranks[text(left, "file")] - ranks[text(right, "file")]; order != 0 {
			return order
		}
		if order := number(left, "line") - number(right, "line"); order != 0 {
			return sign(order)
		}
		if order := number(left, "column") - number(right, "column"); order != 0 {
			return sign(order)
		}
		return jskit.LocaleCompare(text(left, "ruleId"), text(right, "ruleId"))
	})
}

// localeRanks numbers the findings' names in localeCompare order, names it calls equal alike. A project has far fewer
// files than findings, and comparing two names costs far more than comparing two numbers.
func localeRanks(findings []*jsv.Object, nameOf func(*jsv.Object) string) map[string]int {
	ranks := map[string]int{}
	var names []string
	for _, finding := range findings {
		name := nameOf(finding)
		if _, seen := ranks[name]; !seen {
			ranks[name] = 0
			names = append(names, name)
		}
	}
	slices.SortFunc(names, jskit.LocaleCompare)
	for index, name := range names[min(1, len(names)):] {
		ranks[name] = ranks[names[index]]
		if jskit.LocaleCompare(names[index], name) != 0 {
			ranks[name]++
		}
	}
	return ranks
}

func sign(value float64) int {
	if value < 0 {
		return -1
	}
	if value > 0 {
		return 1
	}
	return 0
}
