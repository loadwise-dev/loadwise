package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	handoffBundleReason  = "The README of this folder says it is a Claude Design handoff bundle, a prototype to recreate rather than to ship."
	officeFunctionReason = "Office loads this empty function file without showing it, so there is no text to pronounce."
)

var functionFileName = regexp.MustCompile(`(?i)(?:^|/)(?:commands|functions|function-file)\.html?$`)
var officeScript = regexp.MustCompile(`(?i)<script\s[^<>]*/office(?:\.debug)?\.js["']`)
var emptyBody = regexp.MustCompile(`(?is)<body\b[^<>]*>(?:\s|<!--.*?-->)*</body\s*>`)

// isOfficeFunctionFile: an add-in's command page only registers functions for the ribbon to call.
func isOfficeFunctionFile(document *template.MarkupDocument) bool {
	return functionFileName.MatchString(tspath.NormalizePath(document.File)) &&
		officeScript.MatchString(document.Text) && emptyBody.MatchString(document.Text)
}

// The export states what it is in the first lines of its own README. A project that only tells where its design came
// from words it differently.
var handoffStatement = regexp.MustCompile(`(?m)^This is a \**handoff bundle\** from Claude Design \(claude\.ai/design\)`)

const bundlePages = "/project/"

// isHandoffBundlePage looks for the export's README beside the `project` folder that holds its pages.
func isHandoffBundlePage(context *RuleContext) bool {
	root := projectRoot(context)
	path, inside := strings.CutPrefix(tspath.NormalizePath(context.Document.File), root)
	if root == "" || !inside {
		return false
	}
	for end := strings.Index(path, bundlePages); end >= 0; {
		readme, err := system.ReadBoundedSource(context.FileSystem, root+path[:end]+"/README.md", "Bundle note")
		if err == nil && handoffStatement.MatchString(readme) {
			return true
		}
		next := strings.Index(path[end+1:], bundlePages)
		if next < 0 {
			break
		}
		end += 1 + next
	}
	return false
}
