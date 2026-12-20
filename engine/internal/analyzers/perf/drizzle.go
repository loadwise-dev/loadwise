package perf

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var drizzlePrograms = rule.NewKey[bool]("perf.drizzle-programs")
var drizzleImport = jsre.MustCompile(`['"]drizzle-orm(?:\/[^'"]*)?['"]`, "")

// IncludesDrizzle shares the program-wide guard of the three Drizzle checks.
// Without installed types a project import is sufficient, as in analyze.ts.
func IncludesDrizzle(context *rule.Context) bool {
	return drizzlePrograms.InProgram(context.Program, func() bool {
		for _, source := range context.Program.TS.GetSourceFiles() {
			if strings.Contains(system.NormalizeSlashes(source.FileName()), "/node_modules/drizzle-orm/") {
				return true
			}
			if !source.IsDeclarationFile && strings.Contains(source.Text(), "drizzle-orm") && drizzleImport.Test(source.Text()) {
				return true
			}
		}
		return false
	})
}
