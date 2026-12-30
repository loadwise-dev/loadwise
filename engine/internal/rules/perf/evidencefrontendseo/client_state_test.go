package evidencefrontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestClientFetchStateReferences(t *testing.T) {
	const load = "fetch('/products').then(setItems)"
	for _, test := range []struct {
		effect, view string
		reports      int
	}{
		{load, "items", 1},
		{load, "items.length", 1},
		{load, "catalog.items", 0},
		{load, "catalog.map(items => items.id)", 0},
		{load, "catalog.map(item => <i>{items[item.id]}</i>)", 1},
		{load, "JSON.stringify({items})", 1},
		{"const setItems = console.log; " + load, "items", 0},
		{"const setItems = console.log; fetch('/records').then(value=>setItems(value))", "items", 0},
		{"fetch('/records').then(value=>setItems(value))", "items", 1},
	} {
		const page = "app/page.tsx"
		source := `'use client'
   import {useState, useEffect} from 'react'
   export default function Catalog() {
    const [items, setItems] = useState([])
    useEffect(()=>{ ` + test.effect + ` },[])
    return <article>{` + test.view + `}</article>
   }`
		project := testprogram.New(t, map[string]string{
			"package.json": `{"dependencies":{"next":"1"}}`,
			page:           source,
		}, func(options *core.CompilerOptions) { options.Jsx = core.JsxEmitPreserve })
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, page), "performance")
		reports := 0
		context.Reporter = func(_ *rule.Context, finding rule.Report) {
			if finding.RuleID == clientFetchedContentRuleID {
				reports++
			}
		}
		CheckClientFetchedContent(context.File, context)
		if reports != test.reports {
			t.Errorf("%s in %s: %d reports, want %d", test.effect, test.view, reports, test.reports)
		}
	}
}
