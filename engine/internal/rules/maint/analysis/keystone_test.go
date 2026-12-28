package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestKeystoneEsbuildPrologue(t *testing.T) {
	const bundle = `"use strict";
var __create = Object.create;
var __defProp = Object.defineProperty;
var __getOwnPropNames = Object.getOwnPropertyNames;
var __esm = (fn, res) => function __init() {};
var __toCommonJS = (mod) => __copyProps({}, mod);
module.exports = __toCommonJS(config_exports);`
	for text, want := range map[string]bool{
		bundle:                                   true,
		strings.ReplaceAll(bundle, "\n", "\r\n"): true,
		strings.Replace(bundle, `"use strict";`, "", 1):                    false,
		strings.Replace(bundle, "var __create = Object.create;", "", 1):    false,
		bundle[strings.Index(bundle, "var __defProp"):]:                    true,
		`"use strict"; var __create = Object.create; module.exports = {};`: false,
		strings.Replace(bundle, "__getOwnPropNames", "ownNames", 1):        false,
		strings.Replace(bundle, "__esm", "init", 1):                        false,
		"customize();\n" + bundle:                                          false,
	} {
		size := rule.NewFinding(".keystone/config.js", 1, 1, "large-module", "")
		other := rule.NewFinding(".keystone/config.js", 1, 1, "unused-import", "")
		ContextualizeEmittedStyle(parseSource(text), []*rule.Finding{size, other})
		if (size.String("contextualReason") != "") != want || other.String("contextualReason") != "" {
			t.Errorf("expected contextual size=%v only for %.80q", want, text)
		}
	}
}
