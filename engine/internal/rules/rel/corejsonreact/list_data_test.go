package corejsonreact

import (
	"slices"
	"testing"
)

func TestListKeysForArraysReadByIndex(t *testing.T) {
	const items = `const arrows = values.map(value => <b>{value}</b>);`
	for _, example := range []struct {
		uses       string
		contextual bool
	}{
		{"<Card arrow={arrows[0]}>{arrows[1]}</Card>", true},
		{"<p>{arrows.length}{arrows[0]}</p>", true},
		{"<>{arrows}</>", false},
		{"<>{arrows[0]}{arrows}</>", false},
		{"<>{values.map((value, i) => arrows[i])}</>", false},
		{"<>{[arrows[0], arrows[1]]}</>", false},
		{"<p {...arrows[0]} />", false},
		{"<Card all={arrows} />", false},
	} {
		source := "export function Demo(values: any) {\n" + items + "\nreturn " + example.uses + ";\n}"
		if matches := listKeyContextFlags(t, source, ""); !slices.Equal(matches, []bool{example.contextual}) {
			t.Errorf("for %s got contextual flags %v, want [%v]", example.uses, matches, example.contextual)
		}
	}
	exported := "declare const values: any;\nexport const arrows = values.map(value => <b>{value}</b>);\nexport const View = () => <p>{arrows[0]}</p>;"
	if matches := listKeyContextFlags(t, exported, ""); !slices.Equal(matches, []bool{false}) {
		t.Errorf("an exported array can be rendered elsewhere, got %v", matches)
	}
}

func TestListKeysForAutosuggestSectionData(t *testing.T) {
	const getter = "const getItems = (section: any) => section.items.map((item: any) => <b>{item}</b>);\n"
	for _, example := range []struct {
		module, render string
		contextual     bool
	}{
		{"react-autosuggest", "<Autosuggest getSectionSuggestions={getItems} />", true},
		{"react-autosuggest", "<Autosuggest getSectionSuggestions={(section) => getItems(section)} />", true},
		{"react-autosuggest", "<Autosuggest getSectionSuggestions={(section) => wrap(getItems(section))} />", false},
		{"./list", "<Autosuggest getSectionSuggestions={getItems} />", false},
		{"react-autosuggest", "<Autosuggest getItems={getItems} />", false},
		{"react-autosuggest", "<Autosuggest getSectionSuggestions={getItems} />;\nexport { getItems }", false},
		{"react-autosuggest", "<><Autosuggest getSectionSuggestions={getItems} />{getItems({})}</>", false},
	} {
		source := "import Autosuggest from '" + example.module + "';\nexport function Demo() {\n" + getter + "return " + example.render + ";\n}"
		if matches := listKeyContextFlags(t, source, ""); !slices.Equal(matches, []bool{example.contextual}) {
			t.Errorf("for %s from %s got contextual flags %v, want [%v]", example.render, example.module, matches, example.contextual)
		}
	}
}

func TestListKeysForExportedSuggestionGetter(t *testing.T) {
	source := "import Autosuggest from 'react-autosuggest';\nexport const getItems = (section: any) => section.items.map((item: any) => <b>{item}</b>);\nexport const Demo = () => <Autosuggest getSectionSuggestions={getItems} />;"
	if matches := listKeyContextFlags(t, source, ""); !slices.Equal(matches, []bool{false}) {
		t.Errorf("an exported getter can be rendered elsewhere, got %v", matches)
	}
}
