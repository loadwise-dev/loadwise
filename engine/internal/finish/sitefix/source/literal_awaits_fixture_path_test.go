package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// scannedFiles gives a program's files the scan a rule would find behind them.
type scannedFiles struct {
	vfs.FS
	scan *rule.Scan
}

func (files scannedFiles) LoadwiseScan() *rule.Scan { return files.scan }

func TestSerialLiteralKeepsAFixtureFileWithoutAProjectSerial(t *testing.T) {
	text := "async function load() {\n  return [await loadFirst(), await loadSecond()];\n}\nexport { load };\n"
	project := testprogram.New(t, map[string]string{"src/data.ts": text, "fixtures/data.ts": text})
	builder := serialLiteralBuilder(scannedFiles{project.FS, &rule.Scan{CurrentDirectory: testprogram.Root}})
	if builder(inputAt(t, testprogram.Root+"/src/data.ts", text, "loadFirst")) == nil {
		t.Error("an ordinary source file gets the fix")
	}
	if builder(inputAt(t, testprogram.Root+"/fixtures/data.ts", text, "loadFirst")) != nil {
		t.Error("a fixture file keeps its awaits serial")
	}
}
