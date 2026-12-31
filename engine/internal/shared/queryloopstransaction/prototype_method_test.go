package queryloopstransaction

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A database class can declare a method that every object has. A callback passed to it opens no transaction.
func TestPrototypeMethodWithCallbackOpensNoTransaction(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/mongoose/package.json": `{"name":"mongoose","version":"8.0.0","types":"index.d.ts"}`,
		"node_modules/mongoose/index.d.ts":   `export class Document { toString(format?: unknown): string }`,
		"main.ts": `import { Document } from 'mongoose';
export const label = (document: Document) => document.toString(() => 'x');
`,
	})
	call := testprogram.Find(project.File(t, "main.ts"), ast.IsCallExpression)
	if opener := TransactionOpener(call, project.Checker); opener != nil {
		t.Errorf("opener = %+v, want none", opener)
	}
}
