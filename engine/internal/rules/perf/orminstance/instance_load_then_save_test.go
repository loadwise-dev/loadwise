package orminstance

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func saveContext(t *testing.T, source string) *rule.Context {
	t.Helper()
	const path = "/repo/save.ts"
	const library = "/repo/node_modules/sequelize/index.d.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		path:    source,
		library: `declare const Users: { findByPk(key: string | number): any; findOne(options: unknown): any };`,
	}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{path, library}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	return rule.NewContext(nil, &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: fileSystem}, program.GetSourceFile(path), "perf")
}

func TestSaveKeyAndUndefinedUnions(t *testing.T) {
	context := saveContext(t, "function update(key: number | string, next: boolean | undefined, another: string | {id: number}) { use(key, next, another) }")
	arguments := tsx.Arguments(tsx.Statements(context.File.Statements.Nodes[0].Body())[0].Expression())
	for index, expected := range []struct{ reusable, omitted bool }{{true, false}, {false, true}, {false, false}} {
		valueType := context.Checker.GetTypeAtLocation(arguments[index])
		if reusableKey(valueType) != expected.reusable || mayHaveType(valueType, checker.TypeFlagsUndefined|checker.TypeFlagsVoid) != expected.omitted {
			t.Errorf("unexpected key or omission decision for %q", arguments[index].Text())
		}
	}
}

func TestSaveCounterAdvice(t *testing.T) {
	entries := &updateEntryList{counters: []string{"z: -1", "a: 1"}, exactValues: true}
	want := "`Users.increment({ z: -1, a: 1 }, { where: { [Users.primaryKeyAttribute]: key } })` writes without the read. Check missing rows using a reliable matched-row count"
	if got := sequelizeRewrite(sequelizeSave{"findByPk", "Users", "key", true, true}, entries); got != want {
		t.Errorf("counter advice = %q, want %q", got, want)
	}
	if got := sequelizeRewrite(sequelizeSave{"findByPk", "Users", "key", true, false}, entries); strings.Contains(got, writeConditions) || !strings.Contains(got, "timestamp behavior") {
		t.Errorf("timestamp advice = %q", got)
	}
	if got := sequelizeRewrite(sequelizeSave{"findOne", "Users", "key", true, true}, entries); got != "retain the lookup and save. "+preserveFinderPredicates {
		t.Errorf("finder advice = %q", got)
	}
}

func TestLoadThenSaveOrderAndValues(t *testing.T) {
	context := saveContext(t, `async function change(key: number | string, name: string, amount: number, changed: string) {
		({changed} = other);
		const label = name;
		const user = await Users.findByPk(key);
		if (null === user) { return; }
		user.name = name;
		user.count -= amount;
		user.display = label;
		user.remaining--;
		user.other += 1;
		await user.save();
	}`)
	var shape *saveShape
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) && calledName(node) == "save" {
			shape = loadThenSave(node, context)
		}
	}
	if shape == nil || shape.flavor != sequelize || shape.record != "user" || len(shape.steps) != 5 {
		t.Fatalf("loadThenSave = %+v", shape)
	}
	entries := updateEntries(shape.steps, context.Checker)
	if entries == nil || !entries.exactValues || !slices.Equal(entries.sets, []string{"name", "display: label"}) ||
		!slices.Equal(entries.counters, []string{"count: -(amount)", "remaining: -1", "other: 1"}) {
		t.Fatalf("updateEntries = %+v", entries)
	}
	want := "review one database update with the assignments { name, display: label } and signed adjustments { count: -(amount), remaining: -1, other: 1 } using { where: { [Users.primaryKeyAttribute]: key } }. Apply adjustments independently of the assignment comparison. Retain the lookup and save when an unchanged assignment must preserve concurrent changes. Check missing rows using a reliable matched-row count"
	if got := rewrite(shape, entries, context, true, true); got != want {
		t.Errorf("rewrite = %q", got)
	}
	if updateEntries(append(shape.steps, shape.steps[0]), context.Checker) != nil {
		t.Error("duplicate field was accepted")
	}
	changed := tsx.Parameters(context.File.Statements.Nodes[0])[3]
	if parameterIsStable(changed, context.Checker) {
		t.Error("missed destructured parameter write")
	}
}

func TestSaveValueVisibility(t *testing.T) {
	context := saveContext(t, `const key = 2; let edited = 1; submit(key, edited, 1, 2, "private", 0x1);`)
	arguments := tsx.Arguments(context.File.Statements.Nodes[2].Expression())
	for index, want := range []string{"key", "", "1", "", "", "1"} {
		if got := displayValue(arguments[index], context.Checker, true); got != want {
			t.Errorf("displayValue(%s) = %q, want %q", context.NodeText(arguments[index]), got, want)
		}
	}
	steps := []*model.UpdateStep{
		{Kind: model.UpdateStepKindSet, Field: "level", Value: arguments[2]},
		{Kind: model.UpdateStepKindDecrement, Field: "quantity", Value: arguments[3]},
	}
	entries := updateEntries(steps, context.Checker)
	if entries.exactValues || !slices.Equal(entries.sets, []string{"level"}) || !slices.Equal(entries.counters, []string{"quantity"}) {
		t.Fatalf("literal values revealed in %+v", entries)
	}
	shape := &saveShape{recordLoad: &recordLoad{model: arguments[0], flavor: mongoose, method: "findById", argument: arguments[0]}, record: "doc"}
	if got := rewrite(shape, entries, context, false, true); !strings.HasPrefix(got, "retain the lookup and use updateOne scoped to doc._id with the existing assignment values and runValidators enabled.") {
		t.Errorf("inexact Mongoose replacement = %q", got)
	}
	shape.method = "findOne"
	if got := rewrite(shape, entries, context, false, true); got != "retain the lookup and save. "+preserveFinderPredicates {
		t.Errorf("lost finder predicates in %q", got)
	}
}

func TestSaveGuardsAndIteration(t *testing.T) {
	for _, example := range []struct {
		text string
		want bool
	}{
		{"if (!row) return", true}, {"if (row == null) throw missing", true},
		{"if (null === row) { return; }", true}, {"if (row !== null) return", false},
		{"if (row === null) { log(); return; }", false}, {"if (!row) return; else use()", false},
	} {
		statement := parseORMPattern(example.text).Statements.Nodes[0]
		if got := isRecordGuard(statement, "row"); got != example.want {
			t.Errorf("isRecordGuard(%q) = %v", example.text, got)
		}
	}
	for _, example := range []struct {
		text string
		want bool
	}{
		{"for (;;) { row.save() }", true}, {"items.flatMap(() => row.save())", true},
		{"items.reduce(fn, () => row.save())", false}, {"items.map(() => () => row.save())", false},
		{"while (true) { function helper() { row.save() } }", false},
	} {
		for _, node := range tsx.Preorder(parseORMPattern(example.text)) {
			if ast.IsCallExpression(node) && calledName(node) == "save" && enclosingIteration(node) != example.want {
				t.Errorf("wrong iteration result in %q", example.text)
			}
		}
	}
}

func TestSaveOptionsAndExtras(t *testing.T) {
	for _, example := range []struct {
		text string
		want bool
	}{
		{"{where}", true}, {"{'where': filter} as const", true}, {"{where, lock: true}", false},
		{"{...where}", false}, {"{where() {}}", false},
	} {
		if onlyWhere(parseORMPattern("(" + example.text + ")").Statements.Nodes[0].Expression()) != example.want {
			t.Errorf("wrong onlyWhere result for %q", example.text)
		}
	}
	for _, example := range []struct {
		flavor *ormFlavor
		source string
		want   bool
	}{
		{sequelize, "Model['addHook'].call(model)", true}, {sequelize, "BeforeFindAfterOptions", true},
		{sequelize, "{version: false}", false}, {mongoose, "schema.pre(['init', 'save'], log)", true},
		{mongoose, "schema.path('n').validate(fn)", true}, {mongoose, "{required: true}", false},
	} {
		if example.flavor.saveExtras.Test(example.source) != example.want {
			t.Errorf("unexpected saveExtras result for %q", example.source)
		}
	}
}
