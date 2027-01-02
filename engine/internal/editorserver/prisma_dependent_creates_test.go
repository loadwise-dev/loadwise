package editorserver

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestDependentPrismaCreatesStayManualInEditor(t *testing.T) {
	const file = "orders.ts"
	const ruleID = "prisma-query-in-loop"
	const message = "This map can start many Prisma creates concurrently. Consider limiting active callbacks while preserving each returned ID, the order of dependent writes and per-item failure handling."
	const create = "  const result = await prisma.order.create({ data: { label: order.label } });"
	const code = "await Promise.all(orders.map(async (order) => {\n" + create + "\n" +
		"  await prisma.item.createMany({ data: order.items.map(item => ({ orderId: result.id, name: item.name })) });\n" +
		"}));\n"
	root, document := savedProject(t, file, code)
	raw := reportedAt(file, 2, strings.Index(create, "create")+1, ruleID, message)
	raw["confidenceReason"] = evidence.PrismaDependentCreates
	finding := jsv.NewObject()
	for key, value := range raw {
		finding.Set(key, value)
	}
	env := checkrun.StandaloneEnv(root)
	loader := env.Loader()
	registry := source.BuildersWith(env.SourceBuilderOptions())
	if site, ok := sitefix.Locate(finding, loader); registry[ruleID] == nil || !ok || site.Node == nil || site.Node.Text() != "create" {
		t.Fatal("the fixture must exercise the create call")
	}
	if fix := sitefix.BuildFix(finding, loader, registry, true, sitefix.NewComments()); fix != nil {
		t.Fatal("the returned ID feeds another write, so the builder cannot batch these creates")
	}

	entries := diagnosticsOf(root, perfSource, "default", only(document), raw)
	if len(entries) != 1 {
		t.Fatalf("expected one dependent create, got %d", len(entries))
	}
	entry := entries[0]
	hover, _, found := hoverFor(document, entries, entry.diagnostic.Range.Start, root)
	if !found || strings.Contains(hover, "findMany") || strings.Contains(hover, "replacement") {
		t.Fatal(hover)
	}
	contains(t, hover, "limiting active callbacks", manualFixNote)
	rows := recommendationRows(document, entries, root, true)
	if len(rows) != 1 || rows[0].Status != "Manual fix" || rows[0].Replacement != "" || len(codeLenses(entries, entry.uri, document, root)) != 0 {
		t.Fatal("expected manual guidance without a replacement or code lens")
	}
	params := &codeActionParams{Range: entry.diagnostic.Range}
	params.TextDocument.URI = entry.uri
	params.Context.Only = &[]string{quickFixKind, fixAllKind}
	for _, action := range codeActions(entries, params, diskWorkspace(root), root) {
		if action.Edit != nil || action.Kind == fixAllKind || action.Command == nil || action.Command.Command != commandDismiss {
			t.Fatalf("unexpected edit or apply command: %s", action.Title)
		}
	}
}

func TestPrismaLoopReadRetainsEditorExample(t *testing.T) {
	const code = "for (const id of ids) await prisma.order.findUnique({ where: { id } });"
	root, document := savedProject(t, "orders.ts", code)
	raw := reportedAt("orders.ts", 1, strings.Index(code, "findUnique")+1, "prisma-query-in-loop", "Prisma findUnique() runs once per iteration.")
	entries := diagnosticsOf(root, perfSource, "default", only(document), raw)
	if len(entries) != 1 {
		t.Fatalf("expected one repeated read, got %d", len(entries))
	}
	example, _ := examplesFor(document, entries[0].diagnostic.Range, entries[0].anchor)
	if example == nil || !strings.Contains(example.Code, "findMany") {
		t.Fatal("the repeated read should retain the findMany example")
	}
}
