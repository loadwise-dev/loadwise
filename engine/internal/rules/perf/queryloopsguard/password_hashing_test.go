package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BenchmarkMentionsSyncHash(b *testing.B) {
	source := strings.Repeat("export const read = () => fs.readFileSync(file);\n", 256)
	b.SetBytes(int64(len(source)))
	b.ReportAllocs()
	for b.Loop() {
		mentionsSyncHash("/handlers/server.ts", source)
	}
}

func passwordHashTestCall(t *testing.T, text string) *ast.Node {
	t.Helper()
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/handlers/server.ts", Path: "/handlers/server.ts"}, text, core.ScriptKindTS)
	for _, node := range tsx.Preorder(source) {
		if ast.IsCallExpression(node) {
			return node
		}
	}
	t.Fatalf("missing call in %q", text)
	return nil
}

func TestPasswordHashReplacement(t *testing.T) {
	for _, example := range []struct{ source, label, replacement string }{
		{"(hashes!).hashRawSync(  secret,   { memoryCost: 512 }, ...more)", "hashes", "await (hashes!).hashRaw(secret, { memoryCost: 512 }, ...more)"},
		{"verifySync('😺', /* no trivia */ password)", "fallback", "await verify('😺', password)"},
		{"hashers.current.hashSync()", "fallback", "await hashers.current.hash()"},
		{"名字.hashSync(秘密, { cost: 10 })", "名字", "await 名字.hash(秘密, { cost: 10 })"},
	} {
		call := passwordHashTestCall(t, example.source)
		if label := passwordHashingReceiverLabel(call.Expression(), "fallback"); label != example.label {
			t.Errorf("%s label = %q, want %q", example.source, label, example.label)
		}
		name := passwordHashingCalledName(call.Expression())
		if replacement := sameArgumentsReplacement(call, name.Text()); replacement != example.replacement {
			t.Errorf("%s replacement = %q, want %q", example.source, replacement, example.replacement)
		}
	}
}

func TestPasswordHashRequestPath(t *testing.T) {
	for _, example := range []struct{ source, description, helper string }{
		{"async function handler() {\r\n  hashSync(secret) }", "`handler` (server.ts:2)", ""},
		{"const read = (request) => {\u2028 run() }", "`read` (server.ts:2)", ""},
		{"function outer(req) { function nested() { run() } }", "`outer` (server.ts:1)", "nested"},
		{"function* work() { run() }", "", ""},
		{"class Model { save(value, req) { run() } }", "", "save"},
		{"(async () => { run() })", "server.ts:1", ""},
	} {
		call := passwordHashTestCall(t, example.source)
		description := ""
		if requestPathOwner(call) != nil {
			description = callerDescription(call)
		}
		helper := ""
		if declaration := syncHelper(call); declaration != nil {
			helper = declarationName(declaration)
		}
		if description != example.description || helper != example.helper {
			t.Errorf("%s: description %q, helper %q, want %q and %q", example.source, description, helper, example.description, example.helper)
		}
	}
}

func TestPasswordHashPresence(t *testing.T) {
	for _, example := range []struct {
		text string
		want bool
	}{
		{"bcrypt.hashSync(value)", true}, {"compareSync2", false}, {"myverifySync", false},
		{"genSaltSync", true}, {"$verifySync", true}, {"hashRawSync", false},
		{"readFileSync(path)", false}, {"hashsync()", false}, {"_genSaltSync(); verifySync_()", false},
		{"readFileSync(path); compareSync()", true}, {"prehashSync(); hashSync()", true},
		{"éhashSync界", true}, {"📁$genSaltSync()", true},
	} {
		if mentionsSyncHash("/handlers/server.ts", example.text) != example.want {
			t.Errorf("unexpected sync hash match for %q", example.text)
		}
	}
	for _, filename := range []string{"/project/node_modules/lib/index.ts", `C:\project\node_modules\lib\index.ts`, "/repo/types.d.ts", "/repo/data.json"} {
		if mentionsSyncHash(filename, "hashSync()") {
			t.Errorf("expected to ignore %q", filename)
		}
	}
}
