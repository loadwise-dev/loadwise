package coreresource

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func checkPostParses(context *rule.Context) {
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) {
			checkJsonParse(node, context)
		}
	}
}

func TestRawPostBodyParse(t *testing.T) {
	const post = "export async function POST(request: Request) { "
	const read = "const body = await request.text(); "
	const parse = "return JSON.parse(body); }"
	const direct = post + "return JSON.parse(await request.text()); }"
	const nextManifest = `{"dependencies":{"next":"16.0.0"}}`
	files := map[string]string{
		"package.json":             nextManifest,
		"apps/viewer/package.json": nextManifest,
		"app/direct/route.ts":      direct,
		"apps/viewer/src/app/messages/route.ts": `export async function POST(request: Request, { params }: { params: Promise<{ id: string }> }) {
			const { id } = await params;
			const body = await request.text();
			const messages = body ? JSON.parse(body).messages : undefined;
			return Response.json({ id, messages });
		}`,
		"app/fallback/route.ts":        post + read + "try { return JSON.parse(body) } catch { return null } }",
		"app/schema/route.ts":          "declare const schema: any; " + post + read + "if (!schema.safeParse(body).success) return null; " + parse,
		"app/checked/route.ts":         "declare function verify(text: string): void; " + post + "const body = await request.text(), checked = verify(body); " + parse,
		"app/validated/route.ts":       "declare const valid: (text: string) => boolean; " + post + read + "return valid(body) ? JSON.parse(body) : null; }",
		"app/wrapped/route.ts":         "declare const schema: any; " + post + read + "return schema.parse(JSON.parse(body)); }",
		"app/custom/route.ts":          "interface Request { text: Body['text'] }; " + direct,
		"app/unknown/route.ts":         "export async function POST(request: any) { " + read + parse,
		"app/response/route.ts":        "export async function POST(request: Response) { " + read + parse,
		"app/modified/route.ts":        post + "request.text = async () => '{}'; " + read + parse,
		"app/recovered/route.ts":       post + "const body = await request.text().catch(() => '{}'); " + parse,
		"app/local/route.ts":           "export {}; async function POST(request: Request) { " + read + parse,
		"app/helper.ts":                direct,
		"app/_shared/route.ts":         direct,
		"src/app/ignored/route.ts":     direct,
		"lib/app/route.ts":             direct,
		"packages/shared/package.json": "{}",
		"packages/shared/app/route.ts": direct,
		"packages/shared/wrapper.ts": `import { POST } from "./app/route.js";
			export async function wrapped(request: Request) {
				try { return await POST(request) } catch { return null }
			}`,
	}
	project := testprogram.New(t, files, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	project.Engine.FS = &programFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	for path := range files {
		if !strings.HasSuffix(path, ".ts") {
			continue
		}
		file := project.File(t, path)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			context.Scan.ProofOnlyRules = map[string]bool{parseRule: proofOnly}
			reports, confirmed := 0, 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID != parseRule {
					return
				}
				reports++
				if report.Details != nil && report.Details.String("confidence") == "confirmed" {
					confirmed++
					if report.ContextualReason != "" || report.Details.String("confidenceReason") != evidence.RawPostBody {
						t.Errorf("%s: expected handler-level evidence", path)
					}
				}
			}
			checkPostParses(context)
			want := 0
			if path == "app/direct/route.ts" || path == "apps/viewer/src/app/messages/route.ts" {
				want = 1
			}
			if confirmed != want || reports > 1 || (proofOnly && reports != want) {
				t.Errorf("%s proofOnly=%t: got %d reports, %d confirmed, want %d confirmed", path, proofOnly, reports, confirmed, want)
			}
		}
	}
}
