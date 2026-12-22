package filesci

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// The expected values were recorded from the TypeScript implementation.

type parityFile struct {
	HclCases []struct {
		Input    string `json:"input"`
		Expected string `json:"expected"`
	} `json:"hclCases"`
	JsonCases []struct {
		Input    string `json:"input"`
		Expected string `json:"expected"`
	} `json:"jsonCases"`
	TemplateCases []struct {
		File       string `json:"file"`
		Input      string `json:"input"`
		IsTemplate bool   `json:"isTemplate"`
		Expected   string `json:"expected"`
	} `json:"templateCases"`
	SecretCases struct {
		IsSecretKey            [][]any `json:"isSecretKey"`
		IsDefaultPassword      [][]any `json:"isDefaultPassword"`
		IsPlaceholderValue     [][]any `json:"isPlaceholderValue"`
		IsStrongTemplateSecret [][]any `json:"isStrongTemplateSecret"`
		UrlCredentials         [][]any `json:"urlCredentials"`
		RedactedValueNote      [][]any `json:"redactedValueNote"`
		WithheldPrefix         string  `json:"withheldPrefix"`
	} `json:"secretCases"`
	DockerCases struct {
		Defaults [][]any `json:"defaults"`
		Stages   [][]any `json:"stages"`
	} `json:"dockerCases"`
	EnvNames  [][]any `json:"envNames"`
	FuzzCases struct {
		Hcl []struct {
			Input    string `json:"input"`
			Expected string `json:"expected"`
		} `json:"hcl"`
		Json []struct {
			Input    string `json:"input"`
			Expected string `json:"expected"`
		} `json:"json"`
		Template []struct {
			File     string `json:"file"`
			Input    string `json:"input"`
			Expected string `json:"expected"`
		} `json:"template"`
	} `json:"fuzzCases"`
	WalkCase struct {
		Files    []string `json:"files"`
		Expected []string `json:"expected"`
		Tracked  bool     `json:"tracked"`
	} `json:"walkCase"`
}

func loadParity(t *testing.T) parityFile {
	t.Helper()
	bytes, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parity parityFile
	raw := []byte(strings.ReplaceAll(string(bytes), "__DUMMY_STRIPE_LIVE__", "sk_"+"live_"+"abcdefghijklmnopqrstuvwx"))
	if err := json.Unmarshal(raw, &parity); err != nil {
		t.Fatal(err)
	}
	return parity
}

// tokens is a JSON text as its token stream, so two spellings of one value (escapes) and the key order of its objects
// compare as they should.
func tokens(t *testing.T, text string) string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	var out strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		encoded, _ := json.Marshal(token)
		out.Write(encoded)
		out.WriteByte(' ')
	}
	return out.String()
}

func canonicalOf(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return buffer.String()
}

func hclValueOf(value HclValue) any {
	switch value.Kind {
	case HclString:
		return map[string]any{"kind": "string", "value": value.Value, "literal": value.Literal}
	case HclBool:
		return map[string]any{"kind": "bool", "value": value.Bool}
	case HclNumber:
		if math.IsNaN(value.Number) {
			return map[string]any{"kind": "number", "value": "NaN"}
		}
		return map[string]any{"kind": "number", "value": value.Number}
	case HclList:
		items := []any{}
		for _, item := range value.Items {
			items = append(items, hclValueOf(item))
		}
		return map[string]any{"kind": "list", "items": items}
	}
	return map[string]any{"kind": "other"}
}

func hclBlocksOf(blocks []*HclBlock) []any {
	result := []any{}
	for _, block := range blocks {
		attributes := []any{}
		block.Attributes.Each(func(name string, attribute HclAttribute) {
			attributes = append(attributes, []any{name, map[string]any{
				"name": attribute.Name, "line": attribute.Line, "column": attribute.Column, "value": hclValueOf(attribute.Value),
			}})
		})
		result = append(result, map[string]any{
			"type": block.Type, "labels": append([]string{}, block.Labels...), "line": block.Line, "column": block.Column,
			"attributes": attributes, "blocks": hclBlocksOf(block.Blocks),
		})
	}
	return result
}

func jsonValueOf(value *JsonValue) any {
	switch value.Kind {
	case JsonObject:
		entries := []any{}
		value.Entries.Each(func(key string, member *JsonValue) { entries = append(entries, []any{key, jsonValueOf(member)}) })
		return map[string]any{"kind": "object", "entries": entries}
	case JsonArray:
		items := []any{}
		for _, item := range value.Items {
			items = append(items, jsonValueOf(item))
		}
		return map[string]any{"kind": "array", "items": items}
	case JsonString:
		return map[string]any{"kind": "string", "value": value.Value, "line": value.Line, "column": value.Column}
	}
	return map[string]any{"kind": "other"}
}

func findingsText(findings []model.FileFinding) string {
	if len(findings) == 0 {
		return "[]"
	}
	return canonicalOf(findings)
}

func TestParseHcl(t *testing.T) {
	for index, testCase := range loadParity(t).HclCases {
		if got := tokens(t, canonicalOf(hclBlocksOf(ParseHcl(testCase.Input)))); got != tokens(t, testCase.Expected) {
			t.Errorf("case %d %q\n got %s\nwant %s", index, testCase.Input, got, tokens(t, testCase.Expected))
		}
	}
}

func TestParseJsonValue(t *testing.T) {
	for index, testCase := range loadParity(t).JsonCases {
		if got := tokens(t, canonicalOf(jsonValueOf(ParseJsonValue("x.json", testCase.Input)))); got != tokens(t, testCase.Expected) {
			t.Errorf("case %d %q\n got %s\nwant %s", index, testCase.Input, got, tokens(t, testCase.Expected))
		}
	}
}

func TestJsonAccessors(t *testing.T) {
	value := ParseJsonValue("x.json", `{"a": ["x", "y"], "b": "s"}`)
	if got := ItemsOf(Member(value, "a")); len(got) != 2 {
		t.Errorf("ItemsOf = %d items", len(got))
	}
	if StringOf(Member(value, "b")) == nil || StringOf(Member(value, "a")) != nil || Member(nil, "a") != nil || len(ItemsOf(nil)) != 0 {
		t.Error("StringOf or Member misbehave on a non-matching value")
	}
}

func TestCheckServerTemplateMarkup(t *testing.T) {
	for index, testCase := range loadParity(t).TemplateCases {
		if IsServerTemplateFile(testCase.File) != testCase.IsTemplate {
			t.Errorf("case %d: IsServerTemplateFile(%q) differs", index, testCase.File)
		}
		got := tokens(t, findingsText(CheckServerTemplateMarkup("template-raw-html-binding", testCase.File, testCase.Input)))
		if want := tokens(t, testCase.Expected); got != want {
			t.Errorf("case %d %s %q\n got %s\nwant %s", index, testCase.File, testCase.Input, got, want)
		}
	}
}

func TestSecretValues(t *testing.T) {
	cases := loadParity(t).SecretCases
	if WithheldPrefix != cases.WithheldPrefix {
		t.Errorf("WithheldPrefix = %q", WithheldPrefix)
	}
	for _, entry := range cases.IsSecretKey {
		if got := IsSecretKey(entry[0].(string)); got != entry[1].(bool) {
			t.Errorf("IsSecretKey(%q) = %v", entry[0], got)
		}
	}
	for _, entry := range cases.IsDefaultPassword {
		if got := IsDefaultPassword(entry[0].(string)); got != entry[1].(bool) {
			t.Errorf("IsDefaultPassword(%q) = %v", entry[0], got)
		}
	}
	for _, entry := range cases.IsPlaceholderValue {
		if got := IsPlaceholderValue(entry[0].(string), entry[1].(string)); got != entry[2].(bool) {
			t.Errorf("IsPlaceholderValue(%q, %q) = %v", entry[0], entry[1], got)
		}
	}
	for _, entry := range cases.IsStrongTemplateSecret {
		if got := IsStrongTemplateSecret(entry[0].(string), entry[1].(string)); got != entry[2].(bool) {
			t.Errorf("IsStrongTemplateSecret(%q, %q) = %v", entry[0], entry[1], got)
		}
	}
	for _, entry := range cases.UrlCredentials {
		got := "null"
		if result := UrlCredentials(entry[0].(string), entry[1].(bool)); result != nil {
			got = `{"local":false}`
			if result.Local {
				got = `{"local":true}`
			}
		}
		want, isText := entry[2].(string)
		if !isText {
			want = "null"
		}
		if got != want {
			t.Errorf("UrlCredentials(%q, %v) = %s, want %s", entry[0], entry[1], got, want)
		}
	}
	for _, entry := range cases.RedactedValueNote {
		if got := RedactedValueNote(entry[0].(string)); got != entry[1].(string) {
			t.Errorf("RedactedValueNote(%q) = %q, want %q", entry[0], got, entry[1])
		}
	}
}

func TestEnvFileNames(t *testing.T) {
	for _, entry := range loadParity(t).EnvNames {
		if got := IsEnvFileName(entry[0].(string)); got != entry[1].(bool) {
			t.Errorf("IsEnvFileName(%q) = %v", entry[0], got)
		}
	}
}

var dockerInstructions = []ArgumentInstruction{
	{Line: 1, Name: "ARG", Args: `SCOPE=prod VERSION="1.2" TAG='x y' EMPTY= PLAIN`},
	{Line: 2, Name: "FROM", Args: "node"},
	{Line: 3, Name: "ARG", Args: "SCOPE=staging"},
	{Line: 9, Name: "ARG", Args: "LATE=1"},
	{Line: 4, Name: "ARG", Args: "a.b=1 -c=2 é=3 NAME=é"},
}

type dockerStage struct {
	alias *string
}

func TestDockerDynamicBase(t *testing.T) {
	cases := loadParity(t).DockerCases
	for _, entry := range cases.Defaults {
		defaults := ArgumentDefaults(dockerInstructions, int(entry[0].(float64)))
		got := [][]string{}
		defaults.Each(func(key string, value string) { got = append(got, []string{key, value}) })
		gotText, _ := json.Marshal(got)
		wantText, _ := json.Marshal(entry[1])
		if tokens(t, string(gotText)) != tokens(t, string(wantText)) {
			t.Errorf("ArgumentDefaults(line %v) = %s, want %s", entry[0], gotText, wantText)
		}
	}
	text := func(value string) *string { return &value }
	stages := []dockerStage{{text("release-prod")}, {text("Release-STAGING")}, {nil}, {text("base")}, {text("release-")}, {text("x.y")}}
	for _, entry := range cases.Stages {
		for position, line := range []int{3, 5} {
			matched := []int{}
			for _, stage := range CandidateBaseStages(entry[0].(string), stages, ArgumentDefaults(dockerInstructions, line), func(stage dockerStage) *string { return stage.alias }) {
				for index := range stages {
					if stages[index] == stage {
						matched = append(matched, index)
					}
				}
			}
			gotText, _ := json.Marshal(matched)
			wantText, _ := json.Marshal(entry[1].([]any)[position])
			if string(gotText) != string(wantText) {
				t.Errorf("CandidateBaseStages(%q, line %d) = %s, want %s", entry[0], line, gotText, wantText)
			}
		}
	}
}

type corpusEntry struct {
	Kind     string `json:"kind"`
	Expected string `json:"expected"`
}

// TestCorpusFiles runs the readers over the files of the corpus repositories (LOADWISE_CORPUS, or the folder beside the
// worktree's parent) that testdata/corpus.json lists, and skips when there is no corpus.
func TestCorpusFiles(t *testing.T) {
	corpus := os.Getenv("LOADWISE_CORPUS")
	if corpus == "" {
		corpus = filepath.Join("..", "..", "..", "..", "..", "loadwise-corpus")
	}
	if _, err := os.Stat(corpus); err != nil {
		t.Skip("no corpus folder")
	}
	listing, err := os.ReadFile(filepath.Join("testdata", "corpus.json"))
	if err != nil {
		t.Skip("no corpus.json")
	}
	var entries map[string]corpusEntry
	if err := json.Unmarshal(listing, &entries); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for file, entry := range entries {
		bytes, err := os.ReadFile(filepath.Join(corpus, filepath.FromSlash(file)))
		if err != nil {
			continue
		}
		text := string(bytes)
		var got string
		switch entry.Kind {
		case "hcl":
			got = canonicalOf(hclBlocksOf(ParseHcl(text)))
		case "json":
			got = canonicalOf(jsonValueOf(ParseJsonValue(file, text)))
		default:
			got = findingsText(CheckServerTemplateMarkup("template-raw-html-binding", file, text))
		}
		if tokens(t, got) != tokens(t, entry.Expected) {
			t.Errorf("%s differs from the TypeScript output", file)
		}
		checked++
	}
	t.Logf("%d corpus files compared", checked)
}

func TestListProjectFilesOutsideGit(t *testing.T) {
	walkCase := loadParity(t).WalkCase
	root, isIgnored := walkFixture(t, walkCase.Files)
	defer scanservice.EnableGit()()
	result := ListProjectFiles(osvfs.FS(), root, isIgnored, false)
	listed, tracked := result.Files, result.Tracked
	if relative := relativeSorted(root, listed); tracked != walkCase.Tracked || !slices.Equal(relative, walkCase.Expected) {
		t.Errorf("walk = %v (tracked %v), want %v (tracked %v)", relative, tracked, walkCase.Expected, walkCase.Tracked)
	}
}

// TestWalk runs the directory walk of the non-git branch directly.
func TestWalk(t *testing.T) {
	walkCase := loadParity(t).WalkCase
	root, isIgnored := walkFixture(t, walkCase.Files)
	if relative := relativeSorted(root, walk(osvfs.FS(), root, root, []string{}, isIgnored)); !slices.Equal(relative, walkCase.Expected) {
		t.Errorf("walk = %v, want %v", relative, walkCase.Expected)
	}
}

func relativeSorted(root string, files []string) []string {
	relative := []string{}
	for _, file := range files {
		relative = append(relative, strings.TrimPrefix(file, root+"/"))
	}
	jskit.SortStrings(relative)
	return relative
}

// walkFixture writes the files of the walk case below a temporary folder and returns it with the case's ignore rules.
func walkFixture(t *testing.T, files []string) (string, model.PathPredicate) {
	t.Helper()
	root := filepath.ToSlash(t.TempDir())
	for _, file := range files {
		absolute := filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	isIgnored := func(absolute string, subtree bool) bool {
		if subtree {
			return absolute[strings.LastIndex(absolute, "/")+1:] == "skipme"
		}
		return strings.HasSuffix(absolute, ".ignored")
	}
	return root, isIgnored
}

// TestMutatedInputs compares the readers with the TypeScript on mutated copies of the inputs above.
func TestMutatedInputs(t *testing.T) {
	fuzz := loadParity(t).FuzzCases
	for index, testCase := range fuzz.Hcl {
		if got := tokens(t, canonicalOf(hclBlocksOf(ParseHcl(testCase.Input)))); got != tokens(t, testCase.Expected) {
			t.Errorf("hcl mutant %d %q\n got %s\nwant %s", index, testCase.Input, got, tokens(t, testCase.Expected))
		}
	}
	for index, testCase := range fuzz.Json {
		if got := tokens(t, canonicalOf(jsonValueOf(ParseJsonValue("x.json", testCase.Input)))); got != tokens(t, testCase.Expected) {
			t.Errorf("json mutant %d %q\n got %s\nwant %s", index, testCase.Input, got, tokens(t, testCase.Expected))
		}
	}
	for index, testCase := range fuzz.Template {
		got := tokens(t, findingsText(CheckServerTemplateMarkup("template-raw-html-binding", testCase.File, testCase.Input)))
		if want := tokens(t, testCase.Expected); got != want {
			t.Errorf("template mutant %d %s %q\n got %s\nwant %s", index, testCase.File, testCase.Input, got, want)
		}
	}
}
