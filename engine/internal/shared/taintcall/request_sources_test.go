package taintcall_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestRequestSources(t *testing.T) {
	const route, page = "app/api/route.ts", "app/items/[id]/page.tsx"
	const inEgg = "import { Controller } from 'egg';\nexport default class Home extends Controller { async index() { "
	for _, test := range []struct {
		name, file, source string
		traced             bool
	}{
		{"destructured searchParams", route, "export async function GET(request: Request) { const { searchParams } = new URL(request.url); sink(searchParams.get('q')); }", true},
		{"renamed searchParams", route, "export async function GET(request: Request) { const { searchParams: params } = new URL(request.url); sink(params.getAll('q')); }", true},
		{"searchParams of a fixed URL", route, "export async function GET(request: Request) { const { searchParams } = new URL(process.env.URL!); sink(searchParams.get('q')); }", false},
		{"another getter of a parsed URL", route, "export async function GET(request: Request) { const { port } = new URL(request.url) as any; sink(port.get('q')); }", false},
		{"entries of nextUrl", route, "export async function GET(request: any) { const query = Object.fromEntries(request.nextUrl.searchParams); sink(query.q); }", true},
		{"entries call of nextUrl", route, "export async function GET(request: any) { sink(Object.fromEntries(request.nextUrl.searchParams.entries()).q); }", true},
		{"entries of a parsed URL", route, "export async function GET(request: Request) { const { searchParams } = new URL(request.url); sink(Object.fromEntries(searchParams.entries()).q); }", true},
		{"entries of a local map", route, "export async function GET(request: any) { const names = new Map([['q', 'x']]); sink(Object.fromEntries(names).q); }", false},
		{"request cookies", route, "export async function GET(request: any) { sink(request.cookies.get('theme')?.value); }", true},
		{"request form data", route, "export async function POST(request: Request) { const form = await request.formData(); sink(form.get('q')); }", true},
		{"cookies()", route, "import { cookies } from 'next/headers';\nexport async function GET() { sink(cookies().get('theme')?.value); }", true},
		{"awaited cookies()", route, "import { cookies } from 'next/headers';\nexport async function GET() { const store = await cookies(); const { value } = store.get('theme')!; sink(value); }", true},
		{"awaited headers()", route, "import { headers } from 'next/headers';\nexport async function GET() { sink((await headers()).get('x-tenant')); }", true},
		{"a project's own cookies()", route, "declare function cookies(): Map<string, string>;\nexport async function GET() { sink(cookies().get('theme')); }", false},
		{"page props", page, "export default function Page({ params, searchParams }: any) { sink(searchParams.q); }", true},
		{"page props object", page, "export default function Page(props: any) { sink(props.params.id); }", true},
		{"awaited page props", page, "export default async function Page({ searchParams }: any) { const { q } = await searchParams; sink(q); }", true},
		{"page exported below", page, "async function Page(props: any) { const params = await props.params; sink(params.id); }\nexport default Page;", true},
		{"page metadata", page, "export async function generateMetadata({ params }: any) { sink((await params).id); }", true},
		{"use(params)", page, "import { use } from 'react';\nexport default function Page({ params }: any) { const { id } = use(params) as any; sink(id); }", true},
		{"other page props", page, "export default function Page({ children }: any) { sink(children.q); }", false},
		{"a helper in a page file", page, "export function Row({ params }: any) { sink(params.id); }", false},
		{"a component outside app", "src/items/page.tsx", "export default function Page({ params }: any) { sink(params.id); }", false},
		{"Hono form data", "main.ts", "import { Hono } from 'hono';\nconst app = new Hono();\napp.post('/a', async (c) => { const form = await c.req.formData(); sink(form.get('q')); });", true},
		{"action form entries", "app/actions.ts", "'use server';\nexport async function save(formData: FormData) { sink(Object.fromEntries(formData).q); }", true},
		{"Egg destructured ctx", "app/controller/home.ts", inEgg + "const { ctx } = this; sink(ctx.query.q); } }", true},
		{"Egg assigned ctx", "app/controller/home.ts", inEgg + "const ctx = this.ctx; sink(ctx.request.body.q); } }", true},
		{"Egg direct ctx", "app/controller/home.ts", inEgg + "sink(this.ctx.params.id); } }", true},
		{"Egg server data", "app/controller/home.ts", inEgg + "sink((this.ctx as any).session.id); } }", false},
		{"Egg CommonJS", "app/controller/home.js", "const Controller = require('egg').Controller;\nclass Home extends Controller { async index() { const { ctx } = this; sink(ctx.query.q); } }\nmodule.exports = Home;", true},
		{"Egg base class", "app/controller/home.ts", "import { Controller } from 'egg';\nclass Base extends Controller {}\nexport default class Home extends Base { async index() { sink(this.ctx.query.q); } }", true},
		{"the field a computed key was compared with", route, "export async function GET(request: any) { const items: any = {}; ['q', 'r'].forEach((field) => { if (field === 'q') { items[field] = request.nextUrl.searchParams.get('q'); } }); sink(items.q); }", true},
		{"another field than the compared one", route, "export async function GET(request: any) { const items: any = {}; ['q', 'r'].forEach((field) => { if (field === 'q') { items[field] = request.nextUrl.searchParams.get('q'); } }); sink(items.r); }", false},
		{"a field read from a file the request named", route, "import fs from 'node:fs';\nimport matter from 'gray-matter';\nexport async function GET(request: any) { const slug = request.nextUrl.searchParams.get('q'); const { data } = matter(fs.readFileSync(`/posts/${slug}.md`, 'utf8')); const items: any = {}; ['q', 'r'].forEach((field) => { if (field === 'q') { items[field] = slug; } if (typeof data[field] !== 'undefined') { items[field] = data[field]; } }); sink(items.r); }", false},
		{"a compared field in an imported helper", route, "function read(slug: string, fields: string[] = []) { const items: any = {}; fields.forEach((field) => { if (field === 'q') { items[field] = slug; } }); return items; }\nexport async function GET(request: any) { const post = read(request.nextUrl.searchParams.get('q'), ['q', 'r']); sink(post.r); }", false},
		{"the field a helper stores the value in", route, "function read(slug: string) { const items: any = {}; items.q = slug; return items; }\nexport async function GET(request: any) { const post = read(request.nextUrl.searchParams.get('q')); sink(post.q); }", true},
		{"a field written after the helper returned", route, "function read(slug: string) { const items: any = {}; items.q = slug; return items; }\nexport async function GET(request: any) { const q = request.nextUrl.searchParams.get('q'); const post = read(q); post.r = q; sink(post.r); }", true},
		{"a helper that returns the value itself", route, "function read(value: any) { return value; }\nexport async function POST(request: any) { const post = read(await request.json()); sink(post.r); }", true},
		{"a helper that copies the value", route, "function read(value: any) { return { ...value }; }\nexport async function POST(request: any) { const post = read(await request.json()); sink(post.r); }", true},
		{"a key compared with two names", route, "export async function GET(request: any) { const items: any = {}; ['q', 'r'].forEach((field) => { if (field === 'q' || field === 'r') { items[field] = request.nextUrl.searchParams.get('q'); } }); sink(items.r); }", true},
		{"a key changed after the comparison", route, "export async function GET(request: any) { const items: any = {}; ['q', 'r'].forEach((field) => { if (field === 'q') { field = 'r'; items[field] = request.nextUrl.searchParams.get('q'); } }); sink(items.r); }", true},
		{"another class with ctx", "app/controller/home.ts", "class Canvas { ctx: any; draw() { const { ctx } = this; sink(ctx.query.q); } }\nexport { Canvas };", false},
	} {
		project := testprogram.New(t, map[string]string{test.file: test.source, "sink.d.ts": "declare function sink(value: unknown): void;"})
		argument := testprogram.SinkArgument(t, project.File(t, test.file), "sink")
		trace := (*taintcall.CreateTaint(project.Program)).Trace(argument, model.SinkKindSQL, nil)
		if (trace != nil) != test.traced {
			t.Errorf("%s: traced %v, want %v", test.name, trace != nil, test.traced)
		}
	}
}
