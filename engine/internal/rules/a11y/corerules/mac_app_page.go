package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const macAppPageReason = "A macOS view controller beside this page loads it in a web view of the app, where the viewport tag does not control zoom."

var (
	macFramework = regexp.MustCompile(`(?m)^\s*import\s+(?:Cocoa|AppKit)\b`)
	uiFramework  = regexp.MustCompile(`\bUIKit\b|\bos\(iOS\)`)
	loadsWebPage = regexp.MustCompile(`\.(?:loadFileURL|load|loadHTMLString)\(`)
)

// opensInMacApp recognizes the container app that Xcode generates for a Safari extension, and any app laid out like it:
// `Resources/Base.lproj/<page>.html` loaded by the ViewController.swift above the Resources folder.
func opensInMacApp(context *RuleContext) bool {
	fileSystem, page := context.FileSystem, tspath.NormalizePath(context.Document.File)
	if fileSystem == nil || !isAbsolutePath(page) {
		return false
	}
	appDirectory, inBundle := strings.CutSuffix(tspath.GetDirectoryPath(page), "/Resources/Base.lproj")
	if !inBundle {
		return false
	}
	controller, found := fileSystem.ReadFile(tspath.CombinePaths(appDirectory, "ViewController.swift"))
	controller = withoutComments(controller)
	name, isPage := strings.CutSuffix(tspath.GetBaseFileName(page), ".html")
	return found && isPage && macFramework.MatchString(controller) && !uiFramework.MatchString(controller) &&
		strings.Contains(controller, "WKWebView") && loadsWebPage.MatchString(controller) &&
		strings.Contains(controller, `forResource: "`+name+`", withExtension: "html"`)
}
