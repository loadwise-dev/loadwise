package authorship

import "testing"

func TestRound75EmscriptenModularized(t *testing.T) {
	const modularizedEncoder = `var MeshEncoderModule = function (MeshEncoderModule) {
	MeshEncoderModule = MeshEncoderModule || {};
	var Module = typeof MeshEncoderModule !== 'undefined' ? MeshEncoderModule : {};
	Module['arguments'] = [];
	Module['thisProgram'] = './this.program';
	var ENVIRONMENT_IS_WEB = typeof window === 'object';
	var ENVIRONMENT_IS_NODE = typeof process === 'object';
	return Module;
};`
	const modularizedDecoder = `var MeshDecoderModule = (() => {
	return function (MeshDecoderModule = {}) {
		var Module = typeof MeshDecoderModule != 'undefined' ? MeshDecoderModule : {};
		var ENVIRONMENT_IS_WEB = typeof window == 'object';
		var ENVIRONMENT_IS_NODE = typeof process == 'object';
		var thisProgram = './this.program';
		return Module;
	};
})();`
	const handWrittenModuleInit = `var Module = typeof MyModule !== 'undefined' ? MyModule : {};
export function run() {
	return Module.value || 1;
}`
	const mismatchedNames = `var Module = typeof Foo !== 'undefined' ? Bar : {};
var ENVIRONMENT_IS_NODE = false;
var thisProgram = './this.program';`
	const commentMention = `// Compatible with Emscripten: var Module, ENVIRONMENT_IS_NODE, // EMSCRIPTEN_START_ASM
var Module = typeof MyWrapper !== 'undefined' ? MyWrapper : {};
export function run() {
	return globalThis.ENVIRONMENT_IS_NODE ? 1 : 0;
}`

	for _, test := range []struct {
		name, file, text, want string
	}{
		{"modularized Emscripten encoder", "ui/static/mesh/mesh_encoder.js", modularizedEncoder, compiledReason},
		{"modularized Emscripten decoder", "ui/static/mesh/mesh_decoder.js", modularizedDecoder, compiledReason},
		{"hand-written Module init without runtime marks", "src/app/module.js", handWrittenModuleInit, ""},
		{"mismatched typeof and ternary names", "src/app/mismatch.js", mismatchedNames, ""},
		{"hand-written wrapper mentioning Emscripten marks in comment or global", "src/app/wrapper.js", commentMention, ""},
	} {
		if got := reasonFor(t, houseProject(test.file, test.text), test.file); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestRound75SourceHashHeaders(t *testing.T) {
	const pyHash = "# schema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\nclass Entity:\n    pass\n"
	const jsHash = "// idl-source-sha256: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nexport const v = 1;\n"
	const proseHash = "# expected source sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\nclass Entity:\n    pass\n"
	const shortHash = "# schema2py-source-sha256: deadbeef\nclass Entity:\n    pass\n"
	const bodyHash = "class Entity:\n    # schema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\n    pass\n"
	const continued = "# schema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\n# Originally generated and then manually edited.\nclass Entity:\n    pass\n"
	const shebangHash = "#!/usr/bin/env python3\n# schema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\nclass Entity:\n    pass\n"
	const docstringExample = "\"\"\"Parser for schema headers.\n\nExample:\nschema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\n\"\"\"\nclass Parser:\n    pass\n"
	const commentExample = "# Example header:\n# schema2py-source-sha256: ff0bdfba03c89e689fea6fbbc337c330cc61a4188e1674ac73465691aa7c7afc\nclass Parser:\n    pass\n"

	for _, test := range []struct {
		name, file, text, want string
	}{
		{"python tool source sha256 header", "pkg/entities.py", pyHash, sourceHashReason},
		{"js tool source sha256 header", "pkg/entities.js", jsHash, sourceHashReason},
		{"shebang followed by source sha256 header", "pkg/entities.py", shebangHash, sourceHashReason},
		{"prose comment mentioning sha256", "pkg/entities.py", proseHash, ""},
		{"short non-digest value", "pkg/entities.py", shortHash, ""},
		{"hash comment inside class body", "pkg/entities.py", bodyHash, ""},
		{"header notes manual edits after generation", "pkg/entities.py", continued, ""},
		{"docstring documenting hash header example", "pkg/parser.py", docstringExample, ""},
		{"comment documenting hash header example", "pkg/parser.py", commentExample, ""},
	} {
		if got := reasonFor(t, houseProject(test.file, test.text), test.file); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestRound75IdempotentWriteGuard(t *testing.T) {
	const page = "<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>Guide</title>\n</head>\n<body>\n<main class=\"shell\">\n<h1>Guide</h1>\n</main>\n</body>\n</html>\n"
	const idempotentScript = `const fs = require("fs");
const path = require("path");
const note = "prompts are laid out cleanly";
const code = (s) => s.replace(/` + "`([^`]+)`" + `/g, "<code>$1</code>");
function head(lang, data) {
  return ` + "`<!doctype html>\n<html lang=\"${lang}\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>${data.title}</title>\n</head>\n<body>\n<main class=\"shell\">`;" + `
}
const out = new Map();
out.set("guides/index.html", head("en", { title: "Guide" }) + "\n<h1>Guide</h1>\n</main>\n</body>\n</html>\n");
for (const [rel, body] of out) {
  const f = path.join("docs", rel);
  if (fs.existsSync(f) && fs.readFileSync(f, "utf8") === body) continue;
  fs.writeFileSync(f, body);
}
`
	const scaffolderScript = `const fs = require("fs");
const path = require("path");
function head(lang, data) {
  return ` + "`<!doctype html>\n<html lang=\"${lang}\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>${data.title}</title>\n</head>\n<body>\n<main class=\"shell\">`;" + `
}
const f = path.join("docs", "guides/index.html");
if (fs.existsSync(f)) process.exit(0);
fs.writeFileSync(f, head("en", { title: "Guide" }));
`
	idempotentProject := map[string]string{
		"package.json":            `{"scripts":{"docs:build":"node scripts/build-guides.js"}}`,
		"scripts/build-guides.js": idempotentScript,
		"docs/guides/index.html":  page,
	}
	scaffolderProject := map[string]string{
		"package.json":            `{"scripts":{"docs:build":"node scripts/build-guides.js"}}`,
		"scripts/build-guides.js": scaffolderScript,
		"docs/guides/index.html":  page,
	}
	if got := reasonFor(t, idempotentProject, "docs/guides/index.html"); got != renderedReason {
		t.Errorf("idempotent write guard: got %q, want %q", got, renderedReason)
	}
	if got := reasonFor(t, scaffolderProject, "docs/guides/index.html"); got != "" {
		t.Errorf("scaffolder skipping existing file: got %q, want empty", got)
	}
	for _, imp := range []string{
		`import { prompt } from 'prompts';`,
		`import prompts from 'prompts';`,
	} {
		promptProject := map[string]string{
			"package.json":            `{"scripts":{"docs:build":"node scripts/build-guides.js"}}`,
			"scripts/build-guides.js": imp + "\n" + idempotentScript,
			"docs/guides/index.html":  page,
		}
		if got := reasonFor(t, promptProject, "docs/guides/index.html"); got != "" {
			t.Errorf("interactive prompts import %q: got %q, want empty", imp, got)
		}
	}
}

func TestRound75ExpectedOutputFolders(t *testing.T) {
	for _, test := range []struct {
		name, file string
		want       string
	}{
		{"underscore expected folder", "server/src/test/resources/compilerTests/_expected/lang/sensors.py", expectedReason},
		{"expected folder under test dir", "packages/core/test/framework/expected/node/provider.ts", expectedReason},
		{"authored expected folder outside tests", "src/expected/handler.ts", ""},
		{"expected_behavior folder is not expected output", "tests/expected_behavior/feature.ts", ""},
		{"test script inside expected folder stays visible", "tests/expected/output.test.ts", ""},
	} {
		if got := reasonFor(t, houseProject(test.file, "export const x = 1;\n"), test.file); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}
