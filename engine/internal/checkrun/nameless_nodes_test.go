package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// namelessNodeSources are files whose nodes have no name: holes in array patterns, and anonymous functions and
// classes. A rule that reads such a name fails its whole analyzer on the file.
var namelessNodeSources = map[string]string{
	"pipe-after-hole.ts": `import fs from "node:fs"
export async function send(match: string[], response: any) {
  const [, token] = match
  const stream = fs.createReadStream(token)
  stream.pipe(response)
}
`,
	"pipe-await-hole.ts": `import fs from "node:fs"
export async function send(build: () => Promise<any>, response: any) {
  const [first, , third] = await build()
  const { archive, complete } = await build()
  try { archive.pipe(response); await complete() } catch (failure) { throw failure }
  return [first, third]
}
`,
	"holes.ts": `export function pick([, second]: number[], rows: number[][], source: any) {
  const [a, , b] = source
  const [, [, nested]] = source
  const [{ deep: [, inner] }] = source
  let [,] = source
  for (const [, value] of Object.entries(source)) console.log(value)
  for (const [, , last] of rows) rows.push([last])
  try { source() } catch ([, reason]) { throw reason }
  rows.forEach(([, item]) => source(item))
  return [second, a, b, nested, inner]
}
export const load = async ([, id]: string[]) => { const [, row] = await fetch(id).then((reply) => reply.json()); return row }
`,
	"component.tsx": `import { useEffect, useState } from "react"
export default function ({ items }: { items: [string, string][] }) {
  const [, setOpen] = useState(false)
  const [loading, , extra] = useState(true) as any
  const [ready] = useState(false)
  useEffect(() => { const [, hash] = window.location.hash.split("#"); setOpen(!!hash); document.title = hash }, [])
  if (!loading) return null
  return <ul onClick={() => setOpen(true)}>{items.map(([, label], index) => <li key={index} onClick={extra}>{label}{ready}</li>)}</ul>
}
`,
	"route.ts": `import { eq } from "drizzle-orm"
import { db } from "./db"
export async function POST(request: Request) {
  const [, token] = (request.headers.get("authorization") ?? "").split(" ")
  const [,] = await db.select().from(db.users).where(eq(db.users.token, token))
  const [, existing] = await db.select().from(db.users).where(eq(db.users.token, token))
  if (existing) return new Response("taken", { status: 409 })
  await db.insert(db.users).values(await request.json())
  return new Response("ok")
}
`,
	"pool.js": `const { Pool } = require("pg")
const pool = new Pool()
module.exports = async function (rows) {
  const [, second] = rows
  const client = await pool.connect()
  await client.query("BEGIN")
  for (const [, row] of rows) await client.query("INSERT INTO t (v) VALUES ($1)", [row])
  await client.query("COMMIT")
  return second
}
`,
	"default-function.ts": `export default function () { return function () { return class {} } }
`,
	"default-class.tsx": `import React from "react"
export default class extends React.Component {
  render() { return <div onClick={function () {}}><img src="a.png" /></div> }
}
`,
	"default-arrow.ts": `export default async () => { (function () {})(); return new (class {})() }
`,
}

func TestNamelessNodesFailNoAnalyzer(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"package.json":  `{"name":"nameless","dependencies":{"react":"19.0.0","next":"15.0.0","drizzle-orm":"0.40.0","pg":"8.0.0"}}`,
		"tsconfig.json": `{"compilerOptions":{"jsx":"preserve","allowJs":true},"include":["src"]}`,
		"src/db.ts": `export const db: any = {}
`,
	}
	for name, content := range namelessNodeSources {
		files["src/"+name] = content
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result := containedRun(t, root, nil, Options{}, "--json", "--all-findings", "--only", "perf,rel,maint,a11y")
	output := result.Stdout + result.Stderr
	if result.Code == invalidInputCode || strings.Contains(output, "Skipped that file") || strings.Contains(output, "checker failed") {
		t.Errorf("exit code %d, an analyzer failed:\n%s", result.Code, output)
	}
}
