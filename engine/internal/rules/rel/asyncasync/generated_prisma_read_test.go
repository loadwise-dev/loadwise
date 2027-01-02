package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDiscardedGeneratedPrismaRead(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json":       "{}",
		"other/package.json": "{}",
		"prisma/schema.prisma": `generator client {
  provider = "prisma-client"
  output = "../generated/prisma"
}
generator reporting {
  provider = "prisma-client"
  output = "../src/reporting/db"
}
generator sibling {
  provider = "prisma-client"
  output = "../other/generated/prisma"
}
generator legacy {
  provider = "prisma-client-js"
  output = "../src/legacy"
}
model User {
  id Int @id
}`,
		"database.ts": `import { PrismaClient as Base } from './generated/prisma/client';
import { PrismaClient as Other } from './other/generated/prisma/client';
import { PrismaClient as Stale } from './old/generated/prisma/client';
import { PrismaClient as Reporting } from './src/reporting/db/client';
import { PrismaClient as Legacy } from './src/legacy/client';
import { PrismaClient as Unconfigured } from './src/unconfigured/db/client';
export class ReportingDatabase extends Reporting {}
export class LegacyDatabase extends Legacy {}
export class UnconfiguredDatabase extends Unconfigured {}
export class ForeignDatabase extends Other {}
export class StaleDatabase extends Stale {}
export class Database extends Base {}
export class Mock extends Base { user = { findMany: async () => [] }; }`,
		"use.ts": `import { Database, ForeignDatabase, StaleDatabase, Mock, ReportingDatabase, LegacyDatabase, UnconfiguredDatabase } from './database';
export class Service {
  constructor(private readonly db: Database, private readonly mock: Mock,
    private readonly reporting: ReportingDatabase, private readonly legacy: LegacyDatabase,
    private readonly unconfigured: UnconfiguredDatabase,
    private readonly other: ForeignDatabase, private readonly stale: StaleDatabase) {}
  async list() { const rows = await this.db.user.findMany(); return rows; }
  async update() { const rows = await this.list(); return rows.length; }
  async unknown() { await this.db.missing.findMany(); }
  async guarded() { try { await this.db.user.findMany(); } catch {} }
  async local() { await this.mock.user.findMany(); }
  async foreign() { await this.other.user.findMany(); }
  async old() { await this.stale.user.findMany(); }
  async report() { await this.reporting.user.findMany(); }
  async deprecated() { await this.legacy.user.findMany(); }
  async unrelated() { await this.unconfigured.user.findMany(); }
  async lazy() { this.db.user.findMany(); }
  async run() {
    this.update();
    this.unknown();
    this.guarded();
    this.local();
    this.foreign();
    this.old();
    this.report();
    this.deprecated();
    this.unrelated();
    this.lazy();
    await this.update();
    this.update().catch(() => {});
  }
}`,
	})
	file := project.File(t, "use.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly}
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.DiscardedRejection {
				confirmed = append(confirmed, context.NodeText(report.Node))
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"this.update()", "this.report()"}) {
			t.Errorf("proofOnly=%v confirmed %v, want only this.update() and this.report()", proofOnly, confirmed)
		}
	}
}
