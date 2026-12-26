package exposurecors

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func h3TestExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"}, "("+source+");", core.ScriptKindTS)
	return unwrap(file.Statements.Nodes[0].Expression())
}

func TestH3MappedStatus(t *testing.T) {
	for _, test := range []struct {
		source string
		mapped bool
	}{
		{"200", true}, {"499.9", true}, {"500", false}, {"5e2", false}, {"0x194", true}, {"'400'", false}, {"-1", false}, {"status", false},
	} {
		if got := provenMappedStatus(h3TestExpression(test.source)); got != test.mapped {
			t.Errorf("status %s: got mapped=%v", test.source, got)
		}
	}
	statuses := jskit.NewMap[string, *ast.Node]()
	if !isServerErrorState(nil, statuses, nil) {
		t.Error("missing status should default to server error")
	}
	statuses.Set(h3Status, nil)
	if !isServerErrorState(nil, statuses, nil) {
		t.Error("an unknown status should keep the database check")
	}
}

func TestH3OptionOrderAndAccessors(t *testing.T) {
	context := &model.SecurityRuleContext{Context: &rule.Context{}}
	helpers := CreateErrorHelpers{LocalConst: func(value *ast.Node, _ *model.SecurityRuleContext) *ast.Node { return value }}
	inspect := func(source string) inspectedCreateErrorOptions {
		return inspectCreateErrorOptions(h3TestExpression(source), context, helpers)
	}
	spread := inspect(`{data: 1, a: 2, ...{get data(){return 3}, b: 4, a: 5}, cause: 6, c: 7, status: 400, status: 0}`)
	if !spread.dataWritable || spread.data == nil || spread.data.Text() != "3" || spread.statuses.Len() != 0 {
		t.Fatalf("a spread getter should write data and the final falsy status should shadow the first")
	}
	if keys := spread.keyedOptions.Keys(); !slices.Equal(keys, []string{"c", "a", "b"}) {
		t.Errorf("public options in reverse write order: %v", keys)
	}
	if value, _ := spread.keyedOptions.Get("a"); value == nil || value.Text() != "5" {
		t.Error("spread must replace the earlier value")
	}
	direct := inspect(`{get data(){return 1}, set data(next){}}`)
	if direct.dataWritable || direct.data == nil || direct.data.Text() != "1" {
		t.Error("a setter preserves the getter and prevents assignment")
	}
	computed := inspect(`{data:1, status:404, get [name](){return 3}}`)
	if computed.dataWritable || computed.statuses.Len() != 2 || len(computed.unkeyedOptions) != 1 {
		t.Error("unknown direct accessors must obscure both statuses and may prevent data writes")
	}
}

func TestH3OptionReplay(t *testing.T) {
	context := &model.SecurityRuleContext{Context: &rule.Context{}}
	initial := &createErrorState{
		data: h3TestExpression("0"), dataWritable: true,
		statuses:     jskit.NewMap[string, *ast.Node](),
		keyedOptions: jskit.NewMap[string, *ast.Node](),
		guards:       make(map[*ast.Node]bool),
	}
	if !logicalCanWrite(initial.data, logicalOr, nil) || logicalCanWrite(initial.data, logicalAnd, nil) || logicalCanWrite(initial.data, logicalNullish, nil) || !logicalCanWrite(h3TestExpression("null"), logicalNullish, nil) {
		t.Fatal("logical assignments must distinguish falsy and nullish values")
	}
	run := func(steps ...optionWriteStep) ([]*createErrorState, bool) {
		return executeOptionSteps(steps, []*createErrorState{cloneCreateErrorState(initial)}, context, CreateErrorHelpers{})
	}
	write := optionWriteStep{kind: optionAssign, key: h3DataProperty, value: h3TestExpression("1")}
	guard := &guardPredicate{key: h3TestExpression("redact"), truth: true}
	states, ok := run(
		optionWriteStep{kind: optionIf, thenSteps: []optionWriteStep{write}, guard: guard},
		optionWriteStep{kind: optionIf, thenSteps: []optionWriteStep{{kind: optionExit}}, guard: guard},
	)
	if !ok || len(states) != 1 || states[0].data != initial.data {
		t.Fatal("a repeated guard must not combine contradictory branches")
	}
	states, ok = run(optionWriteStep{kind: optionSwitch, clauses: []optionSwitchClause{
		{steps: []optionWriteStep{write}, mayBreakEarly: true},
		{isDefault: true, breaks: true},
	}})
	if !ok || len(states) != 3 || states[0].data != initial.data || states[1].data != initial.data || states[2].data != write.value {
		t.Fatal("expected early break, direct default and fallthrough in that order")
	}
	write.optional = true
	writes := slices.Repeat([]optionWriteStep{write}, 6)
	if states, ok = run(writes...); !ok || len(states) != maxCreateErrorStates {
		t.Fatal("six optional assignments must preserve all 64 paths")
	}
	if _, ok = run(append(writes, write)...); ok {
		t.Fatal("the seventh optional assignment must exceed the replay limit")
	}
}
