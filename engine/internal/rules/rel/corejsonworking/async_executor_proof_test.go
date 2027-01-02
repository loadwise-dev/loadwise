package corejsonworking

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestAsyncExecutorProof(t *testing.T) {
	source := `
import { connect } from "missing-broker";
declare const library: { subscribe(): Promise<void>; close(): Promise<void>; fetch(): Promise<Either<Error, string>> };
type Either<Failure, Value> = Failure | Value;
async function safe(): Promise<void> { try { await library.subscribe() } catch {} }
export const unguarded = () => new Promise<void>(async (resolve) => { await library.subscribe(); resolve() });
export const untyped = () => new Promise<void>(async (resolve) => { const client = await connect(); resolve() });
export const caught = () => new Promise<void>(async (resolve, reject) => { try { await library.subscribe(); resolve() } catch (error) { reject(error) } });
export const projectCode = () => new Promise<void>(async (resolve) => { await safe(); resolve() });
export const teardown = () => new Promise<void>(async (resolve) => { await library.close(); resolve() });
export const failureValue = () => new Promise<void>(async (resolve) => { await library.fetch(); resolve() });
export const alreadyResolved = () => new Promise<void>(async resolve => { resolve(); await library.subscribe() });
export const alreadyRejected = () => new Promise<void>(async (_, reject) => { reject(new Error()); await library.subscribe() });
export const earlierFailure = () => new Promise<void>(async resolve => { await library.subscribe(); resolve(); await library.subscribe() });
export const conditional = (ready: boolean) => new Promise<void>(async resolve => { if (ready) resolve(); await library.subscribe() });
export const adopted = (pending: Promise<void>) => new Promise<void>(async resolve => { resolve(pending); await library.subscribe() });
export const mixed = () => new Promise<void>(async resolve => { await safe(); resolve(); await library.subscribe() });
export const throwsLate = () => new Promise<void>(async resolve => { resolve(); throw new Error("lost") });
export const throwsInBlock = () => new Promise<void>(async resolve => { resolve(); { throw new Error("lost") } });`
	want := []int{6, 7, 14, 15, 16}
	for _, proofOnly := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{"service.ts": source})
		file := project.File(t, "service.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{asyncExecutorRule: proofOnly}
		var confirmed []int
		var lateFailures []int
		var lateThrows []int
		for _, finding := range CheckPromiseUsage(context, "service.ts", true) {
			if finding.String("confidenceReason") == evidence.StrandedExecutor {
				confirmed = append(confirmed, finding.Line())
			} else if proofOnly {
				t.Errorf("proof-only mode reported an unproven executor at line %d", finding.Line())
			} else if finding.String("contextualReason") != "" {
				lateFailures = append(lateFailures, finding.Line())
			} else if strings.Contains(finding.String("message"), "Throwing after settling") {
				lateThrows = append(lateThrows, finding.Line())
			}
		}
		slices.Sort(lateThrows)
		if !proofOnly && !slices.Equal(lateThrows, []int{18, 19}) {
			t.Errorf("late throws %v, want both ignored rejections without a pending-caller claim", lateThrows)
		}
		slices.Sort(lateFailures)
		if !proofOnly && !slices.Equal(lateFailures, []int{12, 13}) {
			t.Errorf("contextual lines %v, want both already-settled executors", lateFailures)
		}
		slices.Sort(confirmed)
		if !slices.Equal(confirmed, want) {
			t.Errorf("proofOnly=%t confirmed lines %v, want %v", proofOnly, confirmed, want)
		}
	}
}

// An untyped callee proves a library call only when a package made it.
func TestAsyncExecutorUntypedCalls(t *testing.T) {
	for _, test := range []struct {
		name, file, source string
		proven             bool
	}{
		{"package import", "service.ts", `import { load } from "missing-package"; export const run = () => new Promise<void>(async (resolve) => { await load(); resolve() })`, true},
		{"package client", "service.ts", `import { connect } from "missing-package"; async function open() { const client = connect(); return client } export const run = () => new Promise<void>(async (resolve) => { const client = await open(); await client.send(); resolve() })`, true},
		{"required package", "service.js", `const { load } = require("missing-package"); export const run = () => new Promise(async (resolve) => { await load(); resolve() })`, true},
		{"handled failure", "service.ts", `import axios from "missing-package"; export const run = () => new Promise<any>(async (resolve) => { resolve(await axios.get("/a").catch(() => null)) })`, false},
		{"handled before a later step", "service.ts", `import axios from "missing-package"; export const run = () => new Promise<any>(async (resolve) => { resolve(await axios.get("/a").catch(() => null).then(String)) })`, false},
		{"second handler of then", "service.ts", `import axios from "missing-package"; export const run = () => new Promise<any>(async (resolve) => { resolve(await axios.get("/a").then(String, () => null)) })`, false},
		{"then without a failure handler", "service.ts", `import axios from "missing-package"; export const run = () => new Promise<any>(async (resolve) => { resolve(await axios.get("/a").then(String)) })`, true},
		{"handler that throws again", "service.ts", `import axios from "missing-package"; export const run = () => new Promise<any>(async (resolve) => { resolve(await axios.get("/a").catch((error: any) => { console.error(error); throw error })) })`, true},
		{"untyped parameter", "service.ts", `export const run = (load) => new Promise<void>(async (resolve) => { await load(); resolve() })`, false},
		{"member of this", "service.js", `export class Store { read() { return new Promise(async (resolve) => { await this.load(); resolve() }) } }`, false},
		{"relative import", "service.ts", `import { load } from "./missing"; export const run = () => new Promise<void>(async (resolve) => { await load(); resolve() })`, false},
		{"aliased import", "service.ts", `import { load } from "@app/missing"; export const run = () => new Promise<void>(async (resolve) => { await load(); resolve() })`, false},
	} {
		project := testprogram.New(t, map[string]string{
			test.file: test.source,
		}, func(options *core.CompilerOptions) {
			options.Paths = collections.NewOrderedMapWithSizeHint[string, []string](1)
			options.Paths.Set("@app/*", []string{"./src/*"})
		})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, test.file), "rel")
		proven := slices.ContainsFunc(CheckPromiseUsage(context, test.file, true), func(finding *rule.Finding) bool {
			return finding.String("confidenceReason") == evidence.StrandedExecutor
		})
		if proven != test.proven {
			t.Errorf("%s: proven=%t, want %t", test.name, proven, test.proven)
		}
	}
}
