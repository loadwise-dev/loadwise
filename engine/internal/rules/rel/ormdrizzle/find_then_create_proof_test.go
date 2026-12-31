package ormdrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const proofSchema = `
datasource db {
  provider = "postgresql"
}
model User {
  id    Int    @id
  email String @unique
  name  String
}
`

// programFS lets the schema readers find the scan the file system belongs to.
type programFS struct {
	vfs.FS
	program *rule.Program
}

func (files *programFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *programFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func TestFindThenCreateProof(t *testing.T) {
	for _, test := range []struct {
		name, source string
		proven       bool
	}{
		{"unguarded", `const found = await prisma.user.findFirst({ where: { name } }); if (!found) await prisma.user.create({ data: { name } })`, true},
		{"unique key", `const found = await prisma.user.findFirst({ where: { email } }); if (!found) await prisma.user.create({ data: { email } })`, false},
		{"newest row", `const found = await prisma.user.findFirst({ where: { name }, orderBy: { id: "desc" } }); if (!found) await prisma.user.create({ data: { name } })`, false},
		{"locked", `await withLock(name, async () => null); const found = await prisma.user.findFirst({ where: { name } }); if (!found) await prisma.user.create({ data: { name } })`, false},
		{"serializable", `await prisma.$transaction(async () => { const found = await prisma.user.findFirst({ where: { name } }); if (!found) await prisma.user.create({ data: { name } }) }, { isolationLevel: "Serializable" })`, false},
		{"duplicate caught", `const found = await prisma.user.findFirst({ where: { name } }); if (!found) { try { await prisma.user.create({ data: { name } }) } catch (error) { if ((error as { code: string }).code !== "P2002") throw error } }`, false},
	} {
		for _, proofOnly := range []bool{false, true} {
			project := testprogram.New(t, map[string]string{
				"prisma/schema.prisma": proofSchema,
				"package.json":         `{}`,
				"service.ts": `import { PrismaClient } from "@prisma/client";
const prisma = new PrismaClient(); declare const name: string; declare const email: string;
declare function withLock(key: string, work: () => Promise<unknown>): Promise<void>;
export async function handler() { ` + test.source + ` }`,
			})
			file := project.File(t, "service.ts")
			project.Engine.FS = &programFS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			context.Scan.ProofOnlyRules = map[string]bool{findThenCreateRuleID: proofOnly}
			confirmed, reported := false, false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reported = true
				confirmed = report.Details != nil && report.Details.String("confidenceReason") == evidence.UnguardedCreate
			}
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					Check(node, context)
				}
			}
			if confirmed != test.proven || (proofOnly && reported != test.proven) {
				t.Errorf("%s proofOnly=%t confirmed=%t reported=%t, want proven %t", test.name, proofOnly, confirmed, reported, test.proven)
			}
		}
	}
}
