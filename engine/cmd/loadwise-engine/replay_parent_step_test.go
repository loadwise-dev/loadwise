package main

import (
	"path/filepath"
	"testing"
)

// Docusaurus pages import `@site/../GUIDE.md`. Looking that up in a node_modules folder above the project asks about
// node_modules/@site/.., which is not node_modules as long as @site is missing.
func TestAParentStepAfterAMissingFolderDoesNotPreventStoring(t *testing.T) {
	fixture := newReplayFixture(t)
	modules := filepath.Join(fixture.home, "node_modules")
	fixture.write(filepath.Join(modules, "left", "package.json"), `{"name":"left","version":"1.0.0","main":"index.js"}`+"\n")
	fixture.write(filepath.Join(modules, "left", "index.js"), "module.exports = 1;\n")
	fixture.write("docs/page.mdx", "import Guide from '@site/../GUIDE.md';\n\n<Guide />\n")
	fixture.write("src/page.ts", "import guide from '@site/../GUIDE.md';\nexport const title = guide.title;\n")
	fixture.write("tsconfig.json", `{"compilerOptions":{"module":"esnext","moduleResolution":"bundler"},"include":["src"]}`+"\n")

	fixture.settled()
	fixture.mustReplay()

	// @site and every name asked for beside it are still watched.
	fixture.write(filepath.Join(modules, "@site", "readme.txt"), "")
	fixture.mustScan()
	fixture.settled()
	fixture.mustReplay()
	fixture.remove(filepath.Join(modules, "@site"))
	fixture.mustScan()
	fixture.settled()
	fixture.write(filepath.Join(modules, "GUIDE.md"), "# Guide\n")
	fixture.mustScan()
}
