package ormcartesian2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestJoinedRelationExpression(t *testing.T) {
	for _, test := range []struct {
		text          string
		order         []string
		hasCollection bool
		multiplies    bool
	}{
		{"[pets(onlyDogs) AS dogs, children.[pets, movies], children.pets]", []string{"pets", "children", "pets", "movies"}, true, true},
		{"children.pets.movies", []string{"children", "pets", "movies"}, true, false},
		{"[owner.pets, manager.movies]", []string{"owner", "pets", "manager", "movies"}, true, true},
		{"[pets,\u00a0children.movies]", []string{"pets", "children", "movies"}, true, true},
		{"owner.[pets, movies]", []string{"owner", "pets", "movies"}, true, true},
		{"[$unknown.pets,manager]", []string{"$unknown", "manager"}, false, false},
		{"[pets,pets]", []string{"pets"}, true, false},
	} {
		tree := parseRelationExpression(test.text)
		if tree == nil {
			t.Errorf("rejected %q", test.text)
			continue
		}
		var order []string
		lookup := func(_ *ast.Symbol, name string) *cartesianJoinedGraphsRelation {
			order = append(order, name)
			if name == "$unknown" {
				return nil
			}
			return &cartesianJoinedGraphsRelation{isCollection: name == "pets" || name == "children" || name == "movies"}
		}
		hasCollection, multiplies := joinsSiblingCollections(nil, tree, lookup)
		if !slices.Equal(order, test.order) || hasCollection != test.hasCollection || multiplies != test.multiplies {
			t.Errorf("%q: visited %v, collection=%v, multiplies=%v", test.text, order, hasCollection, multiplies)
		}
	}
}

func TestJoinedRelationParsingLimits(t *testing.T) {
	limitPath := strings.Repeat("a.", maxRelationDepth-1) + "a"
	limitText := "pets(" + strings.Repeat("😀", (maxObjectionRelationTextLength-6)/2) + ")"
	for _, text := range []string{limitPath, limitText, "a.[$b, _c]", "a\u00a0as\u00a0b"} {
		if parseRelationExpression(text) == nil {
			t.Errorf("rejected valid input of %d bytes", len(text))
		}
	}
	for _, text := range []string{"", " ", "[pets,]", "[,pets]", "pets]", "[pets", "pets..foo", "pets.^", "pets#x", "pets as", "[]", "pets.[prototype]", "constructor", "pets.__proto__", "__lookupGetter__", "toLocaleString", "a." + limitPath, limitText + " "} {
		if parseRelationExpression(text) != nil {
			t.Errorf("accepted invalid input of %d bytes starting %q", len(text), text[:min(len(text), 24)])
		}
	}
}

func TestJoinedRelationObjects(t *testing.T) {
	for _, test := range []struct {
		source      string
		objectOK    bool
		unsupported bool
	}{
		{"{pets:true, owner: {movies:true}}", true, false},
		{"{pets:false}", false, false},
		{"{owner:{constructor:true}}", false, true},
		{"{...options}", false, true},
		{"['pets','owner.movies']", false, false},
		{"['owner.__proto__.pets']", false, true},
		{"[unknown]", false, true},
		{"['" + strings.Repeat("a.", maxRelationDepth-1) + "a']", false, false},
		{"{owner:['" + strings.Repeat("a.", maxRelationDepth-1) + "a']}", false, true},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/graph.ts", Path: "/graph.ts"}, "("+test.source+");", core.ScriptKindTS)
		value := includesOuter(file.Statements.Nodes[0].Expression())
		if (objectRelationTree(value, 0) != nil) != test.objectOK || unsupportedPopulatePath(value, stringLiteralValue, 0) != test.unsupported {
			t.Errorf("incorrect object or populate validation for %s", test.source)
		}
	}
}

func TestJoinedRelationMappings(t *testing.T) {
	for _, test := range []struct {
		member string
		valid  bool
	}{
		{"relationMappings = {}", false},
		{"static relationMappings = () => ({pets: true})", true},
		{"static get relationMappings() { function nested() {return 1}; return {}; }", true},
		{"static get relationMappings() { if (flag) return other; return {}; }", false},
		{"static get relationMappings() { return {}; log(); }", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/model.ts", Path: "/model.ts"}, "class Model { "+test.member+" }", core.ScriptKindTS)
		if (relationMappings(file.Statements.Nodes[0]) != nil) != test.valid {
			t.Errorf("incorrect mapping for %s", test.member)
		}
	}
}
