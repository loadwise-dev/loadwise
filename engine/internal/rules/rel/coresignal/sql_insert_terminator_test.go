package coresignal

import (
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
)

func TestValuesCapture(test *testing.T) {
	cases := []struct {
		literal string
		want    int
	}{
		{`/^INSERT\s+INTO\s+"orders"\s+VALUES\s*([\s\S]*?);/gi`, 1},
		{`/INSERT INTO orders\s*\(([^)]+)\) VALUES (.*?);/gs`, 2},
		{"/insert\u00a0into `items` values(.*?);/ig", 1},
		{`/INSERT INTO orders VALUES (.*?);/i`, 0},
		{`/INSERT INTO orders VALUES (.*);/g`, 0},
		{`/INSERT INTO schema.orders VALUES (.*?);/g`, 0},
		{`/INSERT INTO orders VALUES ((?:'[^']*'|[^;])*);/g`, 0},
	}
	for _, item := range cases {
		if got := valuesCapture(item.literal); got != item.want {
			test.Errorf("valuesCapture(%q) = %d, want %d", item.literal, got, item.want)
		}
	}
}

func TestInsertTerminatorOrderAndCapture(test *testing.T) {
	const source = `/*🎯*/ const re = /INSERT INTO t VALUES (.*?);/g;
 while ((row = re.exec(input)) !== null) { log(); const value = row[0x1]; }
 while ((row = re.exec(input)) != null) { use(row); const value = row[1]; }
 { let re; while ((row = re.exec(input)) != null) { const value = row[1]; } }
 const cols = /INSERT INTO t \(([^)]+)\) VALUES (.*?);/g;
 while ((row = cols.exec(input)) != null) { const columns = row[1]; }
 while ((row = cols.exec(input)) != null) { const columns = row[1], values = row[2]; }`
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/load.ts", Path: "/load.ts"}, source, core.ScriptKindTS)
	findings := CheckInsertTerminators(file, "load.ts")
	if len(findings) != 2 {
		test.Fatalf("got %d findings, want 2", len(findings))
	}
	if findings[0].Line() != 1 || findings[0].Column() != 19 || findings[1].Line() != 5 {
		test.Errorf("unexpected positions %d:%d, %d:%d", findings[0].Line(), findings[0].Column(), findings[1].Line(), findings[1].Column())
	}
}
