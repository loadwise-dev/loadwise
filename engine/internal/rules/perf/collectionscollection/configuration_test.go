package collectionscollection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func configurationSource(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/config.ts", Path: "/config.ts"}, source, core.ScriptKindTS)
}

func TestSmallDefault(t *testing.T) {
	for _, test := range []struct {
		properties string
		want       bool
	}{
		{"keys:[0,1,2,3,4,5,6,7]", true},
		{"keys:[0,1,2,3,4,5,6,7,8]", false},
		{"keys:[...other]", false},
		{"keys:[], ...other", false},
		{"keys:[], keys:[...other]", true},
		{"keys:[...other], keys:[]", false},
		{"Keys:[]", false},
		{"'keys':[]", false},
	} {
		file := configurationSource("class Editor {get defaultOptions(){return {" + test.properties + "}} bind(){return this.options.keys}}")
		method := tsx.Statements(file.AsNode())[0].Members()[1]
		input := tsx.Statements(method.Body())[0].Expression()
		if got := smallDefault(input, nil); got != test.want {
			t.Errorf("smallDefault(%q) = %v, want %v", test.properties, got, test.want)
		}
	}
}

func TestConfigurationNames(t *testing.T) {
	for _, test := range []struct {
		text              string
		shortcut, plugins bool
	}{
		{"Shift+Ctrl-Mod+Meta-", true, false},
		{"cMd-aLT+", true, false},
		{"Ctrl", false, false},
		{" Ctrl+", false, false},
		{"Shift+F1", false, false},
		{"Super+", false, false},
		{"editorPLUGINS", false, true},
		{"plugins", false, true},
		{"pluginsNext", false, false},
	} {
		if shortcutModifiers.Test(test.text) != test.shortcut || pluginGetterName.Test(test.text) != test.plugins {
			t.Errorf("unexpected shortcut or plugin classification for %q", test.text)
		}
	}
}

func TestTableLimitsAndStringEnum(t *testing.T) {
	table := func(count int, extra string) *ast.Node {
		var source strings.Builder
		source.WriteString("({")
		for index := range count {
			fmt.Fprintf(&source, "key%d:'key%d',", index, index)
		}
		source.WriteString(extra + "})")
		return tsx.SkipParentheses(tsx.Statements(configurationSource(source.String()).AsNode())[0].Expression())
	}
	if literal := table(19, "other:7"); !smallTable(literal, literal) {
		t.Error("an ordinary table may have twenty properties")
	}
	for _, test := range []struct {
		count int
		extra string
		want  bool
	}{
		{63, "é:'é'", true},
		{64, "", true},
		{65, "", false},
		{20, "Key:'key'", false},
		{20, "'key':'key'", false},
		{20, "...other", false},
	} {
		if got := finiteStringEnum(table(test.count, test.extra)); got != test.want {
			t.Errorf("finiteStringEnum(%d,%q) = %v, want %v", test.count, test.extra, got, test.want)
		}
	}
}

func TestSingleLiteralEntry(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"[]", true},
		{"[item]", true},
		{"[...items]", false},
		{"[item,item]", false},
		{"([item])", false},
	} {
		expression := tsx.Statements(configurationSource(test.source).AsNode())[0].Expression()
		if got := singleLiteralEntry(expression); got != test.want {
			t.Errorf("singleLiteralEntry(%q) = %v, want %v", test.source, got, test.want)
		}
	}
}
