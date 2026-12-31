package text

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// SecurityOutput is printSourceReport, the security checker's report: what it prints for result, and the signals
// reportTextFindings sends for a text report.
func SecurityOutput(result *jsv.Object, options SourceOptions) (string, Signals) {
	var out output
	findings := findingsOf(result)
	switch {
	case options.Format == "json":
		out.line(stringifyReport(result, options.Watch))
	case options.Format != "text":
		var coverage *jsv.Object
		if options.Incomplete != "" {
			coverage = jsv.NewObject(jsv.Member{Key: "status", Value: "incomplete"}, jsv.Member{Key: "reason", Value: options.Incomplete})
		}
		renderStructured(&out, options, result, coverage)
	case options.ChangedLines:
		printChangedFindings(findings, options, dismissCommentPrefix, needsFixReview, out.safe)
	default:
		printSecuritySummary(result, findings, options, out.safe)
	}
	if options.Format != "text" {
		return out.String(), Signals{}
	}
	if options.Baseline != nil {
		out.lines(BaselineNoteLines(*options.Baseline), out.line)
	}
	if note := warningNote(findings); note != "" && !options.ChangedLines {
		out.line(note)
	}
	return out.String(), textSignals(findings, options.ReviewPlace)
}

func printSecuritySummary(result *jsv.Object, findings []*jsv.Object, options SourceOptions, print func(string)) {
	PrintFindingSections(findings, options.IncludeContextual, func(shown []*jsv.Object) {
		printFindings(shown, options.FixCommand, print)
	}, print)
	print(checkedSummary(result, findings, options.FailOn))
	printReportNotes(result, options.IncludeContextual, print)
	printFixAll(findings, options.FixCommand, needsFixReview, print)
}

// Env files, Dockerfiles and compose files comment with #; source files with //.
var hashCommentFile = regexp.MustCompile(`(?i)(?:^|/)(?:\.env[^/]*|[^/]*Dockerfile[^/]*|[^/]*\.ya?ml)$`)

func dismissCommentPrefix(finding *jsv.Object) string {
	file, _ := finding.Get("file").(string)
	if hashCommentFile.MatchString(strings.ReplaceAll(file, `\`, "/")) {
		return "#"
	}
	return "//"
}
