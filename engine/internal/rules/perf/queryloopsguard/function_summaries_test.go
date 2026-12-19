package queryloopsguard

import (
	"reflect"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func TestReachableEffectsOrderAndDepth(t *testing.T) {
	source := parseSummarySource("function root(){} function left(){} function right(){} function shared(){} function middle(){} function last(){} function beyond(){}")
	functions := tsx.Statements(source.AsNode())
	root, left, right, shared := functions[0], functions[1], functions[2], functions[3]
	middle, last, beyond := functions[4], functions[5], functions[6]
	reader := &functionSummaries{
		localFacts: map[model.FunctionWithBody]*ownFacts{
			root:   {callees: []model.FunctionWithBody{left, right}},
			left:   {callees: []model.FunctionWithBody{shared}, queries: []model.QueryFact{{Label: "first"}}},
			right:  {callees: []model.FunctionWithBody{shared, root}, queries: []model.QueryFact{{Label: "second"}}},
			shared: {callees: []model.FunctionWithBody{middle}, queries: []model.QueryFact{{Label: "third"}, {Label: "first"}}},
			middle: {callees: []model.FunctionWithBody{last}},
			last:   {callees: []model.FunctionWithBody{beyond}, blocking: []model.BlockingFact{{Label: "readFileSync"}}},
			beyond: {},
		},
		summaries: make(map[model.FunctionWithBody]*model.FunctionSummary),
	}
	summary := reader.effectsSummary(root)
	reader.summaries[root] = summary
	if !summary.Complete || summary != reader.SummaryOf(root) || len(summary.Queries) != 3 || len(summary.Blocking) != 1 {
		t.Fatalf("unexpected effects: %+v", summary)
	}
	for index, label := range []string{"first", "second", "third"} {
		if summary.Queries[index].Fact.Label != label {
			t.Fatalf("query order: %+v", summary.Queries)
		}
	}
	if !reflect.DeepEqual(summary.Queries[2].Via, []string{"left", "shared"}) ||
		!reflect.DeepEqual(summary.Blocking[0].Via, []string{"left", "shared", "middle", "last"}) {
		t.Fatalf("wrong paths: %+v", summary)
	}
	reader.localFacts[beyond].queries = []model.QueryFact{{Label: "out of range"}}
	if reader.effectsSummary(root).Complete {
		t.Fatal("work beyond the depth limit must mark the summary incomplete")
	}
}

func TestDistinctEffectsUsesSiteAndLabel(t *testing.T) {
	site := model.EffectSite{File: "C:/猫.ts", Line: 1, Column: 12}
	first := model.BlockingFact{EffectSite: site, Label: "sync"}
	other := first
	other.Column++
	effects := []model.Reached[model.BlockingFact]{
		{Fact: first, Via: []string{"a"}}, {Fact: first, Via: []string{"b"}},
		{Fact: other}, {Fact: model.BlockingFact{EffectSite: site, Label: "sync2"}},
	}
	got := distinctEffects(effects)
	if len(got) != 3 || got[0].Via[0] != "a" || got[1].Fact.Column != 13 || got[2].Fact.Label != "sync2" {
		t.Fatalf("distinct effects: %+v", got)
	}
}
