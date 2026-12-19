package sharedcoreunit

import (
	"reflect"
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestParseOrderedJSONKeepsKeyOrderAndListsArrayIndicesFirst(t *testing.T) {
	value, err := parseOrderedJSON(`{"b":1,"10":2,"a":{"z":true},"2":null}`)
	if err != nil {
		t.Fatal(err)
	}
	object := asRecord(value)
	if got, want := ownKeys(object), []string{"2", "10", "b", "a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ownKeys = %v, want %v", got, want)
	}
	if !hasOwn(object, "2") {
		t.Fatal("a null value is still an own key")
	}
}

func TestParseOrderedJSONSyntaxError(t *testing.T) {
	if _, err := parseOrderedJSON(`{"a":}`); err == nil {
		t.Fatal("expected a syntax error")
	}
	if _, err := parseOrderedJSON(`{} x`); err == nil {
		t.Fatal("expected an error for text after the value")
	}
}

func TestEscapeLineBreaks(t *testing.T) {
	got := escapeLineBreaks("a\rb\nc\u0085d\u2028e\u2029f")
	if want := `a\rb\nc\u0085d\u2028e\u2029f`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCheckRuleOptionsMessagesAndNormalization(t *testing.T) {
	parsed, _ := parseOrderedJSON(`{"allowedMethods":["log","log","warn"],"maxDepth":0}`)
	problems := []string{}
	checkRuleOptions("stray-console", parsed, "rules", &problems)
	want := []string{`unknown option "maxDepth" for rule "stray-console" in rules.` + " Did you mean \"allowedMethods\"?"}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], `unknown option "maxDepth" for rule "stray-console" in rules.`) {
		t.Fatalf("problems = %q, want prefix of %q", problems, want)
	}
	allowed, _ := property(asRecord(parsed), "allowedMethods").([]any)
	if !reflect.DeepEqual(allowed, []any{"log", "warn"}) {
		t.Fatalf("allowedMethods = %v", allowed)
	}

	problems = nil
	bounds, _ := parseOrderedJSON(`{"minCost":32,"x":1}`)
	checkRuleOptions("bcrypt-low-cost", bounds, "rules", &problems)
	if len(problems) < 2 || problems[0] != `option "minCost" for rule "bcrypt-low-cost" in rules must be <= 31.` {
		t.Fatalf("problems = %q", problems)
	}

	problems = nil
	small, _ := parseOrderedJSON(`{"maxOutputTokens":1.5}`)
	checkRuleOptions("llm-call-without-max-tokens", small, "rules", &problems)
	if want := `option "maxOutputTokens" for rule "llm-call-without-max-tokens" in rules must be a integer.`; len(problems) != 1 || problems[0] != want {
		t.Fatalf("problems = %q, want %q", problems, want)
	}
}

func TestCheckRuleLevels(t *testing.T) {
	parsed, _ := parseOrderedJSON(`{"known":"warn","other":{"level":"loud","extra":1},"known-too":{"options":{}}}`)
	problems := []string{}
	checkRuleLevels(parsed, "rules", jskit.NewSet("known", "known-too"), &problems)
	if len(problems) < 4 {
		t.Fatalf("problems = %q", problems)
	}
	if !strings.HasPrefix(problems[0], `unknown rule id "other" in rules.`) || problems[1] != `rules.other needs a level of off, warn, error.` {
		t.Fatalf("problems = %q", problems)
	}
}

func TestValidateImportRule(t *testing.T) {
	value, _ := parseOrderedJSON(`{"id":"no-lodash","kind":"forbid-static-import","module":"lodash","message":"Use native."}`)
	importRule, err := validateImportRule(value, "team", "pack rules[0]")
	if err != nil {
		t.Fatal(err)
	}
	if importRule.RuleID != "project-team--no-lodash" || importRule.Level != "warn" {
		t.Fatalf("rule = %+v", importRule)
	}
	padded, _ := parseOrderedJSON(`{"id":"a","kind":"forbid-static-import","module":" lodash","message":"m"}`)
	if _, err := validateImportRule(padded, "team", "pack rules[1]"); err == nil || err.Error() != "pack rules[1] needs a literal module specifier and a single-line message." {
		t.Fatalf("err = %v", err)
	}
}

func TestExistingRootFilesNotesEachMissingFileOnce(t *testing.T) {
	noted := jskit.NewSet[string]()
	exists := func(filename string) bool { return filename == "a.ts" }
	got := ExistingRootFiles("tsconfig.json", []string{"a.ts", "b.ts", "b.ts"}, exists, noted)
	if !reflect.DeepEqual(got, []string{"a.ts"}) || noted.Len() != 1 {
		t.Fatalf("got %v, noted %v", got, noted.Values())
	}
}

func TestNodePathHelpers(t *testing.T) {
	if got := nodeResolve("C:/project/sub", "../x/./y"); got != "C:/project/x/y" {
		t.Fatalf("resolve = %q", got)
	}
	if got := nodeResolve("/a", "/b", "c"); got != "/b/c" {
		t.Fatalf("resolve = %q", got)
	}
	if nodeExtname("loadwise.config.JSONC") != ".JSONC" || nodeExtname(".jsonc") != "" {
		t.Fatal("extname")
	}
}

func TestLoadwiseConfigOfKeepsOptionOrderAndShowUnproven(t *testing.T) {
	value, _ := parseOrderedJSON(`{"rules":{"large-class":{"level":"warn","options":{"maxLines":3,"maxMethods":2}},"x":"off"},"showUnprovenRules":false,"ignore":["a",{"include":"b"}]}`)
	config, shown := loadwiseConfigOf(asRecord(value))
	if shown == nil || *shown {
		t.Fatal("showUnprovenRules false must stay set")
	}
	setting, _ := config.Rules.Get("large-class")
	if !setting.HasObject || !reflect.DeepEqual(setting.Options.Keys(), []string{"maxLines", "maxMethods"}) {
		t.Fatalf("setting = %+v", setting)
	}
	if len(config.Ignore) != 2 || !config.Ignore[1].IsInclude || config.Ignore[1].Include != "b" {
		t.Fatalf("ignore = %+v", config.Ignore)
	}
	_ = rule.Undefined
}

func TestParseOrderedJSONRejectsStrayClosers(t *testing.T) {
	for _, text := range []string{`{}]`, `{}}`, `1 2`, `[1],`} {
		if _, err := parseOrderedJSON(text); err == nil {
			t.Errorf("%q must be a syntax error", text)
		}
	}
	if _, err := parseOrderedJSON("{} \n\t"); err != nil {
		t.Errorf("trailing whitespace is allowed: %v", err)
	}
}

func TestDecodeUTF8LossyReplacesEachInvalidSubpart(t *testing.T) {
	cases := map[string]string{
		"ok\u00e9":         "ok\u00e9",
		"\xff\xff":         "\uFFFD\uFFFD",
		"a\xe2\x82":        "a\uFFFD",
		"a\xe2\x82b":       "a\uFFFDb",
		"\xc0\x80":         "\uFFFD\uFFFD",
		"\xed\xa0\x80":     "\uFFFD\uFFFD\uFFFD",
		"\xf0\x9f\x98":     "\uFFFD",
		"\xe0\x9f\x80":     "\uFFFD\uFFFD\uFFFD",
		"x\x80y":           "x\uFFFDy",
		"\xf4\x90\x80\x80": "\uFFFD\uFFFD\uFFFD\uFFFD",
	}
	for input, want := range cases {
		if got := decodeUTF8Lossy(input); got != want {
			t.Errorf("decodeUTF8Lossy(%q) = %q, want %q", input, got, want)
		}
	}
}
