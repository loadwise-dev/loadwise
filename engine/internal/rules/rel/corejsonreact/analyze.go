// Port of lib/reliability/analyze.ts.
package corejsonreact

import (
	"unicode/utf8"

	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

var (
	errorOptionsCache          = rule.NewKey[bool]("R-rel-core-json-react.errorOptionsCache")
	defaultLibraryPattern      = jsre.MustCompile(`(?:^|[/\\])lib\.es(\d{4}|next)\.full\.d\.ts$`, "i")
	errorOptionsLibraryPattern = jsre.MustCompile(`(?:^|[/\\])lib\.es2022\.error\.d\.ts$`, "i")
)

// Non-Unicode JS /i never folds non-ASCII letters such as İ onto ASCII.
// Only the library name is constrained, not its parent directories.
func libraryMatch(pattern *jsre.Regexp, filename string) *jsre.Match {
	match := pattern.Exec(filename)
	if match != nil {
		for _, letter := range match.Groups[0] {
			if letter >= utf8.RuneSelf {
				return nil
			}
		}
	}
	return match
}

func isModernDefaultLibrary(filename string) bool {
	match := libraryMatch(defaultLibraryPattern, filename)
	if match == nil {
		return false
	}
	edition := match.Groups[1]
	if jskit.ToLowerCase(edition) == "next" {
		return true
	}
	year, numeric := jskit.ToNumber(edition)
	return numeric && year >= 2022
}

func supportsErrorOptions(context *rule.Context) bool {
	return errorOptionsCache.InProgram(context.Program, func() bool {
		options := context.Program.Options
		files := context.Program.TS.SourceFiles()
		modernTarget := options.Target >= core.ScriptTargetES2022
		// The native AST has no languageVersion. Its automatically selected full library identifies the default target.
		if options.Target == core.ScriptTargetNone && options.ConfigFilePath != "" && options.Lib == nil {
			for _, file := range files {
				if isModernDefaultLibrary(file.FileName()) {
					modernTarget = true
					break
				}
			}
		}
		if !modernTarget {
			return false
		}
		for _, file := range files {
			if libraryMatch(errorOptionsLibraryPattern, file.FileName()) != nil {
				return true
			}
		}
		return false
	})
}

// AnalyzeFile runs the registered reliability checks in the foundation analyzer's order.
// Each analyzer returns its own findings, even when the source pass shares a program.
func AnalyzeFile(context *rule.Context) []*rule.Finding {
	const pillar = "reliability"
	reliability := rule.NewContext(context.Scan, context.Program, context.File, pillar)
	rule.AnalyzerFor(pillar).AnalyzeFile(reliability)
	return reliability.Findings()
}
