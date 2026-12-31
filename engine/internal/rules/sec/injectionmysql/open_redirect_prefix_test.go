package injectionmysql

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func redirectReports(t *testing.T, body string) int {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": `import express from 'express';
const app = express();
app.get('/go', async (req, res) => { const next = req.query.next as string; ` + body + ` });`})
	file := project.File(t, "main.ts")
	reports := 0
	context := securityContextOf(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(*rule.Context, rule.Report) { reports++ },
	})
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckRedirectCall(node, context)
		}
	})
	return reports
}

func TestRedirectTargetsWithAFixedStart(t *testing.T) {
	for body, want := range map[string]int{
		"if (!next.startsWith('https://app.example.com/')) return; res.redirect(next);": 0,
		"res.redirect(next.startsWith('/account') ? next : '/');":                       0,
		`if (/^https:\/\/app\.example\.com\//.test(next)) res.redirect(next);`:          0,
		`if (/^\/[a-z]/.test(next)) res.redirect(next);`:                                0,
		"const { stored } = await load(); res.redirect(stored || `/sign/${next}`);":     0,
		"res.redirect(next);": 1,
		"if (!next.startsWith('/')) return; res.redirect(next);":                                     1,
		"if (!next.startsWith('https://app.example.com')) return; res.redirect(next);":               1,
		"if (next.startsWith('https://app.example.com/')) return; res.redirect(next);":               1,
		`if (/https:\/\/app\.example\.com\//.test(next)) res.redirect(next);`:                        1,
		`if (/^https:\/\/app\.example\.com\/|^x/.test(next)) res.redirect(next);`:                    1,
		`if (/^https:\/\/app\.example\.com\//m.test(next)) res.redirect(next);`:                      1,
		`if (/^https:\/\/app\.example\.com\/?/.test(next)) res.redirect(next);`:                      1,
		`if (/^\/[a-z]*/.test(next)) res.redirect(next);`:                                            1,
		`if (/^\/[^a]/.test(next)) res.redirect(next);`:                                              1,
		"const { stored } = await load(); res.redirect(stored || next);":                             1,
		"res.redirect(next || '/');":                                                                 1,
		"let other = next; if (other.startsWith('/account')) { other = next; res.redirect(other); }": 1,
	} {
		if got := redirectReports(t, "declare function load(): Promise<{ stored: string }>; "+body); got != want {
			t.Errorf("%s: %d reports, want %d", body, got, want)
		}
	}
}

func TestRedirectTargetsComparedWithAConfiguredOrigin(t *testing.T) {
	for body, want := range map[string]int{
		"if (new URL(next).origin !== new URL(process.env.APP_URL!).origin) return; res.redirect(next);":                  0,
		"const own = new URL(process.env.APP_URL!); if (own.host === new URL(next).host) res.redirect(next);":             0,
		"if (new URL(next).origin === new URL(process.env.APP_URL!).origin) return; res.redirect(next);":                  1,
		"if (new URL(next).origin !== new URL(req.query.site as string).origin) return; res.redirect(next);":              1,
		"if (new URL(next).origin !== new URL(next).origin) return; res.redirect(next);":                                  1,
		"if (new URL(next).pathname !== new URL(process.env.APP_URL!).pathname) return; res.redirect(next);":              1,
		"if (new URL(next, process.env.APP_URL).host !== new URL(process.env.APP_URL!).host) return; res.redirect(next);": 1,
	} {
		if got := redirectReports(t, body); got != want {
			t.Errorf("%s: %d reports, want %d", body, got, want)
		}
	}
}

func TestRedirectTargetsKeptOnABaseOrigin(t *testing.T) {
	const helper = "function safe(value?: string) { if (!value) return undefined; const trimmed = value.trim(); if (!trimmed.startsWith('/')) return undefined; "
	const originCheck = "try { if (new URL(trimmed, 'https://probe.invalid').origin !== 'https://probe.invalid') { return undefined; } } catch "
	const use = " res.redirect(safe(next) ?? '/');"
	for body, want := range map[string]int{
		"if (!next.startsWith('/') || new URL(next, 'https://probe.invalid').origin !== 'https://probe.invalid') return; res.redirect(next);":                0,
		helper + originCheck + "{ return undefined; } return trimmed; }" + use:                                                                               0,
		"const PROBE = 'https://probe.invalid'; if (!next.startsWith('/') || new URL(next, PROBE).origin !== PROBE) return; res.redirect(next);":             0,
		"let probe = 'https://probe.invalid'; probe = next; if (!next.startsWith('/') || new URL(next, probe).origin !== probe) return; res.redirect(next);": 1,
		"if (new URL(next, 'https://probe.invalid').origin !== 'https://probe.invalid') return; res.redirect(next);":                                         1,
		helper + originCheck + "{ console.log('bad'); } return trimmed; }" + use:                                                                             1,
		helper + "return trimmed; }" + use:                                                                                  1,
		helper + originCheck + "{ return undefined; } return value; }" + use:                                                1,
		helper + "if (trimmed.length > 9) return trimmed; " + originCheck + "{ return undefined; } return trimmed; }" + use: 1,
	} {
		if got := redirectReports(t, body); got != want {
			t.Errorf("%s: %d reports, want %d", body, got, want)
		}
	}
}

func TestRedirectTargetsThatStartWithAPageParameter(t *testing.T) {
	const awaited = "export default async function Page(props: { params: Promise<{ slug: string }>; searchParams: Promise<{ next: string }> }) { "
	for _, test := range []struct {
		file, source string
		want         int
	}{
		{"app/[slug]/page.tsx", awaited + "const params = await props.params; redirect(`/${params.slug}/settings`); }", 0},
		{"app/[slug]/page.tsx", awaited + "const { slug } = await props.params; redirect('/' + slug); }", 0},
		{"app/[slug]/page.tsx", "export default function Page({ params: { slug } }: { params: { slug: string } }) { redirect(`/${slug}`); }", 0},
		{"app/[slug]/page.tsx", awaited + "const params = await props.params; redirect(`https://${params.slug}`); }", 1},
		{"app/[slug]/page.tsx", awaited + "const params = await props.params; redirect(params.slug); }", 1},
		{"app/[slug]/page.tsx", awaited + "const params = await props.params; redirect(`/${decodeURIComponent(params.slug)}`); }", 1},
		{"app/[slug]/page.tsx", awaited + "const params = await props.params; const slug = decodeURIComponent(params.slug); redirect(`/${slug}`); }", 1},
		{"app/[slug]/page.tsx", awaited + "const query = await props.searchParams; redirect(`/${query.next}`); }", 1},
		{"app/[slug]/route.ts", "export async function GET(request: any, { params }: { params: { slug: string } }) { redirect(`/${params.slug}`); }", 1},
		{"routes.ts", "export const pages = { ['show'](req: { params: { slug: string } }) { redirect(`/${req.params.slug}`); } };", 0},
	} {
		project := testprogram.New(t, map[string]string{
			test.file:                           "import { redirect } from 'next/navigation';\n" + test.source,
			"node_modules/next/navigation.d.ts": "export declare function redirect(url: string): never;",
			"node_modules/next/package.json":    `{"name":"next"}`,
		})
		reports := 0
		file := project.File(t, test.file)
		context := securityContextOf(&rule.Context{
			Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
			Reporter: func(*rule.Context, rule.Report) { reports++ },
		})
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckRedirectCall(node, context)
			}
		})
		if reports != test.want {
			t.Errorf("%s: %s: %d reports, want %d", test.file, test.source, reports, test.want)
		}
	}
}

func TestRedirectTargetsBelowAFixedDomain(t *testing.T) {
	for body, want := range map[string]int{
		"const host = new URL(next).hostname; if (!host.endsWith('.a.com')) return; res.redirect(next);":                           0,
		"if (new URL(next).hostname.endsWith('.a.com')) res.redirect(next);":                                                       0,
		"const url = new URL(next); if (url.hostname !== 'a.com' && !url.hostname.endsWith('.a.com')) return; res.redirect(next);": 0,
		"const { hostname } = new URL(next); if (hostname === 'a.com' || hostname.endsWith('.a.com')) res.redirect(next);":         0,
		"if (new URL(next).hostname.endsWith('.vercel.app')) res.redirect(next);":                                                  1,
		"if (new URL(next).hostname.endsWith('.co.uk')) res.redirect(next);":                                                       1,
		"if (new URL(next).hostname.endsWith('.a.vercel.app')) res.redirect(next);":                                                0,
		"if (!next.endsWith('.a.com')) return; res.redirect(next);":                                                                1,
		"if (!new URL(next).href.endsWith('.a.com')) return; res.redirect(next);":                                                  1,
		"if (!new URL(next).pathname.endsWith('.a.com')) return; res.redirect(next);":                                              1,
		"const host = new URL(next).hostname; if (!host.endsWith('a.com')) return; res.redirect(next);":                            1,
		"const host = new URL(next).hostname; if (!host.endsWith('.com')) return; res.redirect(next);":                             1,
		"const host = new URL(next).hostname; if (host.endsWith('.a.com')) return; res.redirect(next);":                            1,
		"const host = new URL(next).hostname; if (!host.endsWith(req.query.site as string)) return; res.redirect(next);":           1,
		"const host = new URL(next, 'https://x.a.com').hostname; if (!host.endsWith('.a.com')) return; res.redirect(next);":        1,
		"const host = new URL(req.query.other as string).hostname; if (!host.endsWith('.a.com')) return; res.redirect(next);":      1,
		"let host = new URL(next).hostname; host = 'x.a.com'; if (!host.endsWith('.a.com')) return; res.redirect(next);":           1,
	} {
		if got := redirectReports(t, body); got != want {
			t.Errorf("%s: %d reports, want %d", body, got, want)
		}
	}
}

func TestSplitRedirectTargetsKeepTheirAssignmentSteps(t *testing.T) {
	for _, body := range []string{
		"const to = next ?? '/'; res.redirect(to);",
		"const to = next || '/'; const last = to ?? '/a'; res.redirect(last);",
		"const to = `/sign/${next}` || next; res.redirect(to);",
		"res.redirect(next ?? '/');",
	} {
		project := testprogram.New(t, map[string]string{"main.ts": `import express from 'express';
const app = express();
app.get('/go', async (req, res) => { const next = req.query.next as string; ` + body + ` });`})
		file := project.File(t, "main.ts")
		context := securityContextOf(&rule.Context{Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file})
		redirect := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && testprogram.Text(file, node.Expression()) == "res.redirect"
		})
		trace := unguardedTrace(redirect, redirect.Arguments()[0], context, map[*ast.Node]bool{})
		if trace == nil {
			t.Errorf("%s: no trace", body)
			continue
		}
		if whole := wholeTargetTrace(redirect, redirect.Arguments()[0], context); !slices.Equal(trace.Steps, whole.Steps) {
			t.Errorf("%s:\n got %v\nwant %v", body, trace.Steps, whole.Steps)
		}
		if !slices.ContainsFunc(trace.Steps, func(step model.TraceStep) bool { return step.Text == "next = req.query.next as string" }) {
			t.Errorf("%s: the assignment of `next` is missing from %v", body, trace.Steps)
		}
	}
}
