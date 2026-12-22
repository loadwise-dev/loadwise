// Port of lib/security/request-forgery/zip-slip.ts.
package requestforgeryrootcookie

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// ruleId of zip-slip.ts.
const zipSlipRuleId = "zip-slip-extraction"

// message of zip-slip.ts.
const zipSlipMessage = "This archive entry name is joined into a write path without a containment check. Resolve the path and skip entries that leave the destination directory."

var fsModules = map[string]bool{"fs": true, "fs/promises": true, "fs-extra": true, "graceful-fs": true}
var destinationSecond = map[string]bool{"copyFile": true, "rename": true, "symlink": true, "link": true}
var writeFunctions = map[string]bool{
	"copyFile":          true,
	"rename":            true,
	"symlink":           true,
	"link":              true,
	"open":              true,
	"outputJson":        true,
	"outputJSON":        true,
	"appendFile":        true,
	"createWriteStream": true,
	"ensureDir":         true,
	"ensureFile":        true,
	"mkdir":             true,
	"mkdirp":            true,
	"mkdirs":            true,
	"outputFile":        true,
	"writeFile":         true,
}

var writeFlagsPattern = jsre.MustCompile(`^(?:[wa]|r[s]?\+)`, "")

func baseWriteName(name string) string {
	if strings.HasSuffix(name, "Sync") {
		return name[:len(name)-4]
	}
	return name
}

// CheckArchiveWrite is checkArchiveWrite of zip-slip.ts.
func CheckArchiveWrite(call *ast.Node, context *model.SecurityRuleContext) {
	if len(astkit.Arguments(call)) == 0 {
		return
	}
	callee := strip(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) && !writeFunctions[baseWriteName(callee.Name().Text())] {
		return
	}
	library := context.LibraryCall(call)
	rawName, hasName := libraryMember(library)
	writeName := ""
	if hasName {
		writeName = baseWriteName(rawName)
	}
	if library == nil || library.Module == nil || !fsModules[*library.Module] || !hasName || !writeFunctions[writeName] {
		return
	}
	if writeName == "open" {
		flags := strip(argumentAt(call, 1))
		if flags == nil || !ast.IsStringLiteralLike(flags) || !writeFlagsPattern.Test(flags.Text()) {
			return
		}
	}
	destinationIndex := 0
	if destinationSecond[writeName] {
		destinationIndex = 1
	}
	target := argumentAt(call, destinationIndex)
	if target == nil {
		return
	}
	trace := context.Taint.Trace(target, model.SinkKindArchivePath, nil)
	if trace == nil {
		return
	}
	if queryloopsguard.IsContainedPath(call, target, context) {
		return
	}
	reason, _ := secmisc.HopReason(*trace)
	context.Report(call, zipSlipRuleId, zipSlipMessage, reason, rule.NewObject().Set("taint", trace))
}
