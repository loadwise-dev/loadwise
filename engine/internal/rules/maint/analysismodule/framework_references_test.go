package analysismodule

import (
	"strings"
	"testing"
)

func TestSprocketsHeaderRequires(t *testing.T) {
	const manifest = "app/assets/config/manifest.js"
	const folder = "app/assets/javascripts/"
	files := []string{folder + "checks.js", folder + "helper.js", folder + "old.js", folder + "checks.ts"}
	inventory := append([]string{manifest, folder + "application.js"}, files...)
	contents := map[string]string{
		manifest:                  "//= link_directory ../javascripts .js",
		folder + "application.js": "//= require jquery3\n\n//= require checks\n// require helper\nrun()\n//= require old",
	}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	contents[manifest] = "//= link_tree ../images"
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
}

func TestEmberTemplateReferences(t *testing.T) {
	const manifest = "site/package.json"
	const template = "site/app/templates/routes/page.hbs"
	const folder = "site/app/components/"
	files := []string{folder + "maps/fit-item.js", folder + "maps/orphan.js", folder + "fit-item.js",
		"app/components/maps/fit-item.js", folder + "maps/utility.js", folder + "nested/list/other.js"}
	inventory := append([]string{manifest, template, folder + "nested/package.json"}, files...)
	contents := map[string]string{
		manifest:                       `{"devDependencies":{"ember-cli":"4","ember-source":"4"}}`,
		template:                       "  <Maps::FitItem\n @item={{this.item}}/>\n{{!--\n<Maps::Orphan/>\n--}}\n<Maps::Utility/>\n<Nested::List::Other/>",
		files[0]:                       "export default class FitItem {}",
		files[1]:                       "export default class Orphan {}",
		files[4]:                       "export function utility() {}",
		files[5]:                       "export default class Other {}",
		folder + "nested/package.json": "{}",
	}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	contents[manifest] = "{}"
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
}

func TestEggMongooseFactories(t *testing.T) {
	const manifest = "package.json"
	const plugin = "config/plugin.js"
	const enabled = "exports.mongoose = { enable: true, package: 'egg-mongoose' };"
	const factory = "module.exports = app => { const mongoose = app.mongoose; return mongoose.model('Topic', schema); };"
	files := []string{"app/model/topic.js", "app/model/helper.js", "app/lib/topic.js", "app/model/fake.js"}
	inventory := append([]string{manifest, plugin}, files...)
	contents := map[string]string{
		manifest: `{"dependencies":{"egg":"2","egg-mongoose":"2"}}`, plugin: enabled,
		files[0]: factory, files[1]: "module.exports = app => app.name", files[2]: factory,
		files[3]: "module.exports = app => { /* return mongoose.model('Fake', schema) */ return null }",
	}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, disabled := range []string{
		"// " + enabled, strings.Replace(enabled, "true", "false", 1), "",
		enabled + " exports.mongoose.enable = false;",
	} {
		contents[plugin] = disabled
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
	contents[plugin] = enabled
	contents[manifest] = `{"dependencies":{"egg":"2"}}`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
}
