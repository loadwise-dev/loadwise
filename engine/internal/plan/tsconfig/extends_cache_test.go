package tsconfig

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

type countingConfigHost struct {
	mapHost
	test  *testing.T
	reads map[string]int
}

func TestCircularBasesKeepBothResolutionPaths(t *testing.T) {
	host := mapHost{files: map[string]string{
		"/project/tsconfig.json": `{"extends":["./a","./b"]}`,
		"/project/a.json":        `{"extends":"./b"}`,
		"/project/b.json":        `{"extends":"./a"}`,
		"/project/main.ts":       "",
	}}
	parsed, err := Parse("/project/tsconfig.json", host)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Errors) != 2 || !strings.HasSuffix(parsed.Errors[0].Text, "/project/a.json") || !strings.HasSuffix(parsed.Errors[1].Text, "/project/b.json") {
		t.Fatalf("expected diagnostics for both cycles, got %v", parsed.Errors)
	}
}

func (host countingConfigHost) ReadFile(path string) (string, bool) {
	host.reads[path]++
	if host.reads[path] > 1 {
		host.test.Fatalf("repeated read of %s", path)
	}
	return host.mapHost.ReadFile(path)
}

func TestSharedBaseParsedOncePerProject(t *testing.T) {
	files := map[string]string{
		"/project/tsconfig.json": `{"extends":"./0.json"}`,
		"/project/src/main.ts":   "",
	}
	const depth = 24
	for i := 0; i < depth; i++ {
		files[fmt.Sprintf("/project/%d.json", i)] = fmt.Sprintf(`{"extends":["./%[1]d.json","./%[1]d.json"]}`, i+1)
	}
	for _, strict := range []bool{true, false} {
		files[fmt.Sprintf("/project/%d.json", depth)] = fmt.Sprintf(`{"include":["src"],"compilerOptions":{"strict":%t,"unknownSetting":true}}`, strict)
		host := countingConfigHost{mapHost{files: files}, t, map[string]int{}}
		parsed, err := Parse("/project/tsconfig.json", host)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := parsed.Options.Get("strict"); got != strict || !slices.Equal(parsed.FileNames, []string{"/project/src/main.ts"}) || len(parsed.Ignored) != 1 {
			t.Fatalf("strict=%v files=%v ignored=%v", got, parsed.FileNames, parsed.Ignored)
		}
	}
}
