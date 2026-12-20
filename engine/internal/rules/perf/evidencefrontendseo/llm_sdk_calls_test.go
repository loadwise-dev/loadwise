package evidencefrontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func llmTestCall(source string) *ast.Node {
	const name = "/entry.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{
		FileName: name,
		Path:     tspath.ToPath(name, "/", false),
	}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestLLMCallWithoutOptions(t *testing.T) {
	call := llmTestCall("client.responses.create();")
	LlmMaxTokensCheck(call, &rule.Context{Reporter: func(*rule.Context, *ast.Node, string, string, string, *rule.Object) {
		t.Fatal("a call without an options literal must stay quiet")
	}})
}

func TestLLMOutputCapTarget(t *testing.T) {
	for _, test := range []struct{ call, key string }{
		{"client.beta.chat['completions'].parse({})", "max_completion_tokens"},
		{"(client.responses)['stream']({})", "max_output_tokens"},
		{"client.completions.create({})", ""},
		{"client.responses[method]({})", ""},
	} {
		resource, key := outputCapTarget(llmTestCall(test.call))
		if key != test.key || (resource == nil) != (test.key == "") {
			t.Errorf("outputCapTarget(%s) = %q, want %q", test.call, key, test.key)
		}
	}
}

func TestLLMOutputCapLastWrite(t *testing.T) {
	for _, test := range []struct {
		options string
		missing bool
	}{
		{"{maxTokens: 1, ...{maxTokens: null}}", true},
		{"{maxTokens: void 0, maxTokens: 0}", false},
		{"{...options, maxTokens: void 0}", true},
		{"{maxTokens: null, ...options}", false},
		{"{...{get other() { return 1; }}}", false},
	} {
		options := tsx.Arguments(llmTestCall("call(" + test.options + ")"))[0]
		if got := lacksOutputCap(options, nil, []string{"maxTokens"}); got != test.missing {
			t.Errorf("lacksOutputCap(%s) = %t, want %t", test.options, got, test.missing)
		}
	}
}

func TestLLMPackageOf(t *testing.T) {
	for _, test := range []struct{ path, want string }{
		{"ai/dist/index.d.ts", "ai"},
		{"@google/genai/dist/index.d.ts", "@google/genai"},
		{"cohere-ai", "cohere-ai"},
		{"@scope", "@scope/undefined"},
	} {
		if got := packageOf(test.path); got != test.want {
			t.Errorf("packageOf(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}

func TestLLMCapPreferences(t *testing.T) {
	const filename = "/entry.ts"
	const source = `
		declare class ChatOpenAI { constructor(options?: {maxCompletionTokens?: number; maxTokens?: number}); }
		declare class Legacy { constructor(options?: {maxCompletionTokens?: number}); }
		declare class Other { constructor(options?: {maxOutputTokens?: number}); }
		new ChatOpenAI();
		new Legacy();
		new Other();
	`
	fileSystem := vfstest.FromMap(map[string]string{filename: source}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	statements := program.GetSourceFile(filename).Statements.Nodes
	model := langChainModels()[0]
	for i, want := range []string{"maxTokens", "maxCompletionTokens", ""} {
		if got := constructorCapKey(statements[3+i].Expression(), &model, typeChecker); got != want {
			t.Errorf("constructor %d preferred %q, want %q", i, got, want)
		}
	}
}

func TestLLMCapLikeKey(t *testing.T) {
	for _, test := range []struct {
		name    string
		matches bool
	}{
		{"MAX_TOKENS", true}, {"maxTokens", true}, {"maxOutputTokens", true},
		{"xmaxTokens", false}, {"max\ntokens", false}, {"maxTokensPerSecond", false},
	} {
		if capLikeKey.Test(test.name) != test.matches {
			t.Errorf("cap-like key %q, want %t", test.name, test.matches)
		}
	}
}

func TestLLMOutputBudget(t *testing.T) {
	for _, test := range []struct {
		raw  string
		want float64
	}{
		{"", 0}, {"null", 0}, {"true", 0}, {`"10"`, 0}, {"-1", 0}, {"0", 0},
		{"0.5", 0}, {"1e3", 1000}, {"9007199254740991", 9007199254740991}, {"9007199254740992", 0},
	} {
		if got := outputBudget([]byte(test.raw)); got != test.want {
			t.Errorf("outputBudget(%q) = %v, want %v", test.raw, got, test.want)
		}
	}
}
