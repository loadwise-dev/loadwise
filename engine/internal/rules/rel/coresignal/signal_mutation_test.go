package coresignal

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMutationFrameworkGuard(t *testing.T) {
	for _, text := range []string{
		"", "literal", "split", "'lit'", "\"lit-element\"", "'@lit/reactive-element/decorators/state.js'",
		"\"lit/decorators/\"", "'literal'", "'Lit'", "'@lit/'", "solid-js", "@angular/core", "é'lit'", "\xff\"lit\"",
	} {
		if got, want := hasMutationFrameworkMarker(text), signalMutationFrameworkMarkers.Test(text); got != want {
			t.Errorf("hasMutationFrameworkMarker(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestSignalMutationMarkers(t *testing.T) {
	for _, sample := range []struct {
		source            string
		marker, decorator bool
	}{
		{"lit", true, true}, {"lit-element/decorators.js", true, true},
		{"@lit/reactive-element/decorators/state.js", true, true},
		{"lit/decorators/property.js", true, true}, {"lit/decorators/query.js", true, false},
		{"@lit/other", true, false}, {"literal", false, false}, {"split", false, false},
		{"solid-js", true, false}, {"@angular/core", true, false},
	} {
		if signalMutationFrameworkMarkers.Test("import '"+sample.source+"'") != sample.marker || litDecoratorModule.Test(sample.source) != sample.decorator {
			t.Errorf("incorrect signal or decorator match for %q", sample.source)
		}
	}
}

func TestMutationReceiver(t *testing.T) {
	for _, sample := range []struct {
		source, receiver, method string
	}{
		{"items()[0].tags.push(item)", "items()[0].tags", "push"},
		{"items().map(toTag)", "", ""},
		{"items()['push'](item)", "items()", "push"},
		{"(items()?.['push'])?.(item)", "items()", "push"},
		{"items()[method](item)", "", ""},
		{"items()['map'](toTag)", "", ""},
		{"(this.値.items[0]) += 1", "this.値.items", ""},
		{"delete items().tag", "items()", ""},
		{"++items().count", "items()", ""},
		{"items()[0]--", "items()", ""},
		{"items = []", "", ""},
	} {
		node := parseEffectExpression(sample.source)
		change := mutationOf(node)
		if sample.receiver == "" {
			if change != nil {
				t.Errorf("%s: unexpected mutation", sample.source)
			}
			continue
		}
		if change == nil || change.site != node || change.method != sample.method ||
			tsx.Text(ast.GetSourceFileOfNode(node), change.receiver) != sample.receiver {
			t.Errorf("%s: expected receiver %q and method %q, got %+v", sample.source, sample.receiver, sample.method, change)
		}
	}
}

func TestMutationNotificationReachability(t *testing.T) {
	for _, sample := range []struct {
		body                  string
		opposite, unreachable bool
	}{
		{"if (ok) change(); else notify();", true, false},
		{"ok ? change() : notify();", true, false},
		{"if (ok) change(); notify();", false, false},
		{"change(); return; if (ok) notify();", false, true},
		{"change(); if (ok) {throw error;} notify();", false, false},
		{"change(); if (ok) {throw error; notify();}", false, true},
	} {
		owner := parseEffectExpression("() => {" + sample.body + "}")
		var change, notification *ast.Node
		tsx.ForEachDescendant(owner, func(node *ast.Node) {
			if !ast.IsCallExpression(node) {
				return
			}
			if node.Expression().Text() == "change" {
				change = node
			} else {
				notification = node
			}
		})
		if change == nil || notification == nil {
			t.Fatalf("%s: missing test calls", sample.body)
		}
		if inOppositeBranch(change, notification, owner) != sample.opposite ||
			isUnreachableAfter(notification, owner, change.End()) != sample.unreachable {
			t.Errorf("%s: expected opposite=%v unreachable=%v", sample.body, sample.opposite, sample.unreachable)
		}
	}
}

func TestLitSuperUpdateOrder(t *testing.T) {
	for _, sample := range []struct {
		body   string
		before bool
	}{
		{"change(); super.update();", true},
		{"super.update(); change();", false},
		{"super['update'](); change();", false},
		{"change(); super['update']();", true},
		{"super[method](); change();", true},
		{"flag ? super['update']() : change();", true},
		{"if (flag) {super.update();} else {change();}", true},
		{"while (flag) {if (ok) {super.update();} else {change();}}", false},
		{"if (flag) {super.update(); return;} change();", true},
		{"try {super.update(); throw error;} catch {change();}", false},
		{"try {super.update(); return;} finally {change();}", false},
		{"const deferred = () => super.update(); change();", true},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/lit.ts", Path: "/lit.ts"}, "class Box extends LitElement {update(){"+sample.body+"}}", core.ScriptKindTS)
		owner := file.Statements.Nodes[0].Members()[0]
		var site *ast.Node
		tsx.ForEachDescendant(owner, func(node *ast.Node) {
			if ast.IsCallExpression(node) && tsx.Text(file, node) == "change()" {
				site = node
			}
		})
		if site == nil {
			t.Fatal("no mutation site")
		}
		if actual := isBeforeRender(owner, ReactiveTarget{RuleID: litMutation}, mutation{site: site}); actual != sample.before {
			t.Errorf("%s: before render = %v, want %v", sample.body, actual, sample.before)
		}
	}
}

func TestMutationPathAndExecutedThis(t *testing.T) {
	receiver := parseEffectExpression("(items() as Item[])[0].tags")
	path := valuePath(receiver, ast.IsCallExpression)
	if path == nil || len(path.steps) != 2 || path.steps[0] != receiver || !ast.IsElementAccessExpression(path.steps[1]) {
		t.Fatalf("expected outer-to-inner path through tags and [0], got %+v", path)
	}
	arrow := parseEffectExpression("() => this.items")
	body := parseEffectExpression("() => 1")
	running := jskit.NewSet[*ast.Node]()
	if readsThis(body, running) || !readsThis(arrow, running) {
		t.Fatal("wrong direct this read")
	}
	closure := parseEffectExpression("() => () => this.items")
	if readsThis(closure, running) {
		t.Fatal("unexecuted closure reads this")
	}
	running.Add(closure.Body())
	if !readsThis(closure, running) {
		t.Fatal("invoked arrow must read this")
	}
}
