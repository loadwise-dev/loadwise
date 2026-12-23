package checkrun

import (
	"strings"
	"testing"
)

// A member named `secret` that says whether a header is confidential is not a secret.
func TestSecretComparisonSkipsYesNoFlags(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"flags"}`,
		"tsconfig.json": `{"compilerOptions":{"strict":true,"module":"nodenext"},"include":["*.mts"]}`,
		"app.mts": "import type { Request } from 'express';\n" +
			"type Header = { secret: boolean };\n" +
			"export function typed(req: Request, saved: Header) { return req.headers.header.secret !== saved.secret; }\n" +
			"export function written(req: Request, saved: any) {\n" +
			"  saved.copy = { token: true, value: 'x' };\n" +
			"  return req.headers.header.token !== saved.token;\n}\n" +
			"export function real(req: Request, saved: any) {\n" +
			"  const select = { id: true, signature: true };\n" +
			"  return select && req.headers.signature === saved.signature;\n}\n",
		// A field selection says which columns to read, so the real password comparison beside it stays reported.
		"query.mts": "import type { Request } from 'express';\n" +
			"declare const ownerSelect: object;\n" +
			"export const query = { select: { id: true, password: true, owner: ownerSelect } };\n" +
			"export function supplied(req: Request, saved: any) { return req.headers.signature === saved.password; }\n",
		"node_modules/express/package.json": `{"name":"express","types":"./index.d.ts"}`,
		"node_modules/express/index.d.ts":   "export interface Request { headers: { signature: string, header: any } }\n",
	})

	result := runMode(t, project, []string{"--json"})

	if found := strings.Count(result.Stdout, `"secret-compared-non-constant-time"`); found != 2 {
		t.Errorf("only the two real comparisons should be reported, got %d: %s%s", found, result.Stdout, result.Stderr)
	}
}
