package collectionscollection

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseCopySource(source string) *ast.SourceFile {
	const fileName = "/copies.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

func TestGrowingCopies(t *testing.T) {
	for _, test := range []struct {
		source string
		grows  bool
	}{
		{"acc = [...acc]", false},
		{"acc = [...acc, ...([] as const), ...'']", false},
		{"acc = [...acc, ...[...[], ...'']]", false},
		{"acc = [...acc, ...[...[], []]]", true},
		{"acc = [...``, ...acc, ...other]", true},
		{"acc = [...acc, ...acc]", true},
		{"acc = [1, ...(acc!)]", true},
		{"acc = [...other, 1]", false},
		{"acc = acc.concat([], ...'')", false},
		{"acc = acc.concat([...[]], [...''])", false},
		{"acc = acc.concat(...[[], []])", false},
		{"acc = acc.concat(...[...[], ...[[]]])", false},
		{"acc = acc.concat(...[...[[]], ...[[1]]])", true},
		{"acc = acc.concat(...[[], [1]])", true},
		{"acc = acc.concat([[]])", true},
		{"acc = acc.concat(...[[],,])", true},
		{"acc = acc['concat'](1)", true},
		{"acc = (acc.concat)(1)", true},
		{"acc = (other.concat)(1)", false},
		{"acc = (acc?.concat)(1)", false},
		{"acc = acc[method](1)", false},
		{"acc = acc?.['concat'](1)", false},
		{"acc = acc.concat('')", true},
		{"acc = (acc as string[]).concat(...[1])", true},
		{"acc = acc?.concat(1)", false},
		{"acc = other.concat(1)", false},
	} {
		assignment := parseCopySource(test.source).Statements.Nodes[0].Expression().AsBinaryExpression()
		result := assignment.Right
		var grows bool
		if ast.IsCallExpression(result) {
			grows = growingConcat(result, func(receiver *ast.Node) bool {
				return ast.IsIdentifier(receiver) && receiver.Text() == assignment.Left.Text()
			}) != nil
		} else {
			grows = growingArrayCopy(result, assignment.Left)
		}
		if grows != test.grows {
			t.Errorf("%s: got %v, want %v", test.source, grows, test.grows)
		}
	}
}

func TestLoopCopiesInTestSources(t *testing.T) {
	const source = `
	export function build(rows: number[]) {
		let result: number[] = [];
		for (const row of rows) result = result["concat"](row);
		for (const row of rows) result = result.concat(row);
		for (const row of rows) result = (result.concat)(row);
		for (const row of rows) result = result.concat(...[...[], ...[[]]]);
		return result;
	}`
	for _, sample := range []struct{ file, reason string }{
		{"worker.test.ts", testSourceReason},
		{"worker.ts", ""},
	} {
		project := testprogram.New(t, map[string]string{sample.file: source})
		file := project.File(t, sample.file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var reasons []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reasons = append(reasons, report.ContextualReason)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsBinaryExpression(node) {
				CheckCollectionAssignment(node, context)
			}
		})
		if !slices.Equal(reasons, []string{sample.reason, sample.reason, sample.reason}) {
			t.Errorf("%s: got reasons %q, want three %q", sample.file, reasons, sample.reason)
		}
	}
}

func TestSingleArraySeed(t *testing.T) {
	for _, test := range []struct {
		source string
		size   int
		known  bool
	}{
		{"let acc = []; /* trivia */", 0, true},
		{"let acc = [1, 2, true, false, null, '😀', `a`, 8];", 8, true},
		{"let acc = [1,2,3,4,5,6,7,8,9];", 0, false},
		{"let acc = [-1];", 0, false},
		{"let acc = [other];", 0, false},
		{"let acc = [], other = [];", 0, false},
		{"let acc = []; before();", 0, false},
	} {
		statements := parseCopySource(test.source + "\nfor (const item of [1]) acc = [...acc, item];").Statements.Nodes
		declaration := statements[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		size, known := singleArraySeed(declaration, statements[len(statements)-1])
		if size != test.size || known != test.known {
			t.Errorf("%s: got (%d, %v), want (%d, %v)", test.source, size, known, test.size, test.known)
		}
	}
}

func TestLoopExitOrder(t *testing.T) {
	for _, test := range []struct {
		body  string
		exits bool
	}{
		{"acc = [...acc, x]; break;", true},
		{"acc = [...acc, x]; continue;", false},
		{"acc = [...acc, x]; log(); return;", false},
		{"if (ok) { acc = [...acc, x]; } throw err;", true},
		{"if (ok) { acc = [...acc, x]; log(); } break;", false},
		{"if (ok) { acc = [...acc, x]; return; }", true},
		{"{ acc = [...acc, x]; break; }", false},
	} {
		file := parseCopySource("while (more) {" + test.body + "}")
		var assignment *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsBinaryExpression(node) {
				assignment = node
				break
			}
		}
		if got := exitsLoopImmediately(assignment, file.Statements.Nodes[0]); got != test.exits {
			t.Errorf("%s: got %v, want %v", test.body, got, test.exits)
		}
	}
}

func TestIndexOfMembership(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"list.indexOf(x) !== -1", true},
		{"list.indexOf(x) > -1", true},
		{"list.indexOf(x) >= 0", true},
		{"list.indexOf(x) < /* comment */ 0", true},
		{"list.indexOf(x) < 0.0", false},
		{"list.indexOf(x) <= 0", false},
		{"list.indexOf(x) === - 1", false},
		{"list.indexOf(x) === (-1)", false},
		{"0 > list.indexOf(x)", false},
		{"(list.indexOf(x)) < 0", false},
	} {
		file := parseCopySource(test.source)
		context := &rule.Context{File: file, Text: test.source}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && isMembershipTest(node, context) != test.want {
				t.Errorf("%s: expected membership %v", test.source, test.want)
			}
		}
	}
}

func TestCopyNameChecks(t *testing.T) {
	if !parentLinkPattern.Test("PARENTid") || !parentLinkPattern.Test("parentKey") || parentLinkPattern.Test("parent") || parentLinkPattern.Test("myParentID") {
		t.Error("expected a case-insensitive, whole-name parentId or parentKey")
	}
	if !continuingCallbacks("reduceRight") || !continuingCallbacks("toSorted") || continuingCallbacks("some") || continuingCallbacks("Map") {
		t.Error("only exact names of continuing callbacks should allow a return")
	}
}

func TestFixedLoopCopy(t *testing.T) {
	for _, test := range []struct {
		source  string
		bounded bool
	}{
		{"let acc = []; for (const x of [1,2,3,4]) acc = [...acc, x, true]", true},
		{"let acc = [0]; for (const x of [1,2,3,4]) acc = [...acc, x, true]", false},
		{"let acc = []; for (const x of [1,2]) {acc = [x, ...acc]}", true},
		{"let acc = []; for (const x of [1,2]) {acc = [x, ...acc, ...acc]}", false},
		{"let acc = []; for (const x of [1,2]) {acc = [...acc, y]}", false},
		{"let acc = []; for (const x of [1,2]) {acc = [...acc, x]; log()}", false},
		{"let acc = []; for (const x of [1,other]) acc = [...acc, x]", false},
		{"let acc = []; for await (const x of [1,2]) acc = [...acc, x]", false},
	} {
		file := parseCopySource(test.source)
		statements := file.Statements.Nodes
		declaration := statements[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		var assignment *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsBinaryExpression(node) {
				assignment = node
				break
			}
		}
		if got := fixedLoopCopy(assignment, statements[1], assignment.AsBinaryExpression().Right, declaration); got != test.bounded {
			t.Errorf("%s: got %v, want %v", test.source, got, test.bounded)
		}
	}
}

func TestGrowingObjectKeyDomains(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `
 let acc = {};
 const outer = "" as string;
 (key: string) => acc = {...acc, [key]: true};
 (key: "a" | "b") => acc = {...acc, [key]: true};
 (key: string) => acc = {...acc, [outer]: key};
 (key: string) => acc = {...acc, fixed: key};
 (key: string) => acc = {...other, [key]: true};
 (key: 1|2|3|4|5|6|7|8) => acc = {...acc, [key]: true};
 (key: 1|2|3|4|5|6|7|8|9) => acc = {...acc, [key]: true};
 `)
	for index, want := range []bool{true, false, false, false, false, false, true} {
		owner := statements[index+2].Expression()
		assignment := owner.Body().AsBinaryExpression()
		if got := growingObjectCopy(assignment.Right, assignment.Left, owner, typeChecker); got != want {
			t.Errorf("case %d: growingObjectCopy = %v, want %v", index, got, want)
		}
	}
}

func TestFetchPerIteration(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `
 async function walk() {
   while (more) { await fetch(url) }
   while (more) { await other(url) }
   while (more) { const load = async () => await fetch(url) }
   while (more) { const fetch = local; await fetch(url) }
   while (more) { await client.fetch(url) }
 }
 `)
	context := &rule.Context{Checker: typeChecker}
	loops := tsx.Statements(statements[0].Body())
	for index, want := range []bool{true, false, false, false, false} {
		if got := awaitsFetchEachIteration(loops[index], context); got != want {
			t.Errorf("loop %d: awaitsFetchEachIteration = %v, want %v", index, got, want)
		}
	}
}

func TestTypedPageRequestPerIteration(t *testing.T) {
	statements, typeChecker := reducerStatements(t, `
 import type { AxiosResponse as Page } from "axios"
 import type { AxiosResponse } from "./local"
 async function walk() {
   while (more) { const response: Page<Item[]> = await request.get(url) }
   while (more) { const { data }: Page = await loadPage(url) }
   while (more) { const response: AxiosResponse = await request.get(url) }
   while (more) { const response: Page = cache.get(key) }
   while (more) { const response: Page = await pending }
   while (more) { if (refresh) { const response: Page = await loadPage(url) } }
   while (more) { type Page = Local; const response: Page = await loadPage(url) }
 }
 `)
	context := &rule.Context{Checker: typeChecker}
	loops := tsx.Statements(statements[2].Body())
	for index, want := range []bool{true, true, false, false, false, false, false} {
		if got := awaitsFetchEachIteration(loops[index], context); got != want {
			t.Errorf("loop %d: awaitsFetchEachIteration = %v, want %v", index, got, want)
		}
	}
}
