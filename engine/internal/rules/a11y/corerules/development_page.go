package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var pageTitle = regexp.MustCompile(`(?i)<title[^<>]*>([^<]*)</title>`)

// "Typing Test Page" can be a product and "Jane Doe - Dev" a person's own site, so the folder must agree with the title.
// Visitors open the published examples of a library, so a title that ends in Dev is not enough there.
var testPageTitle = regexp.MustCompile(`(?i)(?:^|\s)(?:dev|development|test) page$`)
var trialFolder = regexp.MustCompile(`(?i)(?:^|/)(?:dev|examples?)/`)
var developmentTitle = regexp.MustCompile(`(?i)(?:^|\s[-–|:]\s*)dev$`)
var developmentFolder = regexp.MustCompile(`(?i)(?:^|/)dev/`)

// developmentPageReason says why only the people who develop the project open this page, or "".
func developmentPageReason(context *RuleContext) string {
	document, path := context.Document, projectPath(context)
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) ||
		!trialFolder.MatchString(path) || documentationPath.MatchString(path) {
		return ""
	}
	match := pageTitle.FindStringSubmatch(document.Text)
	if match == nil {
		return ""
	}
	title := strings.TrimSpace(match[1])
	if testPageTitle.MatchString(title) || developmentTitle.MatchString(title) && developmentFolder.MatchString(path) {
		return "The title calls this a development or test page, and its folder is for development or examples."
	}
	return ""
}
