package rel

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseTestFile(t *testing.T, name, text string) *sitefix.File {
	t.Helper()
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + name, Path: tspath.Path("/" + name)}, text, core.ScriptKindTS)
	return sitefix.NewFile(name, "/"+name, text, source)
}

func firstThrowNode(source *ast.SourceFile) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if found == nil && ast.IsThrowStatement(node) {
			found = node
		}
	})
	return found
}

func applyEdit(text string, edit sitefix.Edit) string {
	return text[:edit.Start] + edit.NewText + text[edit.End:]
}

func TestErrorCauseFix(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // empty means nil result expected
	}{
		{
			name: "single arg new Error",
			src:  "try {\n  f();\n} catch (err) {\n  throw new Error(`Failed`);\n}\n",
			want: "try {\n  f();\n} catch (err) {\n  throw new Error(`Failed`, { cause: err });\n}\n",
		},
		{
			name: "single arg Error call",
			src:  "try { f(); } catch (e) { throw Error('boom'); }",
			want: "try { f(); } catch (e) { throw Error('boom', { cause: e }); }",
		},
		{
			name: "two args empty object",
			src:  "try { f(); } catch (e) { throw new Error('boom', {}); }",
			want: "try { f(); } catch (e) { throw new Error('boom', { cause: e }); }",
		},
		{
			name: "two args existing property",
			src:  "try { f(); } catch (e) { throw new Error('boom', { foo: 1 }); }",
			want: "try { f(); } catch (e) { throw new Error('boom', { cause: e, foo: 1 }); }",
		},
		{
			name: "two args already has cause",
			src:  "try { f(); } catch (e) { throw new Error('boom', { cause: other }); }",
			want: "",
		},
		{
			name: "two args proto",
			src:  "try { f(); } catch (e) { throw new Error('boom', { __proto__: null }); }",
			want: "",
		},
		{
			name: "spread argument",
			src:  "try { f(); } catch (e) { throw new Error(...args); }",
			want: "",
		},
		{
			name: "shadowed Error",
			src:  "function g(Error: any) { try { f(); } catch (e) { throw new Error('boom'); } }",
			want: "",
		},
		{
			name: "underscore catch binding",
			src:  "try { f(); } catch (_err) { throw new Error('boom'); }",
			want: "",
		},
		{
			name: "multiple statements in catch",
			src:  "try { f(); } catch (e) { log(); throw new Error('boom'); }",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := parseTestFile(t, "test.ts", tc.src)
			node := firstThrowNode(file.Source)
			if node == nil {
				t.Fatal("no throw statement found")
			}
			if res := errorCauseFix(sitefix.Input{
				Finding: jsv.NewObject(),
				Node:    node,
				File:    file,
			}); res != nil {
				t.Fatalf("expected nil from errorCauseFix in check mode, got %+v", res)
			}
			res := errorCauseFixDirect(sitefix.Input{
				Finding: jsv.NewObject(),
				Node:    node,
				File:    file,
			})
			if tc.want == "" {
				if res != nil {
					t.Fatalf("expected nil, got %+v", res)
				}
				return
			}
			if res == nil {
				t.Fatal("expected fix result, got nil")
			}
			if !res.RequiresReview || res.Note != errorCauseNote || len(res.Edits) != 1 {
				t.Fatalf("unexpected result metadata: %+v", res)
			}
			got := applyEdit(tc.src, res.Edits[0])
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestPlanThrownStringEdit(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "simple string literal",
			src:  "throw 'boom';",
			want: "throw new Error('boom');",
		},
		{
			name: "adjacent keyword",
			src:  "throw'boom';",
			want: "throw new Error('boom');",
		},
		{
			name: "parenthesized literal",
			src:  "throw ('boom');",
			want: "throw (new Error('boom'));",
		},
		{
			name: "template literal ignored",
			src:  "throw `${x}`;",
			want: "",
		},
		{
			name: "shadowed Error",
			src:  "const Error = class {}; throw 'boom';",
			want: "",
		},
		{
			name: "throwNonErrorFix returns nil without review plan",
			src:  "throw 'boom';",
			want: "throw new Error('boom');",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := parseTestFile(t, "test.ts", tc.src)
			node := firstThrowNode(file.Source)
			edit, ok := planThrownStringEdit(file.Source, node)
			if tc.want == "" {
				if ok {
					t.Fatalf("expected no edit, got %+v", edit)
				}
				return
			}
			if !ok {
				t.Fatal("expected edit, got none")
			}
			if got := applyEdit(tc.src, edit); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if strings.HasPrefix(tc.name, "throwNonErrorFix") {
				if res := throwNonErrorFix(sitefix.Input{Finding: jsv.NewObject(), Node: node, File: file}); res != nil {
					t.Fatalf("expected nil from throwNonErrorFix in check mode, got %+v", res)
				}
			}
		})
	}
}
