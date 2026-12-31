package queryloopsrequest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func paymentSource(source string) *ast.SourceFile {
	const filename = "/payment.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, source, core.ScriptKindTS)
}

func paymentExpression(source string) *ast.Node {
	return paymentSource(source).Statements.Nodes[0].Expression()
}

func TestPaymentSkipsUnrelatedCalls(t *testing.T) {
	call := paymentExpression("log()")
	t.Run("SDK", func(t *testing.T) { CheckPaymentIdempotency(call, &rule.Context{}) })
	t.Run("HTTP", func(t *testing.T) { CheckRawHttpPaymentIdempotency(call, &rule.Context{}) })
}

func TestPaymentEndpoint(t *testing.T) {
	for _, test := range []struct{ url, want string }{
		{"'HTTPS://API.STRIPE.COM/v1/refunds/?a=2'", "/v1/refunds"},
		{"`https://api.stripe.com/v1/transfers/${transfer}/reversals#done`", "/v1/transfers/{id}/reversals"},
		{"'https://api.stripe.com/v1/charges/extra'", ""},
		{"'https://api.stripe.com.fake/v1/charges'", ""},
		{"'https://api.stripe.com/v1/Charges'", ""},
	} {
		if got := moneyEndpoint(paymentExpression(test.url), nil); got != test.want {
			t.Errorf("%s: got %q, want %q", test.url, got, test.want)
		}
	}
}

func TestFetchTupleHeadersFollowOnlyUnsharedConstants(t *testing.T) {
	const source = `const headers = [['Content-Type', 'application/json']];
const named = [['Accept', 'application/json']];
const keyed = [['Idempotency-Key', key]];
const mutable = [['Accept', 'application/json']];
mutable.push(['Idempotency-Key', key]);
send({ headers });
send({ headers: named });
send({ headers: keyed });
send({ headers: mutable });`
	project := testprogram.New(t, map[string]string{"payment.ts": source})
	file := project.File(t, "payment.ts")
	want := []keyHeaderKind{absentHeader, absentHeader, unknownHeader, unknownHeader}
	calls := file.Statements.Nodes[len(file.Statements.Nodes)-len(want):]
	for index, statement := range calls {
		options := statement.Expression().Arguments()[0]
		got := idempotencyHeader(&stripePostDetails{transport: fetchTransport, options: options}, project.Checker)
		if got.kind != want[index] {
			t.Errorf("%s: got %d, want %d", testprogram.Text(file, options), got.kind, want[index])
		}
	}
}

func TestPaymentHeaderPrecedence(t *testing.T) {
	for _, test := range []struct {
		transport paymentTransport
		headers   string
		want      keyHeaderKind
	}{
		{axiosTransport, "{'Idempotency-Key':'fixed', 'IDEMPOTENCY-KEY':false}", omittedHeader},
		{axiosTransport, "{post: {'Idempotency-Key':'fixed'}}", constantKeyHeader},
		{axiosTransport, "{common: {'idempotency-key':'fixed'}, post: {'idempotency-key':null}}", constantKeyHeader},
		{fetchTransport, "{'Idempotency-Key':'fixed', ...rest}", unknownHeader},
		{fetchTransport, "{...rest,'Idempotency-Key':''}", constantKeyHeader},
		{fetchTransport, "[['content-type','json']]", absentHeader},
		{fetchTransport, "[['IDEMPOTENCY-KEY','abc']]", unknownHeader},
		{fetchTransport, "{'Idempotency-Key':makeKey()}", namedHeader},
	} {
		options := paymentExpression("send({headers: " + test.headers + "})").Arguments()[0]
		got := idempotencyHeader(&stripePostDetails{transport: test.transport, options: options}, nil)
		if got.kind != test.want {
			t.Errorf("%s: got %+v, want %d", test.headers, got, test.want)
		}
	}
}

func TestPaymentReversalOptions(t *testing.T) {
	for _, test := range []struct {
		source   string
		index    int
		mayCarry bool
	}{
		{"reverse(id, {})", 1, false},
		{"reverse(id, options, null)", 2, false},
		{"reverse(id, {idempotencyKey:'x'}, ...[])", 1, true},
		{"reverse(id, {}, {idempotencyKey:'x'})", 2, true},
	} {
		call := paymentExpression(test.source)
		index := stripeOptionsIndex(call, "createReversal")
		if index != test.index || argumentsMayCarry(call, index, "idempotencyKey", nil) != test.mayCarry {
			t.Errorf("incorrect reversal options for %s", test.source)
		}
	}
}

func TestPaymentRequestMutationOrder(t *testing.T) {
	for _, test := range []struct {
		source string
		after  bool
	}{
		{"const req = {}; execute(req); req.update()", true},
		{"const req = {}; req.update(); execute(req)", false},
		{"const req = {}; while (ok) { execute(req); req.update() }", false},
		{"while (ok) { const req = {}; execute(req); req.update() }", true},
		{"const req = {}; execute(req); function later(){ req.update() }", false},
	} {
		var declaration, execute, reference *ast.Node
		for _, node := range tsx.Preorder(paymentSource(test.source)) {
			if ast.IsVariableDeclaration(node) {
				declaration = node
			}
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) {
				execute = node
			}
			if ast.IsPropertyAccessExpression(node) {
				reference = node.Expression()
			}
		}
		if runsAfter(reference, execute, declaration) != test.after {
			t.Errorf("wrong order for %s", test.source)
		}
	}
}
