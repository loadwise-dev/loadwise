package queryloopsrequest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func boundExecutes(t *testing.T, source string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"pay.ts": source})
	file := project.File(t, "pay.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var found []string
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && isSdkExecute(node, context) {
				found = append(found, tsx.Text(file, node))
			}
		}
	})
	return found
}

func TestBoundExecuteInFilesWithAndWithoutBind(t *testing.T) {
	const client = `import paypal from "@paypal/checkout-server-sdk";
const client = new paypal.core.PayPalHttpClient(environment);
`
	for _, example := range []struct {
		source string
		want   []string
	}{
		{client + "const send = client.execute.bind(client); send(request); other(request);", []string{"send(request)"}},
		{client + "const send = client.execute.\\u0062ind(client); send(request);", []string{"send(request)"}},
		{client + "const send = client.execute; send(request);", nil},
	} {
		if found := boundExecutes(t, example.source); !slices.Equal(found, example.want) {
			t.Errorf("%s\nexecutes = %q, want %q", example.source, found, example.want)
		}
	}
}

func TestManyPlainCallsInOneLongFile(t *testing.T) {
	const calls = 120_000
	var source strings.Builder
	for index := range calls {
		fmt.Fprintf(&source, "send(%d); // %s\n", index, strings.Repeat("order ", 10))
	}
	if found := boundExecutes(t, source.String()); len(found) != 0 {
		t.Errorf("%d executes found, want none", len(found))
	}
}

func TestManyRequestsInOneLongFunction(t *testing.T) {
	const requests = 20_000
	project := testprogram.New(t, map[string]string{"send.ts": "declare const body: any;\nexport async function send() {\n" +
		strings.Repeat("await fetch('https://api.example.com/orders', { method: 'POST', body });\n", requests) + "}\n"})
	file := project.File(t, "send.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	shown := 0
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && showsServerCode(node, context) {
				shown++
			}
		}
	})
	if shown != 0 {
		t.Errorf("%d requests taken for server code, want none", shown)
	}
}
