package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestProjectRootsUseReportPathFlavor(t *testing.T) {
	env := Env{
		Cwd: `C:\Users\Name\Temp\project`, Path: nodepath.Win32,
		HomeRoot: `c:\users\NAME`, TempRoot: `c:\users\name\TEMP`,
		FS: vfstest.FromMap(map[string]string{"C:/Users/Name/package.json": "{}", "C:/Users/package.json": "{}"}, false),
	}
	if !env.isTempRoot(`C:\Users\Name\Temp`) {
		t.Error("missed Windows temp directory")
	}
	for _, start := range []string{env.Cwd, `C:\Users\Name\code`} {
		if got := env.FindProjectRoot(start); got != start {
			t.Errorf("walk starting at %s reached %s", start, got)
		}
	}
	posix := Env{Cwd: "/tmp", TempRoot: "/TMP", Path: nodepath.Posix}
	if posix.isTempRoot("/tmp") {
		t.Error("POSIX path comparisons must remain case sensitive")
	}
}

func TestRelativeToBaseDoubleDotName(t *testing.T) {
	env := Env{Cwd: "/repo", Path: nodepath.Posix, Realpath: func(path string) (string, bool) {
		t.Errorf("unnecessary realpath for %q", path)
		return path, true
	}}
	if got := env.relativeToBase("/repo", "/repo/..config.ts"); got != "..config.ts" {
		t.Errorf("relative path %q", got)
	}
}

func TestMaintenanceIDsWithNullAndOmittedFiles(t *testing.T) {
	env := Env{Cwd: "/repo", Sources: memorySources{}}
	first := jsv.NewObject(jsv.Member{Key: "ruleId", Value: "example"}, jsv.Member{Key: "line", Value: 1.0})
	second := first.Clone()
	second.Set("file", nil)
	env.AssignMaintIDs([]*jsv.Object{first, second}, env.Cwd, nil)
	base := HashParts("example", "", "")
	if first.Str("id") != base || second.Str("id") != base+"-2" {
		t.Fatalf("unexpected ids %s, %s", first.Str("id"), second.Str("id"))
	}
}

func TestSettingsFileMatchesPreservePrecedence(t *testing.T) {
	outer, err := jsv.Parse(`{"rules":{"example":"off"},"overrides":[{"files":["a.ts"],"rules":{"example":"error"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := jsv.Parse(`{"rules":{"example":"warn"},"ignore":["ignored.ts"],"overrides":[{"files":["a.ts"],"rules":{"example":"off"}},{"files":["a.ts"],"rules":{"example":"error"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	settings := NewSettings(&Env{Cwd: "/repo"}, SettingsInput{Chain: []ConfigLayer{
		{Directory: "/repo", Config: outer.(*jsv.Object)},
		{Directory: "/repo", Config: inner.(*jsv.Object)},
	}, CLIIgnore: []string{"cli-disabled"}})
	var findings []*jsv.Object
	for _, file := range []string{"a.ts", "ignored.ts", "b.ts", "a.ts", ""} {
		findings = append(findings, jsv.NewObject(jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "ruleId", Value: "example"}))
	}
	findings = append(findings, jsv.NewObject(jsv.Member{Key: "ruleId", Value: "cli-disabled"}))
	got := settings.Apply(findings, "/repo")
	want := []string{"error", "warn", "error", "warn"}
	if len(got) != len(want) {
		t.Fatalf("got %d findings", len(got))
	}
	for index, level := range want {
		if got[index].Str("level") != level {
			t.Errorf("finding %d: got %s, want %s", index, got[index].Str("level"), level)
		}
	}
}

func TestSettingsApplyReusesFileMatches(t *testing.T) {
	calls := 0
	env := Env{Cwd: "/repo", Realpath: func(path string) (string, bool) {
		calls++
		if path == "/alias" {
			return "/repo", true
		}
		return path, true
	}}
	config, err := jsv.Parse(`{"ignore":["other.ts"],"overrides":[{"files":["a.ts"],"rules":{"example":"warn"}},{"files":["a.ts"],"rules":{"other":"off"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	settings := NewSettings(&env, SettingsInput{Chain: []ConfigLayer{{Directory: "/repo", Config: config.(*jsv.Object)}}})
	var findings []*jsv.Object
	for _, rule := range []string{"example", "other", "example"} {
		findings = append(findings, jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "ruleId", Value: rule}))
	}
	got := settings.Apply(findings, "/alias")
	if len(got) != 2 || got[0].Str("level") != "warn" || got[1].Str("level") != "warn" || calls != 2 {
		t.Fatalf("got %d findings and %d realpath calls, want two warnings and two calls", len(got), calls)
	}
}
