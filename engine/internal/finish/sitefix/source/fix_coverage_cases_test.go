package source_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// What the fix builders offer for one finding at a marked place, and what they refuse.

type fixCase struct {
	rule, code, needle string
	// file is sample.ts when empty.
	file string
	// refused: no fix is offered. exact is the whole result; holds and lacks are parts of it.
	refused     bool
	exact       string
	holds       []string
	lacks       []string
	review      bool
	safe        bool
	alsoFinding map[string]any
}

type noFiles struct{}

func (noFiles) Load(string) *sitefix.File { return nil }

// offered is the fixed code and whether it needs review; ok is false when no fix is offered.
func offered(t *testing.T, test fixCase) (after string, review bool, ok bool) {
	t.Helper()
	name := test.file
	if name == "" {
		name = "sample.ts"
	}
	file := sitefix.NewFile(name, "/project/"+name, test.code, nil)
	offset := strings.Index(test.code, test.needle)
	if offset < 0 {
		t.Fatalf("%s: no %q in %q", test.rule, test.needle, test.code)
	}
	finding := jsv.NewObject()
	for key, value := range test.alsoFinding {
		finding.Set(key, value)
	}
	finding.Set("ruleId", test.rule)
	finding.Set("message", "")
	finding.Set("file", name)
	finding.Set("line", float64(strings.Count(test.code[:offset], "\n")+1))
	finding.Set("column", float64(1))
	build := source.BuildersWith(source.Options{Cwd: "/project"})[test.rule]
	if build == nil {
		t.Fatalf("no builder for %s", test.rule)
	}
	result := build(sitefix.Input{Finding: finding, Node: sitefix.NodeAt(file, offset), File: file, Offset: offset, Load: noFiles{}})
	if result == nil || len(result.Edits) == 0 {
		return "", false, false
	}
	edits := []builderEdit{}
	for _, edit := range result.Edits {
		edits = append(edits, builderEdit{edit.Start, edit.End, edit.NewText})
	}
	return applied(test.code, edits), result.RequiresReview, true
}

func checkFixes(t *testing.T, cases []fixCase) {
	t.Helper()
	for _, test := range cases {
		after, review, ok := offered(t, test)
		if ok == test.refused {
			t.Errorf("%s %q: offered %v\n%s", test.rule, test.code, ok, after)
			continue
		}
		if !ok {
			continue
		}
		if test.exact != "" && after != test.exact {
			t.Errorf("%s %q:\n got %q\nwant %q", test.rule, test.code, after, test.exact)
		}
		for _, part := range test.holds {
			if !strings.Contains(after, part) {
				t.Errorf("%s %q: %q lacks %q", test.rule, test.code, after, part)
			}
		}
		for _, part := range test.lacks {
			if strings.Contains(after, part) {
				t.Errorf("%s %q: %q holds %q", test.rule, test.code, after, part)
			}
		}
		if (test.review && !review) || (test.safe && review) {
			t.Errorf("%s %q: review is %v", test.rule, test.code, review)
		}
	}
}

func TestRequestForgeryFixes(t *testing.T) {
	const upload, redirect, traversal = "upload-client-filename", "open-redirect", "path-traversal"
	checkFixes(t, []fixCase{
		{rule: upload, code: "const name = req.file?.originalname;", needle: "original", refused: true},
		{rule: upload, code: "const name = req?.file.originalFilename;", needle: "original", refused: true},
		{rule: upload, code: "\ufeffconst name = file.originalFilename ?? \"fallback\";", needle: "originalFilename", review: true,
			holds: []string{"\ufeffimport path from 'node:path';\n", "typeof filename === 'string' ? path.win32.basename(filename)",
				"throw new Error('Invalid filename')"}},
		{rule: redirect, code: "res.redirect(302, req.query.next as string);", needle: "res.redirect", review: true},
		{rule: redirect, code: "res.redirect(302, getRequest().query.next);", needle: "res.redirect", review: true},
		{rule: redirect, code: "res.redirect(302, targets[index++]);", needle: "res.redirect", review: true},
		{rule: upload, code: "const n = file.originalname;\n", needle: "originalname",
			holds: []string{" : filename)(file.originalname)"}},
		{rule: redirect, code: "NextResponse.redirect(target);", needle: "NextResponse.redirect", refused: true},
		{rule: upload, code: "const n = 1;\n", needle: "1", refused: true},
		{rule: redirect, code: "res.redirect(target);\n", needle: "res.redirect", review: true,
			holds: []string{"typeof target === 'string' && target.startsWith('/') && !target.startsWith('//')"}},
		{rule: redirect, code: "res.redirect(getTarget());\n", needle: "res.redirect", refused: true},
		{rule: redirect, code: "res.redirect('/home');\n", needle: "res.redirect", refused: true},
		{rule: traversal, code: "fs.readFileSync(path.join(\"/srv\", name));\n", needle: "fs.readFileSync", review: true,
			holds: []string{"path.basename(name)"}},
		{rule: traversal, code: "fs.readFileSync(path.join(\"/srv\", req.params.dir, name));\n", needle: "fs.readFileSync", refused: true},
		{rule: traversal, code: "fs.readFileSync(path.join('/srv', req.query.dir, 'index.html'));\n", needle: "fs.readFileSync",
			holds: []string{`path.join('/srv', path.basename(req.query.dir).replace(/^\.{0,2}$/, () => { throw new Error('Invalid path segment'); }), 'index.html')`}},
		{rule: traversal, code: "fs.readFileSync(path.join(req.query.root, req.query.dir, 'index.html'));", needle: "fs.readFileSync", refused: true},
		{rule: traversal, code: "fs.readFileSync(path.join(unknownRoot, req.query.dir, 'index.html'));", needle: "fs.readFileSync", refused: true},
		{rule: traversal, code: "fs.readFileSync(name);\n", needle: "fs.readFileSync", refused: true},
		{rule: upload, code: "const n = req.path + file.originalname;\n", needle: "originalname",
			holds: []string{"import path from 'node:path';"}},
		{rule: upload, code: "#!/usr/bin/env node\nconst n = file.originalname;\n", needle: "originalname",
			holds: []string{"#!/usr/bin/env node\nimport path from 'node:path';\n"}},
		{rule: upload, code: "'use server';\nconst n = file.originalname;\n", needle: "originalname",
			holds: []string{"'use server';\nimport path from 'node:path';\n"}},
	})
}

func TestPathFixesAreWithheldWhenPathIsNotTheNodeModule(t *testing.T) {
	const namespace = "import * as path from 'node:path';\n"
	cases := []fixCase{}
	for _, test := range []struct{ rule, expression, needle, basename string }{
		{"upload-client-filename", "file.originalname", "originalname", "path.win32.basename("},
		{"path-traversal", `fs.readFileSync(path.join("/srv", name))`, "fs.readFileSync", "path.basename("},
	} {
		inspect := func(prefix, parameters, file string) fixCase {
			return fixCase{rule: test.rule, needle: test.needle, file: file,
				code: prefix + "function inspect(" + parameters + ") { return " + test.expression + "; }"}
		}
		imported := inspect(namespace, "", "")
		imported.holds = []string{test.basename}
		for _, refused := range []fixCase{inspect(namespace, "path", ""), inspect("", "", "sample.cjs"), inspect("import path from './local';", "", "")} {
			refused.refused = true
			cases = append(cases, refused)
		}
		cases = append(cases, imported)
	}
	checkFixes(t, cases)
}

func TestInjectionFixes(t *testing.T) {
	const regex, mysql, prisma = "regex-from-input", "mysql-dynamic-query-text", "prisma-raw-unsafe-dynamic"
	checkFixes(t, []fixCase{
		{rule: regex, code: "new Container(text.match(query));", needle: "query", holds: []string{"new Container(text.match(String(query).replace("}},
		{rule: regex, code: "new Container(query);", needle: "query", refused: true},
		{rule: regex, code: "const re = new RegExp(q);\n", needle: "q)", review: true, holds: []string{"String(q).replace("}},
		{rule: regex, code: "const re = new RegExp('abc');\n", needle: "'abc'", refused: true},
		{rule: mysql, code: "conn.query(`SELECT * FROM u WHERE id = ${id}`);\n", needle: "`SELECT", review: true, holds: []string{"?", "[id]"}},
		{rule: mysql, code: "conn.query(`SELECT * FROM u WHERE id = '${id}'`);\n", needle: "`SELECT", review: true,
			holds: []string{`"SELECT * FROM u WHERE id = ?", [id]`}},
		{rule: mysql, code: "conn.query(`SELECT * FROM u WHERE id = '${id}`);\n", needle: "`SELECT", refused: true},
		{rule: mysql, code: "conn.query(`SELECT * FROM u WHERE name = \"${name}\"`);\n", needle: "`SELECT", refused: true},
		{rule: prisma, code: "prisma.$queryRawUnsafe(`SELECT * FROM u WHERE id = ${id}`);\n", needle: "`SELECT", review: true,
			holds: []string{"prisma.$queryRaw`"}},
		{rule: prisma, code: "prisma.$queryRawUnsafe(`SELECT * FROM u WHERE name = '${name}'`);\n", needle: "`SELECT", refused: true},
	})
}

func TestExposureCipherAndDockerfileFixes(t *testing.T) {
	const log, xxe, cipher, root, add = "secret-in-log", "xml-external-entities", "insecure-cipher", "dockerfile-runs-as-root",
		"dockerfile-add-remote-url"
	dockerfile := func(rule, code, needle string) fixCase {
		return fixCase{rule: rule, code: code, needle: needle, file: "Dockerfile"}
	}
	restored := "FROM node:20\r\nUSER 10001:10002\r\n  uSeR  0:0  \r\nCMD [\"node\"]\r\n"
	rootRestored := dockerfile(root, restored, "uSeR")
	rootRestored.exact, rootRestored.review = strings.Replace(restored, "0:0", "10001:10002", 1), true
	cases := []fixCase{
		{rule: "cors-credentials-any-origin", code: "cors({ origin: '*', credentials: true });\n", needle: "origin: '*'", review: true,
			holds: []string{"ALLOWED_ORIGINS"}},
		{rule: "storage-object-public-acl", code: "s3.putObject({ ACL: 'public-read' });\n", needle: "'public-read'", review: true,
			holds: []string{"'private'"}},
		{rule: log, code: "console.log(apiSecret);\n", needle: "apiSecret", exact: "console.log('[REDACTED]');\n"},
		{rule: log, code: "console.log('[REDACTED]');\n", needle: "[REDACTED]", refused: true},
		{rule: log, code: "logger.info({ requestId, password });", needle: "password", exact: "logger.info({ requestId, password: '[REDACTED]' });"},
		{rule: log, code: "logger.info({ requestId, password: value });", needle: "password", exact: "logger.info({ requestId, password: '[REDACTED]' });"},
		{rule: log, code: "logger.info(next() || password);", needle: "password", refused: true},
		{rule: xxe, code: "parseXml(xml, { noent: true });\n", needle: "noent: true", exact: "parseXml(xml, { noent: false });\n"},
		{rule: xxe, code: "parseXml(xml, { noent: false });\n", needle: "noent: false", refused: true},
		{rule: cipher, code: "createCipheriv('rc4', k, iv);\n", needle: "createCipheriv", review: true, holds: []string{"'aes-256-gcm'"},
			alsoFinding: map[string]any{"upgradesToGcm": true}},
		// Fixed-IV and decipher findings are not marked by the detector, so no rename is offered.
		{rule: cipher, code: "createCipheriv('rc4', k, iv);\n", needle: "createCipheriv", refused: true},
		rootRestored,
	}
	for _, unsure := range [][2]string{
		{"FROM node:20\nCMD [\"node\"]", "FROM"},
		{"FROM node:20 AS base\nUSER 10001\nFROM base\nUSER root", "USER root"},
		{"FROM node:20\nUSER app\nUSER root", "USER root"},
		{"FROM node:20\nUSER 10001\nUSER root\nRUN build", "USER root"},
		{"# escape=`\nFROM node:20\nUSER 10001\nUSER root\nLABEL value=end``\nRUN build", "USER root"},
		{"FROM node:20\nUSER 10001\nCOPY <<GUIDE /guide\nUSER root\nGUIDE", "USER root"},
	} {
		refused := dockerfile(root, unsure[0], unsure[1])
		refused.refused = true
		cases = append(cases, refused)
	}
	remote := dockerfile(add, "ADD https://example.com/a.tgz /tmp/a.tgz\n", "ADD")
	remote.holds, remote.review = []string{"RUN curl -fsSL"}, true
	crlf := dockerfile(add, "FROM node:22\r\nADD https://example.com/a.tgz /tmp/a.tgz\r\nCMD [\"node\"]\r\n", "ADD")
	crlf.exact = "FROM node:22\r\nRUN curl -fsSL 'https://example.com/a.tgz' -o '/tmp/a.tgz'\r\nCMD [\"node\"]\r\n"
	quoted := dockerfile(add, "ADD https://example.com/a?size=1&version=2 /tmp/a&b\n", "ADD")
	quoted.exact = "RUN curl -fsSL 'https://example.com/a?size=1&version=2' -o '/tmp/a&b'\n"
	cases = append(cases, remote, crlf, quoted)
	for _, destination := range []string{".", "..", "./", "/app/", "/app/.", "dir/..", "$DEST", "dir/a'b"} {
		refused := dockerfile(add, "ADD https://example.com/a?size=1&version=2 "+destination+"\n", "ADD")
		refused.refused = true
		cases = append(cases, refused)
	}
	checkFixes(t, cases)
}

func TestEffectCleanupFixes(t *testing.T) {
	const abort, listener = "react-fetch-in-effect-no-abort", "react-missing-cleanup"
	fetch := func(code string, holds ...string) fixCase {
		return fixCase{rule: abort, code: code, needle: "fetch(", holds: holds}
	}
	reviewed := func(code string) fixCase {
		test := fetch(code)
		test.review = true
		return test
	}
	refusedFetch := func(code string) fixCase {
		test := fetch(code)
		test.refused = true
		return test
	}
	cases := []fixCase{}
	for _, call := range [][2]string{
		{"fetch(url /* keep, retry */,).then(render)", "fetch(url /* keep, retry */, { signal: controller2.signal },).then(render)"},
		{"fetch(url, { method: 'GET' /* keep, retry */, })", "fetch(url, { method: 'GET' /* keep, retry */, signal: controller2.signal, })"},
		{"fetch(url, { /* use default method */ })", "fetch(url, { /* use default method */ signal: controller2.signal })"},
		{"fetch(url, {\n  // use default method\n})", "fetch(url, {\n  // use default method\n  signal: controller2.signal\n})"},
	} {
		test := reviewed("function Panel(controller) { useEffect(() => { controller.abort(); " + call[0] + "; }, [url]); }")
		test.holds = []string{"const controller2 = new AbortController();", "controller.abort();", call[1], "return () => controller2.abort();"}
		cases = append(cases, test)
	}
	aware := fetch("useEffect(() => {\n  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') return; report(err); });\n}, []);\n",
		"controller.abort()")
	aware.safe = true
	cases = append(cases, aware,
		refusedFetch("function Panel(props: { id: string; skip: boolean }) { useEffect(() => { fetch('/route/' + props.id).catch(() => {}); if (props.skip) return; void props.id; }, [props.id, props.skip]); }"),
		fetch("function Panel(props: { id: string; skip: boolean }) { useEffect(() => { if (props.skip) return; fetch('/route/' + props.id).catch(() => {}); }, [props.id, props.skip]); }",
			"if (props.skip) return;", "return () => controller.abort();"),
		refusedFetch("function Panel(props: { url: string }) { useEffect(() => { try { return; } finally { fetch(props.url).catch(() => {}); } }, [props.url]); }"),
		refusedFetch("function Panel(props: { url: string }) { useEffect(() => { startRequest(); return; function startRequest() { fetch(props.url).catch(() => {}); } }, [props.url]); }"),
		fetch("function Panel(props: { id: string }) { useEffect(() => { fetch('/route/' + props.id).then((res) => { return res.json(); }); }, [props.id]); }",
			"return () => controller.abort();"),
		fetch("useEffect(() => {\n  fetch('/api');\n}, []);\n", "new AbortController()", "controller.abort()"),
		refusedFetch("useEffect(() => {\n  const controller = new AbortController();\n  fetch('/api', { signal: controller.signal });\n  return () => controller.abort();\n}, []);\n"),
		reviewed("useEffect(() => {\n  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') throw err; report(err); });\n}, []);\n"),
		reviewed("useEffect(() => {\n  try {\n    void (async () => {\n      await fetch('/api');\n    })();\n  } catch (err) {\n    if (err.name !== 'AbortError') report(err);\n  }\n}, []);\n"),
		reviewed("useEffect(() => {\n  fetch('/api').then(render);\n}, []);\n"),
		reviewed("useEffect(() => {\r\n  fetch('/api').catch((err) => { if (signal.aborted) return; throw err; });\r\n}, [signal]);\r\n"),
		reviewed("useEffect(() => {\r\n  fetch('/api').then((response) => response.json(), (err) => { if (err.name === 'AbortError') return; throw err; });\r\n}, []);\r\n"),
		reviewed("useEffect(() => {\n  fetch('/api')\n    .catch((err) => { if (err.name === 'AbortError') return; throw err; })\n    .then((response) => response.json());\n}, []);\n"),
		reviewed("useEffect(() => {\n  void (async () => {\n    try {\n      try {\n        await fetch('/api');\n      } catch (err) {\n        throw new Error('request failed', { cause: err });\n      }\n    } catch (err) {\n      if (err.name !== 'AbortError') throw err;\n    }\n  })();\n}, []);\n"),
	)
	listen := func(site, rest string) fixCase {
		return fixCase{rule: listener, code: "useEffect(() => { const handler = () => draw(); " + site + "; " + rest + " }, []);", needle: "addEventListener"}
	}
	for _, options := range []string{"true", "{ capture: true, passive: false }"} {
		test := listen("window.addEventListener('click', handler, "+options+")", "")
		test.holds = []string{"window.removeEventListener('click', handler, true)"}
		cases = append(cases, test)
	}
	for _, test := range []fixCase{
		listen("ref.current.addEventListener('click', handler, true)", "ref.current = replacement;"),
		listen("window.addEventListener('click', handler, options)", ""),
		listen("window.addEventListener('click', handler)", "return () => window.removeEventListener('click', handler);"),
	} {
		test.refused = true
		cases = append(cases, test)
	}
	cases = append(cases, fixCase{rule: listener, code: "useEffect(() => {\n  const onResize = () => draw();\n  window.addEventListener('resize', onResize);\n}, []);\n",
		needle: "addEventListener", holds: []string{"window.removeEventListener('resize', onResize)"}})
	checkFixes(t, cases)
}

func TestSubscriptionImportAndCompressionFixes(t *testing.T) {
	const subscribe = "angular-subscribe-without-cleanup"
	const takeUntil = "import { takeUntilDestroyed } from '@angular/core/rxjs-interop';\n"
	const destroyRef = "import { DestroyRef } from '@angular/core';\n" + takeUntil
	angular := func(code string) fixCase { return fixCase{rule: subscribe, code: code, needle: "subscribe("} }
	constructed := angular(takeUntil + "class C { constructor() { src$.subscribe(() => {}); } }\n")
	constructed.holds, constructed.review = []string{".pipe(takeUntilDestroyed()).subscribe"}, true
	injected := angular(destroyRef + "class C { constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.pipe(map(Boolean)).subscribe(() => {}); } }\n")
	injected.holds = []string{".pipe(map(Boolean), takeUntilDestroyed(this.destroyRef)).subscribe"}
	static := angular(destroyRef + "class C { static sharedRef: DestroyRef = root.get(DestroyRef); constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }\n")
	static.holds, static.lacks = []string{"takeUntilDestroyed(this.destroyRef)"}, []string{"this.sharedRef"}
	aliased := angular("import { DestroyRef as AngularDestroyRef } from '@angular/core';\n" + takeUntil +
		"class DestroyRef {}\nclass C { unrelated: DestroyRef = new DestroyRef(); constructor(private readonly destroyRef: AngularDestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }\n")
	aliased.holds, aliased.lacks = []string{"takeUntilDestroyed(this.destroyRef)"}, []string{"this.unrelated"}
	full := angular(takeUntil + "class C { constructor() { src$.pipe(" + strings.Repeat("tap(), ", 8) + "tap()).subscribe(() => {}); } }\n")
	full.holds = []string{"tap()).pipe(takeUntilDestroyed()).subscribe"}
	local := angular("import { takeUntilDestroyed } from './local';\nclass C { constructor() { src$.subscribe(() => {}); } }\n")
	local.refused = true
	uninjected := angular(takeUntil + "class C { ngOnInit() { src$.subscribe(() => {}); } }\n")
	uninjected.refused = true
	checkFixes(t, []fixCase{constructed, injected, static, aliased, full, local, uninjected,
		{rule: "frontend-barrel-heavy-import", code: "import { debounce } from 'lodash';\n", needle: "lodash", refused: true},
		{rule: "express-missing-compression", code: "import express from 'express';\nconst app = express();\napp.listen(3000);\n",
			needle: "app.listen", review: true, holds: []string{"app.use(compression());"}},
	})
}

func TestRedirectGuardsKeepTheFileValidAndReadTheTargetOnce(t *testing.T) {
	for _, target := range []string{"req.query.next as string", "getRequest().query.next", "targets[index++]"} {
		after, _, ok := offered(t, fixCase{rule: "open-redirect", code: "res.redirect(302, " + target + ");", needle: "res.redirect"})
		if !ok || strings.Count(after, target) != 1 {
			t.Errorf("%q: offered %v, %q", target, ok, after)
			continue
		}
		if problems := sitefix.Parse("/project/sample.ts", after, core.ScriptKindTS).Diagnostics(); len(problems) != 0 {
			t.Errorf("%q does not parse: %q", target, after)
		}
	}
}

func TestOptionsFollowTheCallParenthesisNotOneInAComment(t *testing.T) {
	const code = "read /* ( retry */ ();"
	file := sitefix.Parse("/project/sample.ts", code, core.ScriptKindTS)
	edit := fixkit.AddOptionsArgument(file, file.Statements.Nodes[0].Expression(), "timeout: 500")
	after := applied(code, []builderEdit{{edit.Start, edit.End, edit.NewText}})
	if want := "read /* ( retry */ ({ timeout: 500 });"; after != want {
		t.Errorf("got %q, want %q", after, want)
	}
}
