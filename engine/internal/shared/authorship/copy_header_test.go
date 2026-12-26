package authorship

import "testing"

// A company's own libraries sit in libs/ and can carry a banner with the site of the product, under another name than the
// package's. Their holder stays the project's.
func TestOwnProductBannerInLibraryFolderStaysVisible(t *testing.T) {
	const banner = "// Inkpad, copyright (c) by Globex and others\n// Distributed under an MIT license: http://inkpad.example/LICENSE\n"
	project := map[string]string{"package.json": `{"name":"@acme/source"}`}
	for _, file := range []string{"libs/editor/src/inkpad.js", "libs/editor/src/search.js", "libs/editor/src/fold.js", "libs/ui/src/dialog.js", "apps/web/src/banner.js"} {
		project[file] = banner + "export const x = 1;"
	}
	if reason := reasonFor(t, project, "libs/editor/src/inkpad.js"); reason != "" {
		t.Errorf("own product: got %q", reason)
	}
}

func TestCopyrightYearsUpToPresent(t *testing.T) {
	const banner = "/**\n* slidekit v3.5.41\n* (c) 2018-present Ada Moss and SlideKit contributors\n* @license MIT\n**/\nvar SlideKit = 1;"
	for name, test := range map[string]struct {
		file, text string
		want       bool
	}{
		"downloaded build":          {"web/js/slidekit.js", banner, true},
		"comment without a licence": {"web/js/checkout.js", "/*\n* (c) 2018-present Ada Moss\n*/\nvar state = 1;", false},
		"the team's own banner":     {"web/js/slidekit.js", "/**\n* slidekit v3.5.41\n* (c) 2018-present Harbor Trading Ltd\n* @license MIT\n**/\nvar SlideKit = 1;", false},
	} {
		if got := reasonFor(t, houseProject(test.file, test.text), test.file) == upstreamReason; got != test.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestContributorListIsNotAnOrigin(t *testing.T) {
	banner := func(pointer string) string {
		return "/**\n * Slidekit.js - Licensed under the MIT license\n * https://github.com/slidekit/slidekit.js\n *\n * " + pointer + "\n */\nvar Slidekit = 1;"
	}
	list := banner("See https://github.com/slidekit/slidekit.js/graphs/contributors for the full list of contributors.")
	if reason := reasonFor(t, houseProject("src/lib/Slidekit.js", list), "src/lib/Slidekit.js"); reason != upstreamReason {
		t.Errorf("contributor list: got %q", reason)
	}
	followed := banner("See https://github.com/slidekit/slidekit.js/issues/12 for the source of this function.")
	if reason := reasonFor(t, houseProject("src/lib/Slidekit.js", followed), "src/lib/Slidekit.js"); reason != "" {
		t.Errorf("cited source: got %q", reason)
	}
}
