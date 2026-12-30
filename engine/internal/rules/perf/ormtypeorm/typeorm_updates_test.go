package ormtypeorm

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestUpdateListsAndReplacements(t *testing.T) {
	for count, want := range []string{"", "z", "z and a", "z, a and 名"} {
		if got := listOf([]string{"z", "a", "名"}[:count]); got != want {
			t.Errorf("listOf with %d fields = %q, want %q", count, got, want)
		}
	}
	set := model.UpdateStep{Kind: model.UpdateStepKindSet, Field: "z"}
	other := model.UpdateStep{Kind: model.UpdateStepKindSet, Field: "a"}
	counter := model.UpdateStep{Kind: model.UpdateStepKindDecrement, Field: "n"}
	for _, example := range []struct {
		steps []model.UpdateStep
		want  string
	}{
		{[]model.UpdateStep{set, other, set}, "`this.repo.update({ id }, { z, a })` is one UPDATE"},
		{[]model.UpdateStep{counter}, "`this.repo.decrement({ id }, 'n', ...)` is one atomic UPDATE"},
		{[]model.UpdateStep{set, counter}, "one `this.repo.update({ id }, { ... })` that sets every changed column, with SQL expressions for the counters, is one atomic UPDATE"},
	} {
		shape := &model.LoadThenSaveShape{RepositoryText: "this.repo", Steps: example.steps}
		if got := replacementOf(shape, "{ id }"); got != example.want {
			t.Errorf("replacementOf = %q, want %q", got, example.want)
		}
	}
}

func TestTypeormUpdatesCheck(t *testing.T) {
	const path = "/repo/update.ts"
	const dependency = "/repo/node_modules/typeorm/index.d.ts"
	const source = `
	class Row { @orm.Column() count: number; @Column() name: string; }
	class Versioned extends Row { @VersionColumn() version: number; }
	class Composite extends Row { @PrimaryColumn() tenant: string; @PrimaryColumn() id: number; }
	declare const repo: Repository<Row>, versioned: Repository<Versioned>;
	declare const tenants: Repository<Composite>;
	async function update() {
		const row = await repo.findOneBy({ id:    12 });
		if (!row) return;
		row.count++;
		await repo.save(row);
	}
	async function longFilter() {
		const row = await repo.findOneBy({ id: '😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀' });
		if (!row) return;
		row.name = "updated";
		await repo.save(row);
	}
	async function hook() {
		const row = await versioned.findOneBy({ id: 1 });
		if (!row) return;
		row.count++;
		await versioned.save(row);
	}
	async function byId(id: number) {
		const row = await repo.findOneBy({ id });
		if (!row) return;
		row.name = "updated";
		await repo.save(row);
	}
	async function byName() {
		const row = await repo.findOneBy({ name: "John" });
		if (!row) return;
		row.name = "updated";
		await repo.save(row);
	}
	async function byList() {
		const row = await repo.findOneBy({ id: In([1,2]) });
		if (!row) return;
		row.name = "updated";
		await repo.save(row);
	}
	async function byOptionalKey(id?: number) {
		const row = await repo.findOneBy({ id });
		if (!row) return;
		row.name = "updated";
		await repo.save(row);
	}
	async function byPartialKey() {
		const row = await tenants.findOneBy({ id: 1 });
		if (!row) return;
		row.name = "updated";
		await tenants.save(row);
	}
	items.map(async () => {
		const row = await repo.findOneBy({ id: 1 });
		if (!row) return;
		row.count++;
		await repo.save(row);
	});`
	fileSystem := vfstest.FromMap(map[string]string{
		path: source, dependency: "declare class Repository<T> { findOneBy(where: unknown): T | null; save(value: T): void; }",
	}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{path, dependency},
		tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	loadwiseProgram := &rule.Program{TS: program, Checker: typeChecker, FS: fileSystem}
	t.Cleanup(loadwiseProgram.Track())
	context := rule.NewContext(nil, loadwiseProgram, program.GetSourceFile(path), "perf")
	var messages []string
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, id, message, reason, details := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason, reported.Details
		if node.Text() != "save" || id != "typeorm-load-then-save" || reason != "" || details != nil {
			t.Errorf("unexpected report at %s for %s", node.Text(), id)
		}
		messages = append(messages, message)
	}
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) {
			TypeormUpdatesCheck(node, context)
		}
	}
	const prefix = "`save(row)` after loading it only to change "
	const suffix = ". Entity listeners and subscribers for update will not run, and @UpdateDateColumn is still set by update()."
	const caution = prefix + "name costs a SELECT, an UPDATE and a transaction. Use a confirmed unique key for the UPDATE. Reusing this lookup filter could change multiple rows" + suffix
	want := []string{
		prefix + "count costs a SELECT, an UPDATE and a transaction; `repo.increment({ id: 12 }, 'count', ...)` is one atomic UPDATE" + suffix + " The `+=` on a loaded value can also lose concurrent updates; `increment()` is atomic.",
		prefix + "name costs a SELECT, an UPDATE and a transaction; `repo.update(where, { name })` is one UPDATE" + suffix,
		prefix + "name costs a SELECT, an UPDATE and a transaction; `repo.update({ id }, { name })` is one UPDATE" + suffix,
		caution, caution, caution, caution,
	}
	if !slices.Equal(messages, want) {
		t.Errorf("reports = %q, want %q", messages, want)
	}
}

func TestLoadThenSaveShape(t *testing.T) {
	const path = "/updates.ts"
	const source = `async function run() {
		const row = await this.repo.findOne({ where });
		if (!(row)) { throw missing; }
		row.b = 2;
		if (!row) return;
		--row.a;
		row.b += 3;
		await this.repo.save(row);
	}`
	for _, example := range []struct{ replace, with string }{
		{"", ""}, {"row.b = 2", "row.b = row.a"}, {"where", "where, order"},
		{"const row", "let row"}, {"this.repo.findOne", "other.findOne"},
		{"if (!row) return", "if (!row) return row"},
	} {
		text := strings.Replace(source, example.replace, example.with, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: path}, text, core.ScriptKindTS)
		statements := tsx.Statements(tsx.Statements(file.AsNode())[0].Body())
		call := statements[len(statements)-1].Expression().Expression()
		shape := loadThenSaveShape(call)
		if example.replace != "" {
			if shape != nil {
				t.Errorf("unexpected match with %q", example.with)
			}
			continue
		}
		if shape == nil || shape.SaveIndex != 6 || shape.LoadIndex != 0 || tsx.Text(file, shape.Where) != "where" {
			t.Fatal("missing or incorrect load/save boundaries")
		}
		if len(shape.Guards) != 2 || !shape.Guards[0].Throws || shape.Guards[0].Index != 1 ||
			shape.Guards[1].Throws || shape.Guards[1].Index != 3 {
			t.Errorf("guards = %+v", shape.Guards)
		}
		if len(shape.Steps) != 3 || shape.Steps[0].Field != "b" || shape.Steps[1].Kind != model.UpdateStepKindDecrement ||
			shape.Steps[1].Value != nil || shape.Steps[2].Kind != model.UpdateStepKindIncrement {
			t.Errorf("steps = %+v", shape.Steps)
		}
	}
}
