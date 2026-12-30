package maint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func runMethodLongParamFix(t *testing.T, source string, methodName string) *sitefix.Result {
	t.Helper()
	folder := t.TempDir()
	const fileName = "service.ts"
	if err := os.WriteFile(filepath.Join(folder, "package.json"), []byte(`{"private":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, fileName), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := newDiskLoader(folder)
	file := loader.Load(fileName)
	var methodNode *ast.Node
	tsx.ForEachDescendant(file.Source.AsNode(), func(node *ast.Node) {
		if methodNode == nil && node.Kind == ast.KindMethodDeclaration && node.Name() != nil && node.Name().Text() == methodName {
			methodNode = node
		}
	})
	if methodNode == nil {
		t.Fatalf("method %q not found", methodName)
	}
	finding, err := jsv.Parse(`{"ruleId":"long-parameter-list","file":"service.ts","message":"This function takes 6 parameters (limit 5)."}`)
	if err != nil {
		t.Fatal(err)
	}
	build := newRun(loader, Options{
		Project:      diskProject{root: folder},
		FS:           osvfs.FS(),
		ProjectFiles: []string{fileName},
	}).registry()["long-parameter-list"]
	return build(sitefix.Input{
		Finding: finding.(*jsv.Object),
		Node:    methodNode.Name(),
		File:    file,
		Offset:  start(methodNode.Name()),
		Load:    loader,
	})
}

func TestLongParameterListAllowsReturnTypeOfThisMethod(t *testing.T) {
	source := `class BookingService {
  async reschedule(id: number, target: string, lang: string, userId: number) {
    let moved: Awaited<ReturnType<typeof this.rescheduleOnce>>;
    moved = await this.rescheduleOnce(id, target, undefined, [1], lang, userId);
    return moved;
  }

  private async rescheduleOnce(
    id: number,
    target: string,
    closedCheckout: string | undefined,
    locationIds: number[] | undefined,
    lang: string,
    userId: number,
  ) {
    return { id, target, closedCheckout, locationIds, lang, userId };
  }
}
`
	result := runMethodLongParamFix(t, source, "rescheduleOnce")
	if result == nil {
		t.Fatal("expected a review-gated fix for private method referenced only in ReturnType<typeof this.rescheduleOnce>")
	}
	if !result.RequiresReview {
		t.Fatal("expected RequiresReview=true for TypeScript-private method fix")
	}
	var edits []builderEdit
	for _, edit := range result.Edits {
		edits = append(edits, builderEdit{Start: edit.Start, End: edit.End, Text: edit.NewText})
	}
	updated := editedText(source, edits)
	if !strings.Contains(updated, "ReturnType<typeof this.rescheduleOnce>") {
		t.Fatalf("expected ReturnType query to remain intact, got:\n%s", updated)
	}
	if !strings.Contains(updated, "this.rescheduleOnce({ id, target, closedCheckout: undefined, locationIds: [1], lang, userId })") {
		t.Fatalf("expected direct call to be rewritten to options object, got:\n%s", updated)
	}
}

func TestLongParameterListRefusesNonReturnTypeQueries(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "Parameters<typeof this.method>",
			source: `class Service {
  async run(a: number, b: number, c: number, d: number, e: number, f: number) {
    type Args = Parameters<typeof this.helper>;
    return this.helper(a, b, c, d, e, f);
  }
  private async helper(a: number, b: number, c: number, d: number, e: number, f: number) {
    return a + b + c + d + e + f;
  }
}
`,
		},
		{
			name: "bare typeof this.method",
			source: `class Service {
  async run(a: number, b: number, c: number, d: number, e: number, f: number) {
    type Fn = typeof this.helper;
    return this.helper(a, b, c, d, e, f);
  }
  private async helper(a: number, b: number, c: number, d: number, e: number, f: number) {
    return a + b + c + d + e + f;
  }
}
`,
		},
		{
			name: "shadowed ReturnType alias",
			source: `type ReturnType<T> = T;
class Service {
  async run(a: number, b: number, c: number, d: number, e: number, f: number) {
    type Out = ReturnType<typeof this.helper>;
    return this.helper(a, b, c, d, e, f);
  }
  private async helper(a: number, b: number, c: number, d: number, e: number, f: number) {
    return a + b + c + d + e + f;
  }
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if result := runMethodLongParamFix(t, tc.source, "helper"); result != nil {
				t.Fatalf("expected nil fix for %s, got %+v", tc.name, result)
			}
		})
	}
}

func TestLogicalAssignmentRewrites(t *testing.T) {
	cases := []struct {
		name        string
		stmt        string
		want        string
		wantRemoved int
	}{
		{name: "or-assign", stmt: "if (!x) x = fallback;", want: "x ||= fallback;", wantRemoved: 1},
		{name: "and-assign", stmt: "if (x) x = next;", want: "x &&= next;", wantRemoved: 1},
		{name: "nullish-loose-right", stmt: "if (x == null) x = fallback;", want: "x ??= fallback;", wantRemoved: 1},
		{name: "nullish-loose-left", stmt: "if (null == x) x = fallback;", want: "x ??= fallback;", wantRemoved: 1},
		{name: "nullish-strict-null-then-undef", stmt: "if (x === null || x === undefined) x = fallback;", want: "x ??= fallback;", wantRemoved: 2},
		{name: "nullish-strict-undef-then-null", stmt: "if (x === undefined || x === null) x = fallback;", want: "x ??= fallback;", wantRemoved: 2},
		{name: "nullish-duplicate-null-refused", stmt: "if (x === null || x === null) x = fallback;"},
		{name: "nullish-mismatched-target-refused", stmt: "if (x === null || y === undefined) x = fallback;"},
		{name: "and-mismatched-target-refused", stmt: "if (a) b = c;"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := "function f(x: number | null | undefined, y: number | null | undefined, a: boolean, b: number, c: number, fallback: number, next: number) {\n  " + tc.stmt + "\n}\n"
			folder := t.TempDir()
			if err := os.WriteFile(filepath.Join(folder, "sample.ts"), []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			loader := newDiskLoader(folder)
			file := loader.Load("sample.ts")
			var ifNode *ast.Node
			tsx.ForEachDescendant(file.Source.AsNode(), func(node *ast.Node) {
				if ifNode == nil && node.Kind == ast.KindIfStatement {
					ifNode = node
				}
			})
			if ifNode == nil {
				t.Fatal("if statement not found")
			}
			got := logicalAssignment(ifNode)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected %q, got nil", tc.want)
			}
			if got.NewText != tc.want {
				t.Fatalf("got %q, want %q", got.NewText, tc.want)
			}
			if got.removed != tc.wantRemoved {
				t.Fatalf("got removed=%d, want %d", got.removed, tc.wantRemoved)
			}
		})
	}
}
