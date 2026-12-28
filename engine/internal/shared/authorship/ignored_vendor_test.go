package authorship

import (
	"strings"
	"testing"
)

func TestVendorFolderNamedByIgnoreFile(t *testing.T) {
	const file = "web/js/vendor/signer/lib/cert.js"
	const text = "var signer = require('./signer');\nmodule.exports = signer;\n"
	for _, sample := range []struct {
		name, ignore, file, want string
	}{
		{"folder named by its path", "dist/**\nweb/js/vendor/**\n", file, ignoredVendorReason},
		{"library folder inside it", "/web/js/vendor/signer/\n", file, ignoredVendorReason},
		{"one name matches any folder", "vendor/\n", file, ""},
		{"a folder above the vendor folder", "web/js/\n", file, ""},
		{"file taken back", "web/js/vendor/**\n!web/js/vendor/signer/lib/cert.js\n", file, ""},
		{"own code about vendors", "web/js/vendor/**\n", "src/api/vendor/orders.ts", ""},
	} {
		project := houseProject(sample.file, text)
		project[".eslintignore"] = sample.ignore
		if reason := reasonFor(t, project, sample.file); reason != sample.want {
			t.Errorf("%s: got %q", sample.name, reason)
		}
	}
	project := houseProject(file, houseNotice+text)
	project[".prettierignore"] = "web/js/vendor/\n"
	if reason := reasonFor(t, project, file); reason != "" {
		t.Errorf("a file with the project's notice: got %q", reason)
	}
}

func TestOwnCodeInAnIgnoredVendorFolderStays(t *testing.T) {
	const text = "export function orders() {}\n"
	for _, file := range []string{"src/pages/vendor/orders.js", "client/state/credentials/vendor/progress.ts", "web/js/vendor/progress.ts"} {
		project := houseProject(file, text)
		project[".prettierignore"] = file[:strings.LastIndex(file, "/")] + "/\n"
		if reason := reasonFor(t, project, file); reason != "" {
			t.Errorf("%s: got %q", file, reason)
		}
	}
}
