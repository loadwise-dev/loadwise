package collectionscollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestMetadataPatterns(t *testing.T) {
	for _, test := range []struct {
		input   string
		matches func(string) bool
		want    bool
	}{
		{" › ", breadcrumbSeparator.Test, true},
		{"\ufeff»\u00a0", breadcrumbSeparator.Test, true},
		{"\t>\n", breadcrumbSeparator.Test, true},
		{"› ", breadcrumbSeparator.Test, false},
		{" / ", breadcrumbSeparator.Test, false},
		{".mjsx", sourceExtension.Test, true},
		{".cts", sourceExtension.Test, true},
		{".tsx", sourceExtension.Test, true},
		{".d.ts", sourceExtension.Test, false},
		{".TS", sourceExtension.Test, false},
		{"xjs", sourceExtension.Test, false},
		{"DBColumnMetadata", schemaMetadata.Test, true},
		{"FieldMetadata", schemaMetadata.Test, true},
		{"FieldMetadataType", schemaMetadata.Test, false},
		{"Columnmetadata", schemaMetadata.Test, false},
	} {
		if got := test.matches(test.input); got != test.want {
			t.Errorf("match(%q) = %t, want %t", test.input, got, test.want)
		}
	}
}

func TestMetadataProjectionShape(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/metadata.ts", Path: "/metadata.ts"}, `
  field;
  ({...acc, [field.name]: value});
  ({...acc, [other.name]: value});
  ({...acc, [field.title]: value});
  return [...acc, field.name];
  return [field.name, ...acc];
  return [...acc, field.name, field.type];
 `, core.ScriptKindTS)
	statements := file.Statements.Nodes
	field := statements[0].Expression()
	for index, expected := range []bool{true, false, false} {
		object := ast.SkipOuterExpressions(statements[index+1].Expression(), ast.OEKAll)
		if projectsName(object, field) != expected {
			t.Errorf("unexpected field projection at index %d", index)
		}
	}
	appended := appendedValue(statements[4])
	if appended == nil || !fieldProperty(appended, field, "name") || fieldProperty(appended, field, "type") {
		t.Error("expected exactly the field.name append")
	}
	if appendedValue(statements[5]) != nil || appendedValue(statements[6]) != nil {
		t.Error("accepted reversed or extra elements")
	}
}
