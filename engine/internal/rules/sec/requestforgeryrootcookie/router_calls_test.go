package requestforgeryrootcookie

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestRouterCallsStaySeparateAndInSourceOrder(t *testing.T) {
	const source = `const left = Router(), right = Router();
left.use(first); right.post(second); left.use(last);`
	project := testprogram.New(t, map[string]string{"routers.ts": source})
	file := project.File(t, "routers.ts")
	module, method := "express", "Router"
	context := &model.SecurityRuleContext{
		Context: &rule.Context{Checker: project.Checker},
		LibraryCall: func(*ast.Node) *model.LibraryCall {
			return &model.LibraryCall{Module: &module, Method: &method}
		},
	}
	byRouter := routerCallsInFile(file, context)
	if len(byRouter) != 2 {
		t.Fatalf("got %d routers, want 2", len(byRouter))
	}
	for router, calls := range byRouter {
		switch router.Name().Text() {
		case "left":
			if len(calls) != 2 || testprogram.Text(file, calls[0]) != "left.use(first)" || testprogram.Text(file, calls[1]) != "left.use(last)" {
				t.Error("left calls were reordered or mixed")
			}
		case "right":
			if len(calls) != 1 || testprogram.Text(file, calls[0]) != "right.post(second)" {
				t.Error("wrong calls for right")
			}
		default:
			t.Error("unexpected router")
		}
	}
}
