package evidencefrontendseo

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type vendorTestFS struct {
	vfs.FS
	program *rule.Program
}

func (files vendorTestFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }
func (files vendorTestFS) LoadwiseProgram() *rule.Program { return files.program }

func TestTransactionFetchReceivers(t *testing.T) {
	const source = `
declare const key: string
function checkout() {
  globalThis["fetch"]("url");
  (globalThis).fetch("url")
  globalThis.fetch("url")
  fetch("url")
  globalThis[key]("url")
  globalThis["fetchLater"]("url")
}
function shadow(globalThis: any, fetch: any) {
  globalThis["fetch"]("local")
  globalThis.fetch("local")
  fetch("local")
}
`
	project := testprogram.New(t, map[string]string{"orders.ts": source})
	file := project.File(t, "orders.ts")
	var calls []string
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) && externalLabel(node, project.Engine.Checker) == "fetch" {
			calls = append(calls, testprogram.Text(file, node.Expression()))
		}
	}
	want := []string{`globalThis["fetch"]`, "(globalThis).fetch", "globalThis.fetch", "fetch"}
	if !slices.Equal(calls, want) {
		t.Fatalf("global fetch calls %v, want %v", calls, want)
	}
}

func TestTransactionWaitsForVendorRequests(t *testing.T) {
	const source = `
import stripe from "stripe";
import openai from "openai";
import resend from "resend";
import anthropic from "@anthropic-ai/sdk";
import mail from "@sendgrid/mail";
import twilio from "twilio";
import google from "@google/genai";
import { ofetch } from "ofetch";
declare const db: { $transaction(callback: () => Promise<void>): Promise<void> };
declare const local: { create(): Promise<void> };
async function checkout() {
  await stripe.refunds.create();
  await db.$transaction(async () => {
    await stripe.refunds.create();
    await openai.responses.create();
    await resend.emails.send();
    await anthropic.messages.create();
    await mail.send();
    await twilio.messages.create();
    await google.models.generateContent();
    await ofetch("https://example.test");
    await stripe.webhooks.constructEvent();
    await stripe.webhooks.constructEventAsync();
    await openai.local.create();
    await local.create();
  });
}`
	project := testprogram.New(t, map[string]string{
		"orders.ts":                                 source,
		"node_modules/stripe/index.d.ts":            "declare const client: { refunds: {create(): Promise<void>}, webhooks: {constructEvent(): object, constructEventAsync(): Promise<object>} }; export default client",
		"node_modules/openai/index.d.ts":            "declare const client: { responses: {create(): Promise<void>}, local: {create(): object} }; export default client",
		"node_modules/resend/index.d.ts":            "declare const client: {emails: {send(): Promise<void>}}; export default client",
		"node_modules/@anthropic-ai/sdk/index.d.ts": "declare const client: {messages: {create(): Promise<void>}}; export default client",
		"node_modules/@sendgrid/mail/index.d.ts":    "declare const client: {send(): Promise<void>}; export default client",
		"node_modules/twilio/index.d.ts":            "declare const client: {messages: {create(): Promise<void>}}; export default client",
		"node_modules/@google/genai/index.d.ts":     "declare const client: {models: {generateContent(): Promise<void>}}; export default client",
		"node_modules/ofetch/index.d.ts":            "export declare function ofetch(url: string): Promise<void>",
	})
	file := project.File(t, "orders.ts")
	project.Engine.FS = vendorTestFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "external-call-in-transaction" {
			got = append(got, testprogram.Text(file, report.Node.Parent))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	want := []string{"stripe.refunds.create", "openai.responses.create", "resend.emails.send", "anthropic.messages.create",
		"mail.send", "twilio.messages.create", "google.models.generateContent", `ofetch("https://example.test")`}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func transactionExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/query.ts", Path: "/query.ts"}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0].Expression()
}

func TestSharedReceiverRoot(t *testing.T) {
	if !IsSharedReceiver(transactionExpression("(this.store as Store).repo()![key]"), nil) {
		t.Fatal("a chain rooted at this should be shared")
	}
	if IsSharedReceiver(transactionExpression("new Store().repo"), nil) {
		t.Fatal("a freshly constructed object should not be shared")
	}
}

func TestTransactionTargetPreservesCallTextAndOrder(t *testing.T) {
	call := transactionExpression("(service.提供 as Provider)()")
	work := &foundWork{classifiedWork: classifiedWork{kind: ioWork, label: "fetch"}}
	if got := describeTarget(work, call); got != "`fetch`" {
		t.Fatalf("direct target = %q", got)
	}
	work.via = []string{"提供", "load"}
	if got := describeTarget(work, call); got != "`service.提供()`, which reaches `fetch` through `提供()` -> `load()`," {
		t.Fatalf("indirect target = %q", got)
	}
}

func TestTransactionMessageManagerExample(t *testing.T) {
	work := &foundWork{classifiedWork: classifiedWork{kind: escapeWork, label: "this.repo.save()"}}
	manager := "runner.manager"
	if got := message(work, nil, &manager); !strings.HasSuffix(got, "Run it through `runner.manager` (for example `runner.manager.getRepository(Entity)`), or pass `runner.manager` to the helper that writes.") {
		t.Fatalf("manager advice = %q", got)
	}
	if got := message(work, nil, nil); !strings.HasSuffix(got, "Run it through the TypeORM transaction's manager, or pass the TypeORM transaction's manager to the helper that writes.") {
		t.Fatalf("fallback advice = %q", got)
	}
}

func TestTransactionHandlersInnermostFirst(t *testing.T) {
	fn := transactionExpression("() => { try {} catch { try {} finally { send() } } }")
	var call *ast.Node
	tsx.ForEachDescendant(fn, func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			call = node
		}
	})
	handlers := enclosingHandlers(call, fn)
	if len(handlers) != 2 || !ast.IsTryStatement(tsx.Parent(handlers[0])) || !ast.IsCatchClause(tsx.Parent(handlers[1])) {
		t.Fatalf("expected inner finally then outer catch, got %v", handlers)
	}
}

func TestTransactionMentionsIgnoresPropertyKeys(t *testing.T) {
	for _, source := range []string{"({ tx: true })", "({}).tx", "({})[tx]"} {
		if Mentions(transactionExpression(source), nil, nil) {
			t.Fatalf("unexpected binding in %s", source)
		}
	}
}
