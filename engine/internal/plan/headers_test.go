package plan

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestHeaderLanguages(t *testing.T) {
	headers := map[string]string{
		"interface.h": "#pragma once\n@interface Handler : NSObject\n@end\n",
		"import.h":    "  #import <React/RCTViewManager.h>\n",
		"nonnull.h":   "NS_ASSUME_NONNULL_BEGIN\nvoid run(void);\n",
		"forward.h":   "@class Handler;\n",
		"mixed.h":     "#import <a.h>\nclass Box {\n};\n",

		"class.h":     "#pragma once\nclass API Box final : public Base {\n};\n",
		"namespace.h": "namespace app\n{\n}\n",
		"template.h":  "template <typename T>\nT twice(T value);\n",
		"access.h":    "struct S {\r\n  public:\r\n    int a;\r\n};\r\n",
		"standard.h":  "void print(const std::string &text);\n",

		"plain.h":     "#include <stdio.h>\nvoid run(void);\n",
		"guarded.h":   "#ifdef __cplusplus\nextern \"C\" {\n#endif\nvoid run(void);\n#ifdef __cplusplus\n}\n#endif\n",
		"names.h":     "struct S { int class; int template; };\nint namespace = 1;\nstruct namespace *next;\n",
		"commented.h": "// @interface Handler\n/*\n#import <a.h>\nclass Box {\n};\n*/\nvoid run(void);\n",
		"quoted.h":    "static const char *kind = \"@interface std::string\";\n",
		"other.hpp":   "class Box {};\n",
	}
	root := t.TempDir()
	for name, source := range headers {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{
		"interface.h": unreadHeader, "import.h": unreadHeader, "nonnull.h": unreadHeader, "forward.h": unreadHeader,
		"mixed.h": unreadHeader, "class.h": cPlusPlusHeader, "namespace.h": cPlusPlusHeader,
		"template.h": cPlusPlusHeader, "access.h": cPlusPlusHeader, "standard.h": cPlusPlusHeader,
	}
	if got := headerLanguages(root, slices.Collect(maps.Keys(headers))); !maps.Equal(got, want) {
		t.Errorf("languages = %v, want %v", got, want)
	}
}
