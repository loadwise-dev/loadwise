package secexposureunit

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Expected values follow the TypeScript functions of the same name.
func TestInsecureUriOption(test *testing.T) {
	cases := map[string]string{
		"mongodb://h/db?tls=true&tlsInsecure=true":        "tlsInsecure",
		"mongodb://h/db?sslValidate=false":                "sslValidate",
		"mongodb://h/db?TLSALLOWINVALIDHOSTNAMES=TRUE":    "tlsAllowInvalidHostnames",
		"mongodb://h/db?tlsInsecure=%74rue":               "tlsInsecure",
		"mongodb://h/db?tlsInsecure=false":                "",
		"mongodb://h/db#?tlsInsecure=true":                "",
		"mongodb://h/db?tlsInsecure":                      "",
		"mongodb://h/db?tlsInsecure=\u0000":               "",
		"mongodb://h/db?tlsInsecure=%E0%A4%A":             "",
		"mongodb://h/db?a=b&sslvalidate=false":            "sslValidate",
		"mongodb://h/db":                                  "",
		"mongodb://h/db?tlsAllowInvalidCertificates=true": "tlsAllowInvalidCertificates",
	}
	for uri, want := range cases {
		if got := insecureUriOption(uri); got != want {
			test.Errorf("insecureUriOption(%q) = %q, want %q", uri, got, want)
		}
	}
}

func TestDecodeUriComponent(test *testing.T) {
	if got := decodeUriComponent("%74rue"); got != "true" {
		test.Errorf("decodeUriComponent(%%74rue) = %q", got)
	}
	if got := decodeUriComponent("%E0%A4%A"); got != "%E0%A4%A" {
		test.Errorf("a malformed escape is left as written, got %q", got)
	}
}

func TestMongoConnectionString(test *testing.T) {
	cases := map[string]bool{
		"mongodb://host": true, "MongoDB+srv://host": true, "mongodb+srv://": true,
		"mongodb:/host": false, "xmongodb://host": false, "mongo://host": false,
	}
	for text, want := range cases {
		if got := mongoConnectionString.Test(text); got != want {
			test.Errorf("mongoConnectionString.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestOriginHeaderRead(test *testing.T) {
	cases := map[string]bool{
		"req.headers.origin":               true,
		"request.headers.get('origin')":    true,
		`c.req.header("Origin")`:           true,
		"headers[ 'origin' ]":              true,
		"req.headers.origins":              false,
		"x.get('origin').trim()":           false,
		"request.headers.get('referer')":   false,
		"event.node.req.headers['ORIGIN']": true,
	}
	for text, want := range cases {
		if got := originHeaderRead.Test(text); got != want {
			test.Errorf("originHeaderRead.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestMediaTypeToken(test *testing.T) {
	cases := map[string]bool{
		"text/html": true, "application/vnd.api+json": true, "a`b/c|d": true,
		"text": false, "a b/c": false, "text/html/x": false, "/html": false, "": false,
	}
	for text, want := range cases {
		if got := mediaTypeToken.Test(text); got != want {
			test.Errorf("mediaTypeToken.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestHonoRoutePathStart(test *testing.T) {
	for text, want := range map[string]bool{"/x": true, "*": true, "x": false, "": false} {
		if got := honoRoutePathStart.Test(text); got != want {
			test.Errorf("honoRoutePathStart.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestCombineContentTypes(test *testing.T) {
	cases := []struct {
		values []mediaType
		want   mediaType
	}{
		{nil, ""},
		{[]mediaType{mediaTypeHtml}, mediaTypeHtml},
		{[]mediaType{mediaTypeOther}, mediaTypeOther},
		{[]mediaType{mediaTypeOther, mediaTypeOther}, mediaTypeOther},
		{[]mediaType{mediaTypeOther, mediaTypeHtml}, mediaTypeAmbiguous},
		{[]mediaType{mediaTypeOther, ""}, mediaTypeAmbiguous},
		{[]mediaType{"", mediaTypeOther}, mediaTypeAmbiguous},
	}
	for _, testCase := range cases {
		if got := combineContentTypes(testCase.values); got != testCase.want {
			test.Errorf("combineContentTypes(%q) = %q, want %q", testCase.values, got, testCase.want)
		}
	}
}

func TestModuleKey(test *testing.T) {
	want := moduleKey("/project/src/urls")
	for _, fileName := range []string{"/project/src/urls.ts", "/project/src/urls/index.ts", "/project/src/urls.d.ts", "/project/src/urls/index.mjs", "/project/src/./urls.tsx"} {
		if got := moduleKey(fileName); got != want {
			test.Errorf("moduleKey(%q) = %q, want %q", fileName, got, want)
		}
	}
	if moduleKey("/project/src/urls2.ts") == want {
		test.Errorf("a different module must not share the key")
	}
}

func TestLabelOf(test *testing.T) {
	if got := labelOf("sanitizers", 0, "./src/clean", "clean", ""); got != "security.models.sanitizers[0] (./src/clean#clean)" {
		test.Errorf("label = %q", got)
	}
	if got := labelOf("rateLimiters", 12, "pkg", "Limiter", "check"); got != "security.models.rateLimiters[12] (pkg#Limiter.check)" {
		test.Errorf("label with method = %q", got)
	}
}

func TestDeclaredModelsOf(test *testing.T) {
	policy := &rule.Policy{Data: map[string]json.RawMessage{
		"security": json.RawMessage(`{"models":{"sanitizers":[{"module":"./a","export":"clean","kinds":["sql","html"]}],` +
			`"validators":[{"module":"pkg","export":"V","method":"ok","kinds":["url"],"argument":1,"safeWhen":"returns"},` +
			`{"module":"pkg","export":"W","kinds":["url"],"safeWhen":false},{"module":"pkg","export":"X","kinds":[]}],` +
			`"authChecks":[{"module":"./auth","export":"default"}]}}`),
	}}
	declared, raw := declaredModelsOf(policy)
	if declared == nil || raw == "" {
		test.Fatalf("models not decoded")
	}
	if len(declared.Sanitizers) != 1 || declared.Sanitizers[0].Export != "clean" ||
		!slices.Equal(declared.Sanitizers[0].Kinds, []model.SinkKind{"sql", "html"}) {
		test.Errorf("sanitizers = %+v", declared.Sanitizers)
	}
	validators := declared.Validators
	if len(validators) != 3 || validators[0].Method != "ok" || validators[0].Argument == nil || *validators[0].Argument != 1 ||
		validators[0].SafeWhen == nil || !validators[0].SafeWhen.Returns || validators[0].SafeWhen.Boolean {
		test.Errorf("validator with `returns` = %+v", validators)
	}
	if validators[1].SafeWhen == nil || validators[1].SafeWhen.Returns || validators[1].SafeWhen.Boolean || validators[1].Argument != nil {
		test.Errorf("validator with safeWhen false = %+v", validators[1])
	}
	if validators[2].SafeWhen != nil {
		test.Errorf("a validator without safeWhen keeps it nil = %+v", validators[2])
	}
	if len(declared.AuthChecks) != 1 || declared.RateLimiters != nil {
		test.Errorf("targets = %+v / %+v", declared.AuthChecks, declared.RateLimiters)
	}
	if none, _ := declaredModelsOf(&rule.Policy{Data: map[string]json.RawMessage{"security": json.RawMessage(`{}`)}}); none != nil {
		test.Errorf("a policy without models declares none")
	}
	if none, _ := declaredModelsOf(nil); none != nil {
		test.Errorf("no policy declares none")
	}
}

func TestModelUsageMergeAndFlush(test *testing.T) {
	FlushModelWarnings(func(string) {})
	AddModelUsage(ModelUsage{{Root: "/p", Declarations: []ModelUsageDeclaration{
		{ConfigPath: "security.models.sanitizers[0]", State: DeclarationState{Label: "a", Resolved: true, Used: false, CompleteScan: false}},
		{ConfigPath: "security.models.sanitizers[1]", State: DeclarationState{Label: "b", Resolved: false}},
	}}})
	AddModelUsage(ModelUsage{{Root: "/p", Declarations: []ModelUsageDeclaration{
		{ConfigPath: "security.models.sanitizers[0]", State: DeclarationState{Label: "other", Resolved: false, Used: false, CompleteScan: true}},
	}}, {Root: "/q", Declarations: []ModelUsageDeclaration{
		{ConfigPath: "security.models.validators[0]", State: DeclarationState{Label: "c", Resolved: true, Used: true, CompleteScan: true}},
	}}})
	taken := TakeModelUsage()
	if len(taken) != 2 || taken[0].Root != "/p" || taken[1].Root != "/q" || len(taken[0].Declarations) != 2 {
		test.Fatalf("taken = %+v", taken)
	}
	first := taken[0].Declarations[0].State
	if first.Label != "a" || !first.Resolved || first.Used || !first.CompleteScan {
		test.Errorf("merged state = %+v", first)
	}
	if again := TakeModelUsage(); len(again) != 0 {
		test.Errorf("Take forgets what it returned, got %+v", again)
	}
	AddModelUsage(taken)
	var lines []string
	FlushModelWarnings(func(line string) { lines = append(lines, line) })
	want := []string{
		"a matched nothing in this scan; check the module path and export name.",
		"b matched nothing in this scan; check the module path and export name.",
	}
	if !slices.Equal(lines, want) {
		test.Errorf("warnings = %q, want %q", lines, want)
	}
	lines = nil
	FlushModelWarnings(func(line string) { lines = append(lines, line) })
	if len(lines) != 0 {
		test.Errorf("Flush forgets what it recorded, got %q", lines)
	}
}

func TestTakeModelUsageJSONIsTheOutcomeShape(test *testing.T) {
	FlushModelWarnings(func(string) {})
	AddModelUsage(ModelUsage{{Root: "/p", Declarations: []ModelUsageDeclaration{
		{ConfigPath: "security.models.sanitizers[0]", State: DeclarationState{Label: "a", Resolved: true, CompleteScan: true}},
	}}})
	entries := TakeModelUsageJSON()
	want := `["/p",[["security.models.sanitizers[0]",{"label":"a","resolved":true,"used":false,"completeScan":true}]]]`
	if len(entries) != 1 || string(entries[0]) != want {
		test.Fatalf("entries = %s, want [%s]", entries, want)
	}
	if again := TakeModelUsageJSON(); len(again) != 0 {
		test.Errorf("TakeModelUsageJSON forgets what it returned, got %s", again)
	}
}
