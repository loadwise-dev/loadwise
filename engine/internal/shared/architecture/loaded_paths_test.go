package architecture

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLoadedPaths(t *testing.T) {
	const constants = `
		const here = path.dirname(fileURLToPath(import.meta.url));
		const locales = path.join(__dirname, 'locales');
		const paths = [first, second];
		let changing = './a';
		const entries = readdirSync(__dirname).filter(isScript);
	`
	beside := "src/tool"
	aliases := func(specifier string) ([]string, bool) {
		rest, mapped := strings.CutPrefix(specifier, "@web/")
		return []string{"web/src/" + rest}, mapped
	}
	for argument, want := range map[string][]string{
		"name":                            {"*"},
		"changing":                        {"*"},
		"'./pages/' + name + '.js'":       {"./src/tool/pages/*"},
		"`../icons/${name}.svg`":          {"./src/icons/*.svg"},
		"root + 'package.json'":           {"*package.json"},
		"path.join(root, 'package.json')": {"*/package.json"},
		"path.join(locales, name)":        {"./src/tool/locales/*"},
		"path.resolve(here, '..', 'rules', `${name}.ts`)":      {"./src/rules/*"},
		"path.join(folder, '..', name)":                        {"*"},
		"path.join('config', name)":                            {"*/config/*"},
		"path.join(__dirname, '../../..', name)":               {"*"},
		"path.join(__dirname, '../../../jobs', name)":          {"*/jobs/*"},
		"path.join(__dirname, name)":                           {"*"},
		"path.join(__dirname, '..', name)":                     {"*"},
		"`${__dirname}/${name}.js`":                            {"*"},
		"path.join(__dirname, path.basename(name))":            {"./src/tool/*"},
		"path.dirname(__dirname) + '/jobs/' + name":            {"./src/jobs/*"},
		"`${__dirname}\\\\jobs\\\\${name}`":                    {"./src/tool/jobs/*"},
		"[root, name].join('-')":                               {"*"},
		"aliasOf.resolve('name')":                              {"*"},
		"path.posix.join('jobs', name)":                        {"*/jobs/*"},
		"`@web/pages/${name}`":                                 {"./web/src/pages/*"},
		"`#parts/icons/${name}`":                               {"*/icons/*"},
		"`widgets/${name}`":                                    {"widgets/*"},
		"`preset-${name}`":                                     {},
		"`https://host/${name}`":                               {},
		"path.join(root, 'dist', 'jobs', name)":                {"*/jobs/*"},
		"isOld ? './old' : './new.mjs'":                        {"./src/tool/old", "./src/tool/new"},
		"file || './fallback'":                                 {"*", "./src/tool/fallback"},
		"require.resolve('typescript', { paths: [root] })":     {},
		"require.resolve(name)":                                {"*"},
		"pathToFileURL(path.join(root, 'app.config.js')).href": {"*/app.config"},
		"new URL(`./jobs/${name}`, import.meta.url)":           {"./src/tool/jobs/*"},
		"`${name}/plugin?raw=${mode}`":                         {"*/plugin"},
		"['react', './local']":                                 {"./src/tool/local"},
		"isOld ? '@/old' : 'react'":                            {"*/old"},
		"path.join(...parts)":                                  {"*"},
		"__dirname + name":                                     {"*"},
		"`${__dirname}${name}`":                                {"*"},
		"'./pages/' + pathParts.join('-') + '.js'":             {"./src/tool/pages/*"},
	} {
		file := parse(t, constants+"load("+argument+");")
		var got []string
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "load" {
				got = LoadedPaths(tsx.Arguments(node)[0], "src/tool/load.ts", &beside, aliases)
			}
		})
		if !slices.Equal(got, want) {
			t.Errorf("%s: paths = %q, want %q", argument, got, want)
		}
	}
}

func TestLoadedPathsWithoutAKnownFolder(t *testing.T) {
	file := parse(t, "load(`./jobs/${name}`)")
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			if got := LoadedPaths(tsx.Arguments(node)[0], "src/load.ts", nil, nil); !slices.Equal(got, []string{"*/jobs/*"}) {
				t.Errorf("paths = %q", got)
			}
		}
	})
}

func TestNamesOfAFolderListingStayInTheFolder(t *testing.T) {
	const load = "load(path.join(__dirname, "
	for text, want := range map[string]string{
		"fs.readdirSync(__dirname).filter(isScript).forEach((file) => " + load + "file)))":                      "./src/*",
		"readdirSync(__dirname).map((file) => '../lib/' + file).forEach((file) => " + load + "file)))":          "*",
		"const files = readdirSync(__dirname); for (const file of files) " + load + "file.replace('.js', '')))": "./src/*",
		"for (const { name } of await fs.promises.readdir(here)) " + load + "name))":                            "./src/*",
		"['../a', './b'].forEach((file) => " + load + "file)))":                                                 "*",
		"function open(file) { readdirSync(__dirname); " + load + "file)) }":                                    "*",
		"const file = './own'; for (const file of list) " + load + "file))":                                     "*",
	} {
		beside, found := "src", false
		tsx.ForEachDescendant(parse(t, text).AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "load" {
				found = true
				if got := LoadedPaths(tsx.Arguments(node)[0], "src/load.js", &beside, nil); !slices.Equal(got, []string{want}) {
					t.Errorf("%s: paths = %q, want %q", text, got, want)
				}
			}
		})
		if !found {
			t.Errorf("%s: no load", text)
		}
	}
}
