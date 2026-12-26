package sharedmisc

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// A hand-written line stays far below this; minifiers join a whole bundle into a few lines of hundreds of kilobytes.
// Such a line also ends many statements and blocks, which a long run of invalid characters or one expression does not.
const (
	minifiedBundleLineBytes  = 10000
	minifiedBundleStatements = 100
)

// A build, dist or vendor folder below a web root holds files the site serves as built, wherever the manifest sits.
var webRootOutputPattern = jsre.MustCompile(
	`(?:^|\/)(?:public|static|wwwroot|htdocs|web)\/(?:[^/]+\/)*(?:build|dist|vendor|bundles?)\/`, "i")

// IsMinifiedBundle reports whether a source file is a built bundle rather than code the project writes: a vendored or
// minified name, an output folder under a web root, or a line far longer than anyone types. `relative` is the path
// from the scanned folder, so folders above the checkout do not count.
func IsMinifiedBundle(relative string, text string) bool {
	normalized := normalizeSlashes(relative)
	return IsVendoredMinified(normalized) || webRootOutputPattern.Test(normalized) || hasMinifiedBundleLine(text)
}

func hasMinifiedBundleLine(text string) bool {
	for len(text) > minifiedBundleLineBytes {
		line, rest, _ := strings.Cut(text, "\n")
		if len(line) > minifiedBundleLineBytes && endsManyStatements(line) {
			return true
		}
		text = rest
	}
	return false
}

func endsManyStatements(line string) bool {
	return strings.Count(line, ";")+strings.Count(line, "}") >= minifiedBundleStatements
}
