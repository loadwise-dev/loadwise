package exposureprototype

import (
	"maps"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// confirmations runs the checks over main.ts and returns the confidence reason of each finding, "" for one that is not
// confirmed.
func confirmations(t *testing.T, source string) []string {
	t.Helper()
	return confirmationsIn(t, source, nil)
}

func confirmationsIn(t *testing.T, source string, others map[string]string) []string {
	t.Helper()
	files := map[string]string{
		"main.ts":                                 source,
		"node_modules/@nestjs/common/index.d.ts":  "export declare class ValidationPipe { constructor(options?: object) } export declare function Body(...args: any[]): any; export declare function UsePipes(...args: any[]): any; export declare function Query(name: string): any;",
		"node_modules/class-validator/index.d.ts": "export declare function IsString(): any;",
		"node_modules/swig/index.d.ts":            "declare const swig: { setDefaults(options: object): void; renderFile: any }; export default swig;",
		"package.json":                            "{}",
	}
	maps.Copy(files, others)
	project := testprogram.New(t, files)
	file := project.File(t, "main.ts")
	reasons := []string{}
	base := &rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(_ *rule.Context, report rule.Report) {
			reason := ""
			if report.Details != nil {
				if value, found := report.Details.Get("confidenceReason"); found {
					reason = value.(string)
				}
			}
			reasons = append(reasons, reason)
		},
	}
	context := &model.SecurityRuleContext{Context: base, FileContext: &model.FileContext{
		UnderNonProductionGuard: func(*ast.Node) bool { return false },
	}, LibraryCall: func(call *ast.Node) *model.LibraryCall { return securitybindings.LibraryCall(call, base) }}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		switch node.Kind {
		case ast.KindCallExpression:
			urlSecretsCheckCall(node, context)
			templateAutoescapeCheck(node, context)
		case ast.KindNewExpression:
			validationPipeCheck(node, context)
		}
	})
	return reasons
}

func TestExposurePrototypeProofs(t *testing.T) {
	const handler = "declare const app: any; declare const body: any;\n"
	const nest = "import { ValidationPipe, Body, UsePipes } from '@nestjs/common'; import { IsString } from 'class-validator';\n" +
		"class Dto { @IsString() name!: string }\nclass Plain { name!: string }\n"
	const swig = "import swig from 'swig'; declare const app: any;\n"
	for _, test := range []struct{ source, want string }{
		{"declare const key: string; fetch(`https://a.test/x?client_secret=${key}`);", evidence.DurableSecretInURL},
		{"declare const key: string; fetch(`https://a.test/x?access_token=${key}`);", ""},
		{"declare const key: string; const base = 'https://vendor.test'; fetch(`${base}/x?api_key=${key}`);", ""},
		{"declare const key: string; fetch(`/x?apiKey=${key}`);", evidence.DurableSecretInURL},
		// A request that stays on this machine, and a base URL or client that may be a vendor's.
		{"declare const key: string; fetch(`http://localhost:3000/x?client_secret=${key}`);", ""},
		{"declare const key: string; class A { base = 'https://vendor.test'; get() { return fetch(`${this.base}/x?api_key=${key}`); } }", ""},
		{"declare const key: string; declare const client: any; client.get('/x', { params: { api_key: key } });", ""},
		{"declare const key: string; const base = 'https://graph.facebook.com'; fetch(`${base}/oauth?client_secret=${key}`);", ""},
		// Parameters that carry no secret.
		{"declare const publishableKey: string; fetch(`/x?apiKey=${publishableKey}`);", ""},
		{"declare const hasPassword: boolean; fetch(`/x?password=${hasPassword}`);", ""},
		{"declare const paymentIntent: any; fetch(`/x?client_secret=${paymentIntent.client_secret}`);", ""},
		{"export function GET(request: Request) { const url = new URL(request.url); if (url.searchParams.get('apiKey')) return 400; }", ""},
		{"export function GET(request: Request) { const { searchParams } = new URL(request.url); const key = searchParams.get('apiKey'); if (key) return 400; }", ""},
		{"export function GET(request: Request) { const { searchParams } = new URL(request.url); const key = searchParams.get('apiKey'); if (!key) return 401; return find(key); }", evidence.DurableSecretInURL},
		{"export function GET(request: Request) { return new URL(request.url).searchParams.get('apiKey') }", evidence.DurableSecretInURL},
		{handler + "export function POST(request: Request) { return new URL(body.link).searchParams.get('apiKey') }", ""},
		{nest + "class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Dto) { return save(dto) } }", evidence.RequestDTOKeepsExtraFields},
		{nest + "class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Dto) { return save(dto.name) } }", ""},
		{nest + "class A { create(@Body(new ValidationPipe({ transform: true })) dto: Dto) { return save({ ...dto }) } }", evidence.RequestDTOKeepsExtraFields},
		{nest + "class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Plain) {} }", ""},
		{nest + "class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Dto) { const { name } = dto; return save(name) } }", ""},
		{nest + "class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Dto) { const { name, ...rest } = dto; return save(rest) } }", evidence.RequestDTOKeepsExtraFields},
		{nest + "declare const schemaClass: any; class Zod extends schemaClass() {} class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Zod) { return save(dto) } }", ""},
		{nest + "const pipe = new ValidationPipe();", ""},
		{swig + "app.engine('html', swig.renderFile); swig.setDefaults({ autoescape: false });", evidence.PageTemplatesUnescaped},
		{swig + "swig.setDefaults({ autoescape: false });", ""},
		{swig + "declare const pages: any; app.engine('html', pages.renderFile); swig.setDefaults({ autoescape: false });", ""},
	} {
		got := confirmations(t, test.source)
		if !slices.Equal(got, []string{test.want}) {
			t.Errorf("%s: reasons %q, want %q", test.source, got, test.want)
		}
	}
}

func TestValidationPipeProofReadsTheWholeApp(t *testing.T) {
	const controller = "import { ValidationPipe, Body, UsePipes } from '@nestjs/common'; import { IsString } from 'class-validator';\n" +
		"export class Dto { @IsString() name!: string }\n" +
		"class A { @UsePipes(new ValidationPipe()) create(@Body() dto: Dto) { return save(dto) } }"
	const body = "import { Body } from '@nestjs/common'; import { IsString } from 'class-validator';\n" +
		"class Dto { @IsString() name!: string } class A { create(@Body() dto: Dto) { return save(dto) } }"
	const global = "import { ValidationPipe } from '@nestjs/common'; declare const app: any; app.useGlobalPipes(new ValidationPipe());"
	for _, test := range []struct {
		name, source, want string
		others             map[string]string
	}{
		{"a global pipe strips first", controller, "", map[string]string{"start.ts": "app.useGlobalPipes(new ValidationPipe({ whitelist: true }));"}},
		{"another app strips", controller, evidence.RequestDTOKeepsExtraFields, map[string]string{
			"other/start.ts": "app.useGlobalPipes(new ValidationPipe({ whitelist: true }));", "other/package.json": "{}"}},
		{"the app takes a body", global, evidence.RequestDTOKeepsExtraFields, map[string]string{"users.ts": body}},
		{"only another app takes a body", global, "", map[string]string{"other/users.ts": body, "other/package.json": "{}"}},
	} {
		if got := confirmationsIn(t, test.source, test.others); !slices.Equal(got, []string{test.want}) {
			t.Errorf("%s: reasons %q, want %q", test.name, got, test.want)
		}
	}
}
