package finish

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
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

// readReviews reads the review comments of a script file, none for one that cannot hold any; the lines of each file
// read go to sourceLines.
func (e *Env) readReviews(root, file string, sourceLines map[string][]string) []reviewcomment.Comment {
	if _, ok := e.reviewScriptKind(file); !ok {
		return nil
	}
	absolute := e.Resolve(root, file)
	text, readable := e.Sources.Read(absolute)
	if !readable {
		return nil
	}
	sourceLines[absolute] = strings.Split(strings.TrimPrefix(text, "\uFEFF"), "\n")
	return e.ListReviewDirectives(absolute, text)
}

// ApplyReviewDirectives is maintainability/cli/review-directive applyReviewDirectives: a review comment above a finding,
// in the JSX opening tag it is on, or on line 1 for a whole-file finding makes it contextual. It returns the lines it
// split, by absolute path, for AssignMaintIDs.
func (e *Env) ApplyReviewDirectives(findings []*jsv.Object, root string) map[string][]string {
	sourceLines := map[string][]string{}
	reviewsByFile := map[string][]reviewcomment.Comment{}
	for _, finding := range findings {
		ruleID := JSString(finding.Get("ruleId"))
		file, isString := finding.Get("file").(string)
		line, isNumber := finding.Int("line")
		if !isString || !isNumber || line < 1 || reviewProtectedRules[ruleID] {
			continue
		}
		reviews, seen := reviewsByFile[file]
		if !seen {
			reviews = e.readReviews(root, file, sourceLines)
			reviewsByFile[file] = reviews
		}
		for _, review := range reviews {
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
	jskit.SortStable(findings, func(left, right *jsv.Object) int {
		if order := jskit.LocaleCompare(text(left, "file"), text(right, "file")); order != 0 {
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

func sign(value float64) int {
	if value < 0 {
		return -1
	}
	if value > 0 {
		return 1
	}
	return 0
}
