package plan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestObjectiveCHeadersAreLeftOut(t *testing.T) {
	headers := map[string]string{
		"interface.h":   "#pragma once\n@interface Handler : NSObject\n@end\n",
		"import.h":      "  #import <React/RCTViewManager.h>\n",
		"nonnull.h":     "NS_ASSUME_NONNULL_BEGIN\nvoid run(void);\n",
		"forward.h":     "@class Handler;\n",
		"plain.h":       "#include <stdio.h>\nvoid run(void);\n",
		"commented.h":   "// @interface Handler\n/*\n#import <a.h>\n*/\nvoid run(void);\n",
		"quoted.h":      "static const char *kind = \"@interface\";\n",
		"interface.hpp": "@interface Handler\n",
	}
	root := t.TempDir()
	inventory := []string{}
	for name, source := range headers {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		inventory = append(inventory, name)
	}
	slices.Sort(inventory)
	kept := withoutObjectiveCHeaders(root, inventory)
	if want := []string{"commented.h", "interface.hpp", "plain.h", "quoted.h"}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
}
