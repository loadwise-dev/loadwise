package maint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// brokenLoader panics on broken.ts and serves the other file.
type brokenLoader struct{ singleFileLoader }

func (loader brokenLoader) Load(name string) *sitefix.File {
	if name == "broken.ts" {
		panic("broken load")
	}
	return loader.singleFileLoader.Load(name)
}

func TestAPanicWhileReadingTheMethodsOfAFileCostsOnlyItsFixes(t *testing.T) {
	const code = "function read() {\n  var count = 1;\n  return count;\n}\n"
	finding := func(ruleID, file string) *jsv.Object {
		return jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "file", Value: file},
			jsv.Member{Key: "line", Value: 2.0}, jsv.Member{Key: "column", Value: 3.0})
	}
	broken, good := finding("long-parameter-list", "broken.ts"), finding("var-declaration", "good.ts")
	loader := brokenLoader{singleFileLoader{name: "good.ts", file: sitefix.NewFile("good.ts", "/repo/good.ts", code, sitefix.Parse("/repo/good.ts", code, core.ScriptKindTS))}}
	AttachPorted([]*jsv.Object{broken, good}, loader, Options{Project: stubProject{root: "/repo"}})
	if jsv.Truthy(broken.Get("fix")) {
		t.Error("a file that could not be read has a fix")
	}
	if !jsv.Truthy(good.Get("fix")) {
		t.Error("the other file lost its fix")
	}
}
