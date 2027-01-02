package requestnode

import (
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestWrappedCallerAliases(t *testing.T) {
	rename := renamedPattern("load")
	for _, sample := range []struct {
		source string
		alias  bool
	}{
		{"const run = load!; run(ids)", true},
		{"const run = load satisfies Loader; run(ids)", true},
		{"const run = (load!) /* check */ satisfies Loader;", true},
		{"const result = load!(ids) satisfies number;", false},
		{"const run = loadsatisfies;", false},
		{"const result = load.satisfies(ids);", false},
		{"const run = (load);", true},
		{"const run: typeof load = ((load!)!);", true},
		{"let first = 1, run = load /* keep */ !, last = 2;", true},
		{"const run = load! // saved\nrun(ids)", true},
		{"const result = load!(ids);", false},
		{"const result = (load!)?.(ids);", false},
		{"const result = (load!\n)(ids);", false},
		{"const run = (load!\n);", true},
		{"const result = load! /* trace */ (ids); /* end */;", false},
		{"const result = load!\n(ids);", false},
		{"const result = load!.name;", false},
		{"const result = load !== other;", false},
	} {
		if got := rename.Test(sample.source); got != sample.alias {
			t.Errorf("rename in %q = %v, want %v", sample.source, got, sample.alias)
		}
	}
}

func TestWrappedCallerInventoryPreservesOrdinaryNames(t *testing.T) {
	context := &rule.Context{Scan: &rule.Scan{ProgramCount: 1}}
	names := projectCallerNames(context, graphFile("early!(); late(); (other)(); early(); late!();"))
	if !slices.Equal(names.Values(), []string{"early", "late", "other"}) || names.WrappedOnly("early") || names.WrappedOnly("late") || !names.WrappedOnly("other") {
		t.Fatalf("unexpected caller inventory %+v", names)
	}
}

func TestCallerFilesMixedWrapping(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"first.ts":  "direct(); (shared)(); load(); wrap(save)(1);",
		"second.ts": "direct(); shared!(); wrap(load)(2); save();",
	})
	first, second := project.File(t, "first.ts"), project.File(t, "second.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, first, "performance")
	state := newHotPathState()
	state.callerIndexes = indexCallerFiles(context)
	for _, name := range []string{"direct", "shared"} {
		group := state.callerIndexes[name]
		if len(group.sources) != 2 || group.exceptions != nil || group.firstWrapped != (name == "shared") {
			t.Fatalf("unexpected uniform group for %s: %+v", name, group)
		}
	}
	both := slices.Clone(state.callerIndexes["direct"].sources)
	for name, expected := range map[string][]*ast.SourceFile{
		"direct": both, "shared": both, "load": {first}, "save": {second},
	} {
		for range 2 {
			if got := state.callerFiles(context, name); !slices.Equal(got, expected) {
				t.Fatalf("%s: expected %d sources in program order, got %d", name, len(expected), len(got))
			}
		}
	}
}

func TestWrappedControllerServiceCalls(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"repository.ts": `export function fetchRow(id: number) { return id; }`,
		"service.ts": `import {fetchRow} from "./repository";
			export class Service { load(id: number) { return fetchRow /* trace */ (id); } }`,
		"controller.ts": `import {Service} from "./service";
			const service = new Service();
			export function handle(req: {ids: number[]}, res: unknown) {
				for (const id of req.ids) service.load!(id);
			}`,
		"other.ts": `export function other(service: {load(id: number): void}) {
			service.load!(42);
			const fetchRow = () => 1;
			fetchRow /* unrelated */ ();
		}`,
	})
	file := project.File(t, "repository.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	target := file.Statements.Nodes[0]
	service := testprogram.Find(project.File(t, "service.ts"), ast.IsMethodDeclaration)
	for _, declaration := range []*ast.Node{target, service} {
		calls := CallersOf(context, declaration)
		if len(calls) != 1 || len(calls[0].Arguments()) != 1 || calls[0].Arguments()[0].Text() != "id" {
			t.Fatalf("expected only the typed caller of %s, got %d", declaration.Name().Text(), len(calls))
		}
	}
	if rank := hotPathStateOf(context).reachableRank(context, target); rank != requestHotPath(2) {
		t.Errorf("expected two request hops, got %+v", rank)
	}
}

func TestWrappedCallerLimits(t *testing.T) {
	files := map[string]string{
		"service.ts": "export function loadRows() {} export function missingRows() {}",
		"dynamic.ts": "declare const service: any; service.missingRows!();",
	}
	for index := 0; index < maxCallerFiles; index++ {
		files["caller"+strconv.Itoa(index)+".ts"] = "import {loadRows} from './service'; loadRows /* trace */ ();"
	}
	project := testprogram.New(t, files)
	file := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	if count := len(hotPathStateOf(context).callerFiles(context, "loadRows")); count != maxCallerFiles+1 {
		t.Fatalf("expected the declaration and %d candidate files, got %d", maxCallerFiles, count)
	}
	for _, declaration := range file.Statements.Nodes {
		if calls, complete := AllProjectCallers(context, declaration); complete || calls != nil {
			t.Errorf("expected incomplete caller inventory for %s", declaration.Name().Text())
		}
	}
}

func TestWrappedNonCallersDoNotConsumeFileBudget(t *testing.T) {
	files := map[string]string{
		"service.ts":    "export function loadRows(ids: number[]) {}",
		"controller.ts": "import {loadRows} from './service'; (loadRows /* trace */)([1]);",
	}
	for index := 0; index < maxCallerFiles; index++ {
		files["wrapper"+strconv.Itoa(index)+".ts"] = "import {loadRows} from './service'; wrap(loadRows)([2]); // loadRows!()"
	}
	project := testprogram.New(t, files)
	file := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	local := hotPathStateOf(context).searchCallers(context, file.Statements.Nodes[0], false)
	if !local.complete || len(local.calls) != 1 {
		t.Fatalf("expected only the controller call, got %d complete=%t", len(local.calls), local.complete)
	}
}
