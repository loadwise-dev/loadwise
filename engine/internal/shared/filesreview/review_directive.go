package filesreview

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesinjection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// `# loadwise-reviewed <rule-id> -- reason` on the line above a finding, or at the end of its line,
// for the files whose comments start with # (env files, Dockerfiles, compose files). Jenkinsfiles
// (Groovy), Terraform and Pug files also accept `//` comments.
var hashDirective = jsre.MustCompile(`#[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$`, "")
var hashOrSlashDirective = jsre.MustCompile(`(?:#|\/\/)[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$`, "")
var hashComment = jsre.MustCompile(`^[\t ]*#`, "")
var hashOrSlashComment = jsre.MustCompile(`^[\t ]*(?:#|\/\/)`, "")
var pugFile = jsre.MustCompile(`\.(?:pug|jade)$`, "i")
var scriptFileName = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")

// ReviewLookup is ReviewLookup: the reviewed reason of one finding, looked up by its line and rule id. nil is
// `undefined`.
type ReviewLookup func(line int, ruleID string) *string

type commentSyntax struct {
	directive         *jsre.Regexp
	standaloneComment *jsre.Regexp
	slashComments     bool
}

var hashComments = commentSyntax{directive: hashDirective, standaloneComment: hashComment}
var hashOrSlashComments = commentSyntax{directive: hashOrSlashDirective, standaloneComment: hashOrSlashComment, slashComments: true}

// insideQuotedValue reads bytes; `end` is a byte offset. Every character it tests is ASCII, so the byte walk agrees
// with the UTF-16 one.
func insideQuotedValue(line string, end int, slashComments bool) bool {
	var quote byte
	for index := 0; index < end; index++ {
		character := line[index]
		if quote != 0 {
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		} else if character == '"' || character == '\'' {
			quote = character
		} else if character == '#' || (slashComments && character == '/' && index+1 < len(line) && line[index+1] == '/') {
			break
		}
	}
	return quote != 0
}

// directiveFor returns nil for `undefined`.
func directiveFor(line *string, ruleID string, syntax commentSyntax) *string {
	if line == nil {
		return nil
	}
	match := syntax.directive.Exec(*line)
	if match != nil && insideQuotedValue(*line, match.Index, syntax.slashComments) {
		return nil
	}
	if match != nil && match.Groups[1] == ruleID {
		reason := jskit.TrimEnd(match.Groups[2])
		return &reason
	}
	return nil
}

// lineAt is `lines[index]`: nil outside the array.
func lineAt(lines []string, index int) *string {
	if index < 0 || index >= len(lines) {
		return nil
	}
	return &lines[index]
}

// reviewedReason is reviewedReason of the TS file: `lines` are the file's lines; `lineNumber` is 1-based. Returns the
// contextual reason or nil.
func reviewedReason(lines []string, lineNumber int, ruleID string, syntax commentSyntax) *string {
	var reason *string
	if previous := lineAt(lines, lineNumber-2); previous != nil && syntax.standaloneComment.Test(*previous) {
		reason = directiveFor(previous, ruleID, syntax)
	}
	if reason == nil {
		reason = directiveFor(lineAt(lines, lineNumber-1), ruleID, syntax)
	}
	if reason == nil || *reason == "" {
		return reason
	}
	text := "Reviewed in source: " + *reason
	return &text
}

// FileReviewReason is fileReviewReason; nil is `undefined`.
func FileReviewReason(file string, text string) ReviewLookup {
	if !strings.Contains(text, "loadwise-reviewed") {
		return nil
	}
	if scriptFileName.Test(file) {
		// ts.createSourceFile falls back to TS for a name the regex accepts and the compiler does not know (`.mtsx`).
		scriptKind := core.GetScriptKindFromFileName(file)
		if scriptKind == core.ScriptKindUnknown {
			scriptKind = core.ScriptKindTS
		}
		parseName := tspath.GetNormalizedAbsolutePath(file, "/")
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: parseName, Path: tspath.Path(parseName)}, text, scriptKind)
		reviews := reviewcomment.Directives(source)
		return func(line int, ruleID string) *string {
			reason := requestnode.ReviewedReasonIn(reviews, line-1, ruleID)
			if reason == "" {
				return nil
			}
			return &reason
		}
	}
	hashReason := hashReviewReason(file, text)
	if !reviewcomment.IsMarkupFile(file) {
		return hashReason
	}
	reviews := reviewcomment.OnlyDirectives(reviewcomment.InMarkupFile(file, text))
	return func(line int, ruleID string) *string {
		if review := reviewcomment.Covering(reviews, line, ruleID); review != nil {
			reason := "Reviewed in source: " + review.Reason
			return &reason
		}
		return hashReason(line, ruleID)
	}
}

func hashReviewReason(file, text string) ReviewLookup {
	lines := jskit.SplitLines(text)
	syntax := hashComments
	if filesindex.IsJenkinsfile(file) || filesinjection.IsTerraformFile(file) || pugFile.Test(file) {
		syntax = hashOrSlashComments
	}
	return func(line int, ruleID string) *string {
		return reviewedReason(lines, line, ruleID, syntax)
	}
}
