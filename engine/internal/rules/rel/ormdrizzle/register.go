package ormdrizzle

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

const unitID = "R-rel-orm-drizzle"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/drizzle-write-preflight#checkWritePreflight", Unit: unitID,
		Rules: []string{"drizzle-write-preflight"},
		Guard: includesDrizzle,
		Node:  func(context *rule.Context, call *ast.Node) { CheckWritePreflight(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/upload-limits#check", Unit: unitID,
		Rules: []string{"upload-without-size-limit"},
		Node:  func(context *rule.Context, call *ast.Node) { UploadLimitsCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/find-then-create#check", Unit: unitID,
		Rules: []string{"find-then-create-race"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/mongodb-uncast-id#check", Unit: unitID,
		Rules: []string{"mongodb-uncast-id"},
		Node:  func(context *rule.Context, call *ast.Node) { MongodbUncastIdCheck(call, context) },
	})
}

var drizzlePrograms = rule.NewKey[bool]("R-rel-orm-drizzle.drizzlePrograms")
var drizzleImport = jsre.MustCompile(`['"]drizzle-orm(?:\/[^'"]*)?['"]`, "")

// includesDrizzle is includesDrizzle of lib/performance/analyze.ts, the guard `checkDrizzle` of checkWritePreflight: a
// program with a signature declared inside drizzle-orm, or a project import of it. Cached per program. It is a copy of
// the unexported guard of the entry "orm/drizzle#checkDrizzleCall" (R-perf-request-sequelize).
// TODO(R-perf-request-sequelize): export the guard and call it here.
func includesDrizzle(context *rule.Context) bool {
	return drizzlePrograms.InProgram(context.Program, func() bool {
		for _, source := range context.Program.TS.GetSourceFiles() {
			if strings.Contains(system.NormalizeSlashes(source.FileName()), "/node_modules/drizzle-orm/") ||
				(!source.IsDeclarationFile && drizzleImport.Test(source.Text())) {
				return true
			}
		}
		return false
	})
}
