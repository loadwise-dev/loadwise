package queryloopsrequest

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func adyenSites(t testing.TB, body string) (*rule.Context, []*ast.Node) {
	const setup = `import { checkout } from "@adyen/api-library";
		declare const pair: [string, object];
		declare const args: unknown[];
		declare const other: { payments(body: object): void; send(...args: unknown[]): void };
	`
	project := testprogram.New(t, map[string]string{
		"payment.ts": setup + body,
		"node_modules/@adyen/api-library/index.d.ts": `export declare const checkout: {
			payments(body: object, options?: object): void;
			captureAuthorisedPayment(id: string, body: object, options?: object): void;
			refundCapturedPayment(id: string, body: object, options?: object): void;
		};`,
	})
	file := project.File(t, "payment.ts")
	var calls []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	}
	return rule.NewContext(project.Engine.Scan, project.Engine, file, "rel"), calls
}

func TestAdyenRejectsUnrelatedSpreadBeforeTypeLookup(t *testing.T) {
	call := paymentExpression("other.send(...args)")
	checkAdyen(call, call.Expression(), &rule.Context{})
}

// Run unchanged against either implementation with -run '^$' -bench BenchmarkAdyenDispatch.
func BenchmarkAdyenDispatch(b *testing.B) {
	const batches = 40
	for _, sample := range []struct {
		name, body string
		reports    int
	}{
		{"unrelated", "other.send(1, 2); other.send({});", 0},
		{"unrelated spread", "other.send(...args); other.send(...pair);", 0},
		{"mixed", "other.send(...args); other.payments({}); checkout.captureAuthorisedPayment(...pair);", 1},
	} {
		b.Run(sample.name, func(b *testing.B) {
			context, calls := adyenSites(b, strings.Repeat(sample.body, batches))
			reports := 0
			context.Reporter = func(*rule.Context, rule.Report) { reports++ }
			b.ReportAllocs()
			for b.Loop() {
				reports = 0
				for _, call := range calls {
					checkAdyen(call, call.Expression(), context)
				}
				if reports != sample.reports*batches {
					b.Fatalf("got %d reports, want %d", reports, sample.reports*batches)
				}
			}
		})
	}
}

func TestAdyenMethodDispatch(t *testing.T) {
	const body = `
		checkout.payments({});
		checkout.captureAuthorisedPayment(...pair);
		checkout.refundCapturedPayment("id", {});
		checkout.payments({}, {idempotencyKey: "key"});
		checkout.captureAuthorisedPayment(...pair, {idempotencyKey: "key"});
		checkout.refundCapturedPayment("id");
		checkout.payments(...args);
		other.payments({});
		other.send(...args);
	`
	context, calls := adyenSites(t, body)
	want := []bool{true, true, true, false, false, false, false, false, false}
	if len(calls) != len(want) {
		t.Fatalf("got %d calls, want %d", len(calls), len(want))
	}
	for index, call := range calls {
		reported := false
		context.Reporter = func(*rule.Context, rule.Report) { reported = true }
		checkAdyen(call, call.Expression(), context)
		if reported != want[index] {
			t.Errorf("call %d reported=%v, want %v", index, reported, want[index])
		}
	}
}
