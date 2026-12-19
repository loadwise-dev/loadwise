package coreboundary

import (
	"encoding/json"

	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/rel"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

const unitID = "R-rel-core-boundary"

func init() {
	emit := func(context *rule.Context, findings []*rule.Finding) {
		for _, finding := range findings {
			context.Emit(finding)
		}
	}
	// A test that calls the TypeScript function itself passes the file name below its project root.
	directFile := func(context *rule.Context) string {
		return context.Scan.RelativeToWorkingDirectory(context.FileName())
	}
	register := func(name string, check func(*rule.Context, string) []*rule.Finding, rules ...string) {
		rule.Register(rule.Entry{
			Hook: rel.HookFile, Name: name, Unit: unitID, Rules: rules,
			File: func(context *rule.Context) {
				emit(context, check(context, rel.RelativeFile(context)))
			},
			Direct: func(context *rule.Context, _ map[string]json.RawMessage) {
				emit(context, check(context, directFile(context)))
			},
		})
	}
	register("boundary-access#checkBoundaryAccess", CheckBoundaryAccess, "unguarded-boundary-access")
	register("child-process#checkChildProcesses", CheckChildProcesses, "child-process-without-error-listener")
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "error-values#checkErrorValues", Unit: unitID,
		Rules: []string{"throw-non-error", "error-rethrown-without-cause", "error-logged-without-stack"},
		File: func(context *rule.Context) {
			// analyze.ts passes the program only when fixes are reviewed.
			emit(context, CheckErrorValues(context, rel.RelativeFile(context), supportsErrorOptions(context.Program), context.Scan.ReviewFixes))
		},
		Direct: func(context *rule.Context, arguments map[string]json.RawMessage) {
			var supportsOptions, hasProgram bool
			_ = json.Unmarshal(arguments["supportsErrorOptions"], &supportsOptions)
			_ = json.Unmarshal(arguments["hasProgram"], &hasProgram)
			emit(context, CheckErrorValues(context, directFile(context), supportsOptions, hasProgram))
		},
	})
	register("crlf-line-split#checkCrlfLineSplit", CheckCrlfLineSplit, "crlf-unsafe-line-split")
	register("client-env-unavailable#checkClientEnvUnavailable", CheckClientEnvUnavailable, "vite-env-missing-prefix", "expo-env-missing-prefix")
}

// The error-values call site in lib/reliability/analyze.ts checks the target and loaded libraries.
var (
	errorOptionsCache   = rule.NewKey[bool]("R-rel-core-boundary.errorOptionsCache")
	defaultLibrary      = jsre.MustCompile(`(?:^|[/\\])lib\.es(\d{4}|next)\.full\.d\.ts$`, "i")
	errorOptionsLibrary = jsre.MustCompile(`(?:^|[/\\])lib\.es2022\.error\.d\.ts$`, "i")
)

func isModernDefaultLibrary(filename string) bool {
	match := defaultLibrary.Exec(filename)
	if match == nil {
		return false
	}
	edition := match.Groups[1]
	year, numeric := jskit.ToNumber(edition)
	return jskit.ToLowerCase(edition) == "next" || (numeric && year >= 2022)
}

func supportsErrorOptions(program *rule.Program) bool {
	return errorOptionsCache.InProgram(program, func() bool {
		options := program.Options
		modernTarget := options.Target >= core.ScriptTargetES2022
		// The native AST has no languageVersion. Its automatically selected full library identifies the default target.
		inferTarget := options.Target == core.ScriptTargetNone && options.ConfigFilePath != "" && options.Lib == nil
		hasErrorOptions := false
		for _, file := range program.TS.SourceFiles() {
			if inferTarget && !modernTarget && isModernDefaultLibrary(file.FileName()) {
				modernTarget = true
			}
			if errorOptionsLibrary.Test(file.FileName()) {
				hasErrorOptions = true
			}
		}
		return modernTarget && hasErrorOptions
	})
}
