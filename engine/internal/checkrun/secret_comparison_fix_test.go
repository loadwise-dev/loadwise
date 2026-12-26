package checkrun

import (
	"strings"
	"testing"
)

// The compiler's proof that a comparison can be rewritten travels from the rule to the fix builder.
func TestSecretComparisonFixNeedsProvenStringOperands(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"compare"}`,
		"tsconfig.json": `{"compilerOptions":{"strict":true,"module":"nodenext"},"include":["*.mts"]}`,
		"app.mts": "import 'node:crypto';\nimport type { Request } from 'express';\n" +
			"export function equal(req: Request, secret: string) { return req.headers.signature === secret; }\n" +
			"export function loose(req: Request, secret: string) { return req.headers.signature == secret; }\n",
		"node_modules/express/package.json": `{"name":"express","types":"./index.d.ts"}`,
		"node_modules/express/index.d.ts":   "export interface Request { headers: { signature: string } }\n",
	})

	result := runMode(t, project, []string{"--json", "--runs", "--fix-selection", "all"})

	if found := strings.Count(result.Stdout, "secret-compared-non-constant-time"); found < 2 {
		t.Fatalf("both comparisons should be reported: %s%s", result.Stdout, result.Stderr)
	}
	// One import of the compare function and one call: only the strict comparison is rewritten.
	if written := strings.Count(result.Stdout, "loadwiseTimingSafeEqual(leftBytes, rightBytes)"); written != 1 {
		t.Errorf("%d rewrites, want 1: %s", written, result.Stdout)
	}
}
