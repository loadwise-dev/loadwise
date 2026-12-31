package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// HTTrack stamps the source URL at both ends of the page. The timestamps may differ.
const mirrorComment = `<!-- Mirrored from ([^\s<>]+) by HTTrack Website Copier/[\d.x]+ [^<>\r\n]+ GMT -->`

var mirrorStart = regexp.MustCompile(`^<html(?:\s[^>]*)?>\s*` + mirrorComment + `\s*<head\b`)
var mirrorEnd = regexp.MustCompile(`</body>\s*` + mirrorComment + `\s*</html>\s*$`)

func mirroredHTML(document *template.MarkupDocument) bool {
	text := document.Text
	if !strings.Contains(text[:min(len(text), generatorHeaderBytes)], "HTTrack Website Copier/") ||
		len(document.Roots) != 1 || document.Roots[0].TagName != "html" {
		return false
	}
	root := document.Roots[0]
	start := mirrorStart.FindStringSubmatch(template.TextFrom(document, root.Line, root.Column))
	if start == nil {
		return false
	}
	end := mirrorEnd.FindStringSubmatch(text[max(0, len(text)-generatorHeaderBytes):])
	return end != nil && start[1] == end[1] && !editablePageSource(text)
}
