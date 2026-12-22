package taintcall_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

const preamble = `import express from 'express';
declare function sink(value: unknown): void;
declare function other(value: unknown): void;
const app = express();
`

// The express stub of the TypeScript security test helpers.
const expressStub = `export interface Request { body: any; query: Record<string, string>; params: Record<string, string>;
  headers: Record<string, string>; user?: { id: string }; get(name: string): string | undefined }
export interface Response { send(body: unknown): Response; redirect(url: string): void }
export interface Router { get(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router;
  post(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router }
export function Router(): Router;
declare function express(): Router; export default express;`

func project(t *testing.T, helpers string, body string) *testprogram.Project {
	t.Helper()
	return testprogram.New(t, map[string]string{
		"main.ts":                         preamble + helpers + "\napp.get('/items', (req, res) => { " + body + " });",
		"node_modules/express/index.d.ts": expressStub,
	})
}

func traceSink(t *testing.T, target *testprogram.Project, name string) *model.Trace {
	t.Helper()
	argument := testprogram.SinkArgument(t, target.File(t, "main.ts"), name)
	return (*taintcall.CreateTaint(target.Program)).Trace(argument, model.SinkKindSQL, nil)
}

func limitNote(target *testprogram.Project) string {
	if note := taintpath.TakeTaintLimitNote(target.Engine.Scan); note != nil {
		return note.Message
	}
	return ""
}

func levels(deepest int) string {
	lines := []string{"const level" + string(rune('0'+deepest)) + " = (value: string) => value;"}
	for level := deepest - 1; level > 0; level-- {
		lines = append(lines, "const level"+string(rune('0'+level))+" = (value: string) => level"+string(rune('0'+level+1))+"(value);")
	}
	return strings.Join(lines, "\n")
}

// Cases of the TypeScript taint limit tests.
func TestTaintLimitNotes(t *testing.T) {
	unrelated := strings.Repeat("get('constant');\n", 2100)
	moderate := strings.Repeat("get('constant');\n", 50)
	long := "function long(value: string) { let counter = 0; " + strings.Repeat("counter++; ", 41) + "return value; }"
	callers := "function one(value: string) { sink(value); }\n" +
		"function two(value: string) { one(value); }\nfunction three(value: string) { two(value); }\n" +
		"function four(value: string) { three(value); }\nfunction five(value: string) { four(value); }\n" +
		"function six(value: string) { five(value); }"
	for _, test := range []struct {
		name, helpers, body string
		label               string
		note                string
	}{
		{"deep helper chain", levels(4), "sink(level1(req.query.x));", "", `^Note: taint analysis stopped at the call-chain depth limit 1 time;`},
		{"deep caller chain", callers, "six(req.query.x);", "", `call-chain depth limit \d+ times?;`},
		{"long helper", long, "sink(long(req.query.x)); sink(long(req.query.x));", "", `skipped 1 helper function too long to summarize`},
		{"within limits", "const clean = (value: string) => value;", "sink(clean(req.query.x));", "req.query.x", `^$`},
		{"thousands of same-named calls", "function get(value: string) { sink(value); }\n" + unrelated, "get(req.query.x);", "",
			`capped the call sites examined for 1 function;`},
		{"moderate number of calls", "function get(value: string) { sink(value); }\n" + moderate, "get(req.query.x);", "req.query.x", `^$`},
	} {
		target := project(t, test.helpers, test.body)
		label := ""
		if trace := traceSink(t, target, "sink"); trace != nil {
			label = trace.Label
		}
		traceSink(t, target, "sink")
		if note := limitNote(target); label != test.label || !regexp.MustCompile(test.note).MatchString(note) {
			t.Errorf("%s: label %q, note %q", test.name, label, note)
		}
		if note := limitNote(target); note != "" {
			t.Errorf("%s: the note is reported twice: %q", test.name, note)
		}
	}
}

func TestCappedCallSiteNoteCountsEveryFunctionOfTheName(t *testing.T) {
	target := project(t, "function get(value: string) { sink(value); }\nconst store = { get(value: string) { other(value); } };\n"+
		strings.Repeat("get('constant');\n", 2100), "get(req.query.x); store.get(req.query.y);")
	api := *taintcall.CreateTaint(target.Program)
	for _, name := range []string{"sink", "other"} {
		api.Trace(testprogram.SinkArgument(t, target.File(t, "main.ts"), name), model.SinkKindSQL, nil)
	}
	if note := limitNote(target); !strings.Contains(note, "capped the call sites examined for 2 functions;") {
		t.Errorf("note %q", note)
	}
}

func TestLimitsOfSeveralProgramsAreTotalledInOneNote(t *testing.T) {
	first := project(t, levels(4), "sink(level1(req.query.x));")
	targets := []*testprogram.Project{first, project(t, levels(4), "sink(level1(req.query.x));"), project(t, levels(4), "sink(level1(req.query.x));")}
	for _, target := range targets {
		target.Engine.Scan = first.Engine.Scan
		traceSink(t, target, "sink")
	}
	if note := limitNote(first); !strings.Contains(note, "call-chain depth limit 3 times;") {
		t.Errorf("note %q", note)
	}
}

// Each value reads the one before it twice, so one walk per path would take 2^40 steps and never finish.
func TestValuesReadAlongManyPathsAreTracedInLinearTime(t *testing.T) {
	chain := func(leaf string, last string) string {
		body := "const value0 = " + leaf + ";"
		for level := 1; level <= 40; level++ {
			body += " const value" + strconv.Itoa(level) + " = value" + strconv.Itoa(level-1) + " + value" + strconv.Itoa(level-1) + ";"
		}
		return body + " sink(value40" + last + ");"
	}
	for _, test := range []struct{ leaf, last, label string }{
		{"level1('fixed')", "", ""},
		{"level1('fixed') + req.query.x", "", "req.query.x"},
		{"level1('fixed')", " + req.query.x", "req.query.x"},
		{"level1(req.query.x)", "", ""},
	} {
		label := ""
		if trace := traceSink(t, project(t, levels(4), chain(test.leaf, test.last)), "sink"); trace != nil {
			label = trace.Label
		}
		if label != test.label {
			t.Errorf("%s%s: label %q, want %q", test.leaf, test.last, label, test.label)
		}
	}
}
