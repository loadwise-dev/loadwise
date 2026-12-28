package authorship

import (
	"strings"
	"testing"
)

func TestPagesThatABuildFileCopies(t *testing.T) {
	const page = "<!DOCTYPE html>\n<html>\n<head><title>Shop</title></head>\n<body><p>Open the shop.</p></body>\n</html>\n"
	const direct = "rm -rf ui/dist\nmkdir -p ui/dist\ncp ui/popup.html ui/dist/\n"
	for _, test := range []struct{ name, build, command, page, want string }{
		{"into a folder", "scripts/build.sh", direct, page, pageCopyReason},
		{"line endings of another system", "scripts/build.sh", direct, strings.ReplaceAll(page, "\n", "\r\n"), pageCopyReason},
		{"through a folder that is not committed", "scripts/build.sh", "cp ui/popup.html ui/out/\n  cp ui/out/popup.html ui/dist/popup.html\n", page, pageCopyReason},
		{"npm script", "package.json", `{"scripts":{"build":"mkdir -p ui/dist && cp -f ui/popup.html ui/logo.png ui/dist"}}`, page, pageCopyReason},
		{"edited since", "scripts/build.sh", direct, strings.Replace(page, "Open", "Visit", 1), ""},
		{"switched off", "scripts/build.sh", "# cp ui/popup.html ui/dist/\n", page, ""},
		{"backup and restore", "scripts/save.sh", direct + "cp ui/dist/popup.html ui/popup.html\n", page, ""},
		{"unknown folder", "scripts/build.sh", "cp ui/popup.html $OUT/\n", page, ""},
		{"another page", "scripts/build.sh", "cp ui/help.html ui/dist/\n", page, ""},
		{"no command", "scripts/build.sh", "echo cp ui/popup.html ui/dist/\n", page, ""},
	} {
		files := map[string]string{"ui/popup.html": page, "ui/dist/popup.html": test.page, test.build: test.command}
		if reason := reasonFor(t, files, "ui/dist/popup.html"); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
		if reason := reasonFor(t, files, "ui/popup.html"); reason != "" {
			t.Errorf("%s: the source page got %q", test.name, reason)
		}
	}
}
