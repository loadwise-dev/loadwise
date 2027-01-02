package ormdrizzle

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestCreatePrefilter(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json":         "{}",
		"prisma/schema.prisma": proofSchema,
		"node_modules/mongoose/index.d.ts": `export interface Model {
			findOne(query: object): Promise<unknown>;
			create(data: object): Promise<unknown>;
		}`,
		"service.ts": `import { PrismaClient } from "@prisma/client";
import type { Model } from "mongoose";
const prisma = new PrismaClient();
export async function register(name: string, payload: object, users: Model) {
  const found = await prisma.user.findFirst({where: {name}});
  if (!found) await prisma.user.create({data: ({name} as const)});
  const existing = await users.findOne({name});
  if (!existing) await users.create({name});
  if (!found) {
    await prisma.user.create();
    await prisma.user.create(payload);
    await prisma.user.create({data: {}});
    await prisma.user.create({data: payload});
    await prisma.user.create({data: {name}, ...payload});
    await prisma.user.create({data: {...payload}});
  }
}`,
	})
	file := project.File(t, "service.ts")
	project.Engine.FS = &programFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	for _, proofOnly := range []bool{true, false} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{findThenCreateRuleID: proofOnly}
		var reports []string
		context.Reporter = func(context *rule.Context, report rule.Report) {
			reports = append(reports, context.NodeText(report.Node.Parent.Parent))
			confirmed := report.Details != nil && report.Details.String("confidenceReason") == evidence.UnguardedCreate
			if confirmed != (len(reports) == 1) {
				t.Errorf("unexpected confidence for %s", reports[len(reports)-1])
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				Check(node, context)
			}
		}
		want := []string{"prisma.user.create({data: ({name} as const)})"}
		if !proofOnly {
			want = append(want, "users.create({name})")
		}
		if !slices.Equal(reports, want) {
			t.Errorf("proofOnly=%v reports %v, want %v", proofOnly, reports, want)
		}
	}
}
