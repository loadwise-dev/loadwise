package sitefix

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

type loadedFiles map[string]string

func (files loadedFiles) Load(name string) *File {
	text, ok := files[name]
	if !ok {
		return nil
	}
	return NewFile(name, "/"+name, text, nil)
}

func TestFailingBuildersWarnOncePerRuleWithoutTheirDetail(t *testing.T) {
	findingOf := func(ruleID string) *jsv.Object { return jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}) }
	registry := Registry{"declines": func(Input) *Result { return nil }}
	findings := []*jsv.Object{findingOf("declines")}
	for _, ruleID := range []string{"a", "a", "b", "c", "d", "e", "f", "g"} {
		registry[ruleID] = func(Input) *Result { panic("private detail") }
		findings = append(findings, findingOf(ruleID))
	}
	want := "Could not build an automatic fix for a.\nCould not build an automatic fix for b.\n" +
		"Could not build an automatic fix for c.\nCould not build an automatic fix for d.\n" +
		"Could not build an automatic fix for e.\nAutomatic fix builders failed for 2 more rules.\n"
	if stderr := AttachSource(findings, loadedFiles{}, registry, Options{}); stderr != want {
		t.Errorf("stderr %q", stderr)
	}
}

func TestCreatedFileFixNeedsANewOrIdenticalFileThatParses(t *testing.T) {
	existing := loadedFiles{"a.sql": "DROP INDEX a;\n"}
	for _, test := range []struct {
		name, file, text string
		offered          bool
	}{
		{"new file", "b.sql", "DROP INDEX a;\n", true},
		{"other content already there", "a.sql", "DROP INDEX b;\n", false},
		{"identical file already there", "a.sql", "DROP INDEX a;\n", true},
		{"script that does not parse", "b.ts", "export const = ;\n", false},
	} {
		if _, offered := createdFileChange(Target{File: test.file, Create: true, Text: test.text}, existing); offered != test.offered {
			t.Errorf("%s: offered %v", test.name, offered)
		}
	}
}
