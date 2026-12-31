package finish

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// CheckUnusedSource includes files with no findings when the caller explicitly
// requested an audit. Nested dismissal files may be absent from Git's listing.
func (d *Dismissals) CheckUnusedSource(file, contents string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadDirectory(d.env.Path.Dirname(file))
	if !d.Editor && strings.Contains(contents, reviewcomment.Marker) {
		d.warnInvalidReview(file)
	}
}

// warnInvalidReviews is warnInvalidReview for several files. Few files hold a review comment, so the texts are searched
// for one together before the files that do are parsed one by one.
func (d *Dismissals) warnInvalidReviews(files []string) {
	marked := make([]bool, len(files))
	parallel.For(len(files), runtime.GOMAXPROCS(0), func(index int) {
		// Nothing writes reviewChecked before every worker is done.
		if d.reviewChecked[files[index]] || !d.env.holdsReviews(files[index]) {
			return
		}
		contents, _ := d.env.Sources.Read(files[index])
		marked[index] = strings.Contains(contents, reviewcomment.Marker)
	})
	for index, file := range files {
		if marked[index] {
			d.warnInvalidReview(file)
		}
		d.reviewChecked[file] = true
	}
}

// warnInvalidReview runs under the scan's dismissal lock. Consult the syntax
// tree before warning about apparent comments inside e.g. template literals.
func (d *Dismissals) warnInvalidReview(file string) {
	if d.reviewChecked[file] {
		return
	}
	d.reviewChecked[file] = true
	if !d.env.holdsReviews(file) {
		return
	}
	contents, ok := d.env.Sources.Read(file)
	if !ok {
		return
	}
	relative := d.env.RelativePosix(d.env.Cwd, file)
	for _, review := range d.env.reviewComments(file, contents) {
		if warning := d.invalidReviewWarning(review); warning != "" {
			d.warnings = append(d.warnings, fmt.Sprintf("%s:%d: %s", relative, review.Line, warning))
		}
	}
}

func (d *Dismissals) invalidReviewWarning(review reviewcomment.Comment) string {
	words := strings.Fields(review.Words)
	if words[0] != reviewcomment.Marker {
		return ""
	}
	if review.Place == reviewcomment.Text {
		return "This review comment is JSX text here, so users see it and it reviews nothing. Use " +
			review.Place.Suggest("<rule-id> -- <reason>") + " above the finding."
	}
	if len(words) > 1 {
		rule := words[1]
		if _, known := rules().ByRule[rule]; !known && (d.IsProjectRule == nil || !d.IsProjectRule(rule)) {
			return fmt.Sprintf("Unknown rule %q in loadwise-reviewed comment.", rule) + system.DidYouMean(rule, slices.Sorted(maps.Keys(rules().ByRule)))
		}
		if len(words) == 2 || len(words) == 3 && words[2] == "--" {
			return "loadwise-reviewed needs a reason. Use " + review.Place.Suggest(rule+" -- <reason>") + " above the finding."
		}
	}
	if review.RuleID == "" {
		return "Invalid review comment. Use " + review.Place.Suggest("<rule-id> -- <reason>") + " above the finding."
	}
	return ""
}
