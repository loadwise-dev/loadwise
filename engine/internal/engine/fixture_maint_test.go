package engine

import (
	"bytes"
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestFixtureMaintCallbacksDistinguishAbsentAndExcluded(t *testing.T) {
	var callback *maintCallback[bool]
	if table, err := callback.table(); err != nil || table != nil {
		t.Fatalf("absent callback: %v, %v", table, err)
	}
	if err := json.Unmarshal([]byte(`{"calls":[{"args":["src/main.ts",0,["src/main.ts"]],"result":false}]}`), &callback); err != nil {
		t.Fatal(err)
	}
	table, err := callback.table()
	if err != nil {
		t.Fatal(err)
	}
	if included, found := table["src/main.ts"]; !found || included {
		t.Fatalf("excluded file missing: %v", table)
	}
}

func TestFixtureMaintCompilerOptions(t *testing.T) {
	options, err := maintCompilerOptions(json.RawMessage(`{"noUnusedLocals":true,"experimentalDecorators":false,"jsx":4}`))
	if err != nil {
		t.Fatal(err)
	}
	if options.NoUnusedLocals != core.TSTrue || options.ExperimentalDecorators != core.TSFalse || options.Jsx != core.JsxEmitReactJSX {
		t.Errorf("unexpected compiler options %+v", options)
	}
}

func TestFixtureMaintResolverPreservesContainingFile(t *testing.T) {
	resolve := maintResolver(json.RawMessage(`{"calls":[{"args":["./dep","src\\main.ts"],"result":"src/dep.ts"}]}`))
	if resolved, found := resolve("./dep", "src/main.ts", nil, nil); !found || resolved != "src/dep.ts" {
		t.Fatalf("resolution = %q,%v", resolved, found)
	}
	if _, found := resolve("./dep", "other/main.ts", nil, nil); found {
		t.Fatal("resolved an unrecorded import")
	}
}

func TestFixtureMaintReadFileBytesPreservesUTF16(t *testing.T) {
	const filename = "/lw/maint/tool.ps1"
	raw := []byte{0xff, 0xfe, 'x', 0}
	fileSystem := &maintFixtureFS{files: fstest.MapFS{filename: &fstest.MapFile{Data: raw}}}
	contents, ok := fileSystem.ReadFileBytes(filename)
	if !ok || !bytes.Equal(contents, raw) {
		t.Fatalf("unexpected evidence bytes %v", contents)
	}
}
