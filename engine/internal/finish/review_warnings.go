package finish

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// CheckUnusedSource includes files with no findings when the caller explicitly
// requested an audit. Nested dismissal files may be absent from Git's listing.
func (d *Dismissals) CheckUnusedSource(file, contents string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadDirectory(d.env.Path.Dirname(file))
	if !d.Editor && strings.Contains(contents, "loadwise-reviewed") {
		d.warnInvalidReview(file)
	}
}

// warnInvalidReview runs under the scan's dismissal lock. Consult the syntax
// tree before warning about apparent comments inside e.g. template literals.
func (d *Dismissals) warnInvalidReview(file string) {
	if d.reviewChecked[file] {
		return
	}
	d.reviewChecked[file] = true
	kind, ok := d.env.reviewScriptKind(file)
	if !ok {
		return
	}
	contents, ok := d.env.Sources.Read(file)
	if !ok || !strings.Contains(contents, "loadwise-reviewed") {
		return
	}
	contents = strings.TrimPrefix(contents, "\uFEFF")
	var tree *ast.SourceFile
	offset := 0
	for index, rawLine := range strings.Split(contents, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if warning := d.invalidReviewWarning(line); warning != "" {
			if tree == nil {
				tree = d.env.reviewTree(file, contents, kind)
			}
			if isLineComment(tree, offset+strings.Index(line, "//")) {
				relative := d.env.RelativePosix(d.env.Cwd, file)
				d.warnings = append(d.warnings, fmt.Sprintf("%s:%d: %s", relative, index+1, warning))
			}
		}
		offset += len(rawLine) + 1
	}
}

func (d *Dismissals) invalidReviewWarning(line string) string {
	body, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), "//")
	if !ok || !strings.Contains(body, "loadwise-reviewed") {
		return ""
	}
	words := strings.Fields(body)
	if len(words) == 0 || words[0] != "loadwise-reviewed" {
		return ""
	}
	if len(words) > 1 {
		rule := words[1]
		if _, known := rules().ByRule[rule]; !known && (d.IsProjectRule == nil || !d.IsProjectRule(rule)) {
			return fmt.Sprintf("Unknown rule %q in loadwise-reviewed comment.", rule) + system.DidYouMean(rule, slices.Sorted(maps.Keys(rules().ByRule)))
		}
		if len(words) == 2 || len(words) == 3 && words[2] == "--" {
			return fmt.Sprintf("loadwise-reviewed needs a reason. Use // loadwise-reviewed %s -- <reason> above the finding.", rule)
		}
	}
	if reviewDirective.Exec(line) == nil {
		return "Invalid review comment. Use // loadwise-reviewed <rule-id> -- <reason> above the finding."
	}
	return ""
}
