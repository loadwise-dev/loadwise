package coreresource

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestQueryRunnerMethodForms(t *testing.T) {
	const filename = "runner.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/typeorm/index.d.ts": `
export interface QueryRunner { connect(): Promise<void>; release(): Promise<void> }
export interface DataSource { createQueryRunner(): QueryRunner }
`,
		filename: `import type { DataSource } from "typeorm";
declare const source: DataSource;
async function leak() {
  const runner = source["createQueryRunner"]();
  await runner.connect();
}
async function managed() {
  const runner = source["createQueryRunner"]();
  try { await runner.connect(); } finally { await runner.release(); }
}
async function unrelated() {
  const fake = { createQueryRunner() { return { connect() {} }; } };
  const runner = fake['createQueryRunner']();
  await runner.connect();
}
async function dynamic(method: 'createQueryRunner') {
  const runner = source[method]();
  await runner.connect();
}
`,
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "rel")
	CheckAcquisitions(context)
	var lines []int
	for _, finding := range context.Findings() {
		if finding.RuleID() == "query-runner-not-released" {
			lines = append(lines, finding.Line())
		}
	}
	if want := []int{4}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
