package taintcall_test

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type traceStep struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type wantedTrace struct {
	Label      string      `json:"label"`
	Hops       int         `json:"hops"`
	SourceKind string      `json:"sourceKind"`
	Steps      []traceStep `json:"steps"`
}

type traceCase struct {
	Program int            `json:"program"`
	Sink    model.SinkKind `json:"sink"`
	File    string         `json:"file"`
	Start   int            `json:"start"`
	End     int            `json:"end"`
	Text    string         `json:"text"`
	Want    *wantedTrace   `json:"want"`
}

// The testdata files hold every project the TypeScript taint tests traced, the sink argument and what TypeScript's
// context.taint.trace returned for it; trace_cases_extra.json adds those of the taint, taint-v2, nested summary and
// validator and framework source tests, trace_cases_guards.json those of projects the guard, taint, taint-v2, nested
// summary and security improvement tests traced that the other two leave out. Positions are UTF-16 offsets; the sources are ASCII.
func TestTaintTracesEqualTypescriptTests(t *testing.T) {
	for _, name := range []string{"trace_cases.json", "trace_cases_extra.json", "trace_cases_guards.json"} {
		t.Run(name, func(t *testing.T) { replayTraces(t, "testdata/"+name) })
	}
}

func replayTraces(t *testing.T, path string) {
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Programs []map[string]string `json:"programs"`
		Traces   []traceCase         `json:"traces"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for programIndex, files := range cases.Programs {
		project := testprogram.New(t, files)
		traces := []traceCase{}
		for _, test := range cases.Traces {
			if test.Program == programIndex {
				traces = append(traces, test)
			}
		}
		// The answer of a sink must not depend on which sinks of the program were traced before it.
		for _, order := range []string{"recorded", "reversed"} {
			api := taintcall.CreateTaint(project.Program)
			for _, test := range traces {
				node := testprogram.NodeAt(project.File(t, test.File), test.Start, test.End, ast.IsExpression)
				if node == nil {
					t.Errorf("%s %q: no node", test.File, test.Text)
					continue
				}
				got := traced((*api).Trace(node, test.Sink, nil))
				if !reflect.DeepEqual(got, test.Want) {
					gotText, _ := json.Marshal(got)
					wantText, _ := json.Marshal(test.Want)
					t.Errorf("program %d in %s order, %s of %q\n got %s\nwant %s\n%s", programIndex, order, test.Sink, test.Text, gotText, wantText, files["main.ts"])
				}
			}
			slices.Reverse(traces)
		}
	}
}

func traced(trace *model.Trace) *wantedTrace {
	if trace == nil {
		return nil
	}
	steps := []traceStep{}
	for _, step := range trace.Steps {
		steps = append(steps, traceStep{strings.TrimPrefix(step.File, testprogram.Root+"/"), step.Line, step.Text})
	}
	if len(steps) == 0 {
		steps = nil
	}
	return &wantedTrace{Label: trace.Label, Hops: trace.Hops, SourceKind: trace.SourceKind, Steps: steps}
}
