package maintinputs

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMeteorRootImports(t *testing.T) {
	for _, test := range []struct {
		name, importer, specifier, want string
		files                           map[string]string
	}{
		{"file under the app root", "client/main.js", "/imports/ui/card", "imports/ui/card.js",
			map[string]string{".meteor/release": "METEOR@3.0", "package.json": `{}`, "imports/ui/card.js": ""}},
		{"folder index", "client/main.js", "/client/modules", "client/modules/index.js",
			map[string]string{".meteor/packages": "meteor-base", "client/modules/index.js": ""}},
		{"app in a subfolder", "app/client/main.js", "/imports/a", "app/imports/a.js",
			map[string]string{"package.json": `{}`, "app/.meteor/release": "METEOR@3.0", "app/package.json": `{}`, "app/imports/a.js": "", "imports/a.js": ""}},
		{"package of the app", "packages/foo/main.js", "/lib/x", "packages/foo/lib/x.js",
			map[string]string{".meteor/release": "METEOR@3.0", "packages/foo/package.js": "Package.describe({ name: 'me:foo' });", "packages/foo/lib/x.js": "", "lib/x.js": ""}},
		{"no meteor app", "client/main.js", "/imports/ui/card", "",
			map[string]string{"package.json": `{}`, "imports/ui/card.js": ""}},
		{"meteor folder without markers", "client/main.js", "/imports/ui/card", "",
			map[string]string{".meteor/local/build.txt": "", "imports/ui/card.js": ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.files[test.importer] = ""
			contents, indexed := map[string]string{}, []string{}
			for name, text := range test.files {
				contents["/repo/"+name] = text
				indexed = append(indexed, name)
			}
			resolver := CreateResolver(vfstest.FromMap(contents, true), "/repo", indexed, nil, nil)
			if got, _ := resolver.Resolve(test.specifier, "/repo/"+test.importer, nil, nil); got != test.want {
				t.Errorf("%s resolved to %q, want %q", test.specifier, got, test.want)
			}
			_, bind := CreateFileResolver(vfstest.FromMap(contents, true), "/repo", indexed, nil)
			if got, _ := bind("/repo/"+test.importer).Resolve(test.specifier, "/repo/"+test.importer, nil, nil); got != test.want {
				t.Errorf("bound %s resolved to %q, want %q", test.specifier, got, test.want)
			}
		})
	}
}
