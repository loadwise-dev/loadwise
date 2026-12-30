package orminstance

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestModelOverrideSites(t *testing.T) {
	for source, want := range map[string]bool{
		"Model[key] = method":                         true,
		"Model.prototype.save = method":               true,
		"Model['addHook']('save', fn)":                true,
		"Model.addScope('default', scope)":            true,
		"Reflect.setPrototypeOf(Model, parent)":       true,
		"Reflect.defineProperty(Model, key, value)":   true,
		"Reflect.set(Model, key, value)":              true,
		"Object.assign(Model, source)":                true,
		"Object.defineProperties(Model, descriptors)": true,
		"Model.save()":                                false,
		"model = value":                               false,
		"Model.foo === method":                        false,
	} {
		expression := parseORMPattern(source).Statements.Nodes[0].Expression()
		if got := isModelOverrideSite(expression); got != want {
			t.Errorf("isModelOverrideSite(%q) = %t, want %t", source, got, want)
		}
	}
}

func TestOverrideMethodsKey(t *testing.T) {
	methods := jskit.NewSet("\ue000", "save", "😀", "findOne", "save")
	before := methods.Values()
	if got := overrideMethodsKey(methods); got != "findOne,save,😀,\ue000" {
		t.Errorf("expected UTF-16 order, got %q", got)
	}
	if !slices.Equal(methods.Values(), before) {
		t.Error("building the cache key changed method iteration order")
	}
}

func TestSourcesWithSetup(t *testing.T) {
	const root = "/repo/model.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		root: `
			import {configure} from "./setup";
			import type {TypeOnly} from "./type-only";
			import {Unused} from "./unused";
			import "./side-effect";
			type Annotation = Unused;
			configure();
		`,
		"/repo/setup.ts":       `import "./nested"; export function configure() {}`,
		"/repo/nested.ts":      `import "./setup"; export {};`,
		"/repo/side-effect.ts": `export {};`,
		"/repo/type-only.ts":   `export type TypeOnly = string;`,
		"/repo/unused.ts":      `export class Unused {}`,
	}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{root}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	source := program.GetSourceFile(root)
	var paths []string
	for _, file := range sourcesWithSetup([]*ast.SourceFile{source, source}, typeChecker) {
		paths = append(paths, file.FileName())
	}
	if !slices.Equal(paths, []string{root, "/repo/setup.ts", "/repo/side-effect.ts", "/repo/nested.ts"}) {
		t.Errorf("unexpected runtime import traversal %v", paths)
	}
}

func TestModelAttributeKindsAndAliases(t *testing.T) {
	const filename = "/repo/model.ts"
	const source = `
		import { DataTypes as Types } from "sequelize";
		const a1 = Types, a2 = a1, a3 = a2, a4 = a3, a5 = a4, a6 = a5, a7 = a6, a8 = a7, a9 = a8;
		check(Types.INTEGER(11).UNSIGNED.ZEROFILL, Types["BIGINT"].UNSIGNED, Types.STRING.UNSIGNED,
			Types.INTEGER.UNSIGNED(), { type: Types.STRING(30) }, Types.JSON, Types.float, Types.DECIMAL(12, 2).ZEROFILL,
			Types.BOOLEAN, { type: Types.TEXT, ...unknown }, { ...unknown, type: Types.UUID });
		check(a8, a9);
	`
	fileSystem := vfstest.FromMap(map[string]string{filename: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{filename}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	statements := tsx.Statements(program.GetSourceFile(filename).AsNode())
	attributes := tsx.Arguments(statements[2].Expression())
	for index, expected := range []struct {
		kind            string
		scalar, numeric bool
	}{
		{"INTEGER", true, true}, {"BIGINT", true, false}, {"", false, false},
		{"", false, false}, {"STRING", true, false}, {"JSON", false, false},
		{"float", false, false}, {"DECIMAL", true, false}, {"BOOLEAN", true, false},
		{"", false, false}, {"UUID", true, false},
	} {
		attribute := attributes[index]
		if kind := attributeKind(attribute, typeChecker); kind != expected.kind ||
			isScalarAttribute(attribute, false, typeChecker) != expected.scalar ||
			isScalarAttribute(attribute, true, typeChecker) != expected.numeric {
			t.Errorf("argument %d resolved as %q, want %+v", index, kind, expected)
		}
	}
	for index, expected := range []string{"Types", "a1"} {
		alias := astkit.Argument(statements[3].Expression(), index)
		if got := unwrapConstAlias(alias, typeChecker).Text(); got != expected {
			t.Errorf("alias %s resolved as %s, want %s", alias.Text(), got, expected)
		}
	}
}

func TestMongooseValidationIsScopedToReferencedFields(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"config.ts": `// validate: true
			export const options = { validate: true };`,
		"fields.ts": `export const checked = { type: String, validate: value => !!value };`,
		"model.ts": `import { checked } from "./fields";
			const nickname = { type: String, validate: Boolean };
			const plain = { type: String };
			check({ name: String, note: plain, other: plain }, { nickname }, { note: checked },
				{ names: [checked] }, { name: { type: String, validate: Boolean } });`,
	})
	if programSourceMatches(project.Engine, mongoose.saveExtras) {
		t.Fatal("a comment, config or unrelated validator suppressed the entire program")
	}
	main := project.File(t, "model.ts")
	arguments := tsx.Arguments(testprogram.Find(main, ast.IsCallExpression))
	for index, fields := range arguments {
		if got := hasDocumentValidation(fields, project.Checker); got != (index != 0) {
			t.Errorf("schema %s validation = %v", testprogram.Text(main, fields), got)
		}
	}
}

func TestModelValidationAndPrimaryKey(t *testing.T) {
	for _, example := range []struct {
		fields                                          string
		oneKey, sequelizeValidation, documentValidation bool
	}{
		{"{a:{primaryKey:true}, b:{primaryKey:false, required:false}}", true, false, false},
		{"{a:{primaryKey:true}, b:{primaryKey:true}}", false, false, false},
		{"{a:{primaryKey:flag}}", false, false, false},
		{"{a:{primaryKey:true, validate:false}}", true, true, true},
		{"{required:{type:String}, b:{minLength:0}}", false, false, true},
		{"{a:{required:true, required:false}}", false, false, false},
		{"{a:{required:false, required:true}}", false, false, true},
		{"{...{a:{validate:{}}}}", false, true, true},
	} {
		object := astkit.Argument(parseORMPattern("check(" + example.fields + ")").Statements.Nodes[0].Expression(), 0)
		if hasSinglePrimaryKey(object, nil) != example.oneKey ||
			hasOpaqueSequelizeValidation(object, nil, nil) != example.sequelizeValidation ||
			hasDocumentValidation(object, nil) != example.documentValidation {
			t.Errorf("unexpected model checks for %+v", example)
		}
	}
}

func TestChangesModelSchema(t *testing.T) {
	owner := func(name string) func(*ast.Node) bool {
		return func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == name }
	}
	virtuals := make(map[string]bool)
	for _, example := range []struct {
		source string
		opaque bool
	}{
		{"schema.virtual('display😀')", false},
		{"schema.virtual('')", false},
		{"schema.virtual(dynamic)", true},
		{"other.virtual('unused')", false},
		{"schema['path']('field').set(transform)", true},
		{"model.discriminator('kind')", true},
		{"schema.remove('field')", true},
	} {
		call := parseORMPattern(example.source).Statements.Nodes[0].Expression()
		if changesModelSchema(call, owner("model"), owner("schema"), virtuals) != example.opaque {
			t.Errorf("expected %s opacity %v", example.source, example.opaque)
		}
	}
	if len(virtuals) != 2 || !virtuals["display😀"] || !virtuals[""] {
		t.Errorf("unexpected virtual names %v", virtuals)
	}
}
