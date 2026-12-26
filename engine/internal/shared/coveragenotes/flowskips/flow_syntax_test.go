package flowskips

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFailsOnlyOnFlowSyntax(t *testing.T) {
	flow := map[string]string{
		"maybe member":        "// @flow\nclass A {\n  strict: ?boolean;\n  after: ?() => void | Promise<void>;\n}\n",
		"maybe parameter":     "// @flow\nfunction f(x: ?string) {}\n",
		"cast":                "// @flow\nconst keys = Object.keys((where.sorts: any));\n",
		"object pattern cast": "// @flow\ntype = ({ type }: SchemaField);\n",
		"unnamed parameters":  "// @flow\nclass A {\n  static filter: (boolean, ?boolean) => void;\n  static check: any => void;\n}\n",
		"bounded generic":     "// @flow\nclass A {\n  same<T: { [key: string]: any }>(a: T) {}\n}\n",
		"array parameters":    "// @flow\nclass A {\n  static filter: (boolean, any[], ?boolean) => void;\n}\n",
		"parenthesised types": "// @flow\nconst f = (a: ?string): (Clause) => {};\ntype B = { verify: ?(boolean | (Request => boolean)) };\n",
		"exact object":        "// @flow\ntype A = {| a: ?number |};\n",
		"byte order mark":     "\ufeff// @flow\nfunction f(x: ?string) {}\n",
	}
	for name, source := range flow {
		if !failsOnlyOnFlowSyntax("/a.js", source) {
			t.Errorf("%s: want Flow", name)
		}
	}
	broken := map[string]string{
		"open call":                "// @flow\nfunction f(x: ?string) {}\nconst y = (;\n",
		"unclosed brace":           "// @flow\nfunction f(x: ?string) {\n",
		"named argument":           "// @flow\nf(a: b);\n",
		"object without a comma":   "// @flow\nconst a = { b: 1 c: 2 };\n",
		"empty index":              "// @flow\nf(a[]);\n",
		"stray operator":           "// @flow\nconst a: ?number = 1 +;\n",
		"cast without its bracket": "// @flow\nconst a = (b: any;\n",
	}
	for name, source := range broken {
		if failsOnlyOnFlowSyntax("/a.js", source) {
			t.Errorf("%s: want a parse error", name)
		}
	}
}

func TestMaybeTypedFlowFileIsListedAsFlow(t *testing.T) {
	environment := &Environment{CurrentDirectory: "/repo", FS: vfstest.FromMap(map[string]string{
		"/repo/package.json": "{}",
		"/repo/options.js":   "// @flow\nclass A {\n  strict: ?boolean;\n}\n",
	}, true)}
	skipped := &coveragenotes.SkippedFiles{}
	RecordUnparsedFile(environment, &recorder{}, skipped, UnparsedFile{Filename: "/repo/options.js", Failures: []SyntaxFailure{{Code: 1005, Line: 2}}, Describe: describeAs("options.js")})
	if FlowSkipCount(skipped) != 1 {
		t.Fatalf("flow skips %d, want 1", FlowSkipCount(skipped))
	}
}
