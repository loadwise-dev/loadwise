package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPromiseAllOnlyAdoptsMappedResults(t *testing.T) {
	const source = `
const urls = ["/jobs/1", "/jobs/2"]
const frozen: readonly string[] = urls
const pair = ["/jobs/1", "/jobs/2"] as const
declare const unknownJobs: any
const borrowed: Pick<string[], "map"> = { map: () => [] }
declare const mixed: string[] | typeof borrowed
class Skipped extends Array<string> {
  override map: string[]["map"] = () => []
}
const deferred = {
  map(run: (url: string) => Promise<Response>) {
    return urls.map(url => () => run(url))
  }
}
const recovered = {
  map(run: (url: string) => Promise<Response>) {
    return urls.map(url => run(url).catch(() => null))
  }
}
async function loadNow() {
  await Promise.all(urls.map(async url => fetch(url)))
}
async function loadReadonly() {
  await Promise.all(frozen["map"](async url => fetch(url)))
}
async function loadPair() {
  await Promise.all(pair.map(async url => fetch(url)))
}
async function untyped() {
  await Promise.all(unknownJobs.map(async (url: string) => fetch(url)))
}
async function skipped() {
  await Promise.all(new Skipped().map(async url => fetch(url)))
}
async function borrowedSignature() {
  await Promise.all(borrowed.map(async url => fetch(url)))
}
async function mixedReceiver() {
  await Promise.all(mixed.map(async url => fetch(url)))
}
async function prepareJobs() {
  await Promise.all(deferred.map(async url => fetch(url)))
}
async function tolerateMissing() {
  await Promise.all(recovered.map(async url => fetch(url)))
}
async function collectOutcomes() {
  await Promise.all([Promise.allSettled(urls.map(async url => fetch(url)))])
}
async function start() {
  loadNow()
  loadReadonly()
  loadPair()
  untyped()
  skipped()
  borrowedSignature()
  mixedReceiver()
  prepareJobs()
  tolerateMissing()
  collectOutcomes()
}`
	project := testprogram.New(t, map[string]string{"jobs.ts": source})
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "jobs.ts"), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly}
		var confirmed, contextual []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" {
				confirmed = append(confirmed, context.NodeText(report.Node))
			} else {
				contextual = append(contextual, context.NodeText(report.Node))
			}
		}
		for _, node := range tsx.Preorder(context.File) {
			if ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"loadNow()", "loadReadonly()", "loadPair()"}) {
			t.Errorf("proofOnly=%t confirmed %q", proofOnly, confirmed)
		}
		var want []string
		if !proofOnly {
			want = []string{"untyped()", "skipped()", "borrowedSignature()", "mixedReceiver()",
				"prepareJobs()", "tolerateMissing()", "collectOutcomes()"}
		}
		if !slices.Equal(contextual, want) {
			t.Errorf("proofOnly=%t contextual %q, want %q", proofOnly, contextual, want)
		}
	}
}
