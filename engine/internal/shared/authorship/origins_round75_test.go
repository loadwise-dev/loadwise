package authorship

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func judgeFor(files map[string]string) *Judge {
	rooted := make(map[string]string, len(files))
	list := make([]string, 0, len(files))
	for file, content := range files {
		rooted["/project/"+file] = content
		list = append(list, file)
	}
	return NewJudge(vfstest.FromMap(rooted, false), "/project", func() []string { return list })
}

func TestConfigCommentStatedFolderOrigin(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"my-browser","repository":"https://github.com/acme/my-browser"}`,
		"src/main/domains/config.ts": `export const DOMAINS = [
  {
    protocol: "app-external",
    // Widget Game - Taken from https://github.com/outsider/widget-game-enhanced
    hostname: "widget.game",
    actual: {
      type: "subdirectory",
      subdirectory: "widget-game",
    },
  },
];
`,
		"src/renderer/public/widget-game/index.html": `<!doctype html><html><head><meta name="viewport" content="user-scalable=no"></head></html>`,
		"src/renderer/public/own-page/index.html":    `<!doctype html><html><head><title>Own</title></head></html>`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("src/renderer/public/widget-game/index.html"); reason == "" {
		t.Fatal("expected folder stated as taken from upstream in config comment to be contextual")
	}
	if reason := judge.Reason("src/renderer/public/own-page/index.html"); reason != "" {
		t.Fatalf("expected unmentioned project folder to stay visible, got %q", reason)
	}
}

func TestConfigCommentIgnoresOwnRepoAndModified(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"my-browser","repository":"https://github.com/acme/my-browser"}`,
		"src/main/domains/config.ts": `export const DOMAINS = [
  {
    // Own tool - Taken from https://github.com/acme/own-tool
    subdirectory: "own-tool",
  },
  {
    // Modified fork - Taken from https://github.com/outsider/forked-tool, modified locally
    subdirectory: "forked-tool",
  },
];
`,
		"src/renderer/public/own-tool/index.html":    `<!doctype html><html></html>`,
		"src/renderer/public/forked-tool/index.html": `<!doctype html><html></html>`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("src/renderer/public/own-tool/index.html"); reason != "" {
		t.Fatalf("expected own-owner repo to stay visible, got %q", reason)
	}
	if reason := judge.Reason("src/renderer/public/forked-tool/index.html"); reason != "" {
		t.Fatalf("expected locally modified copy to stay visible, got %q", reason)
	}
}

func TestConfigCommentIgnoresRoutePathAndNextLineModification(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"my-browser","repository":"https://github.com/acme/my-browser"}`,
		"src/main/routes.ts": `export const ROUTES = [
  {
    // Helper snippet taken from https://github.com/outsider/helper-lib
    path: "dashboard",
  },
  {
    // Tool taken from https://github.com/outsider/other-tool
    // Modified locally for our auth flow
    subdirectory: "other-tool",
  },
];
`,
		"src/renderer/public/dashboard/index.html":  `<!doctype html><html></html>`,
		"src/renderer/public/other-tool/index.html": `<!doctype html><html></html>`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("src/renderer/public/dashboard/index.html"); reason != "" {
		t.Fatalf("expected route path key not to hide public folder, got %q", reason)
	}
	if reason := judge.Reason("src/renderer/public/other-tool/index.html"); reason != "" {
		t.Fatalf("expected next-line local modification to keep folder visible, got %q", reason)
	}
}

func TestReadmeDirectInclusionOrigin(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"image-app","repository":"https://github.com/acme/image-app"}`,
		"frontend/src/util/qoi/readme.md": `# QOI.js

I included it directly because it needed to be typescript compatible

<https://github.com/outsider/qoijs>
`,
		"frontend/src/util/qoi/qoi-encode.ts": `export function encode() { return 1; }`,
		"frontend/src/util/local/readme.md": `# Local.js

I included it directly and modified it heavily for our format

<https://github.com/outsider/localjs>
`,
		"frontend/src/util/local/local-encode.ts": `export function encode() { return 1; }`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("frontend/src/util/qoi/qoi-encode.ts"); reason == "" {
		t.Fatal("expected folder whose readme states direct inclusion from outside repo to be contextual")
	}
	if reason := judge.Reason("frontend/src/util/local/local-encode.ts"); reason != "" {
		t.Fatalf("expected locally modified direct inclusion to stay visible, got %q", reason)
	}
}

func TestReadmeStrippedDownLibraryOrigin(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"my-browser","repository":"https://github.com/acme/my-browser"}`,
		"src/renderer/components/glyph-icons/README.md": `This is a stripped down version of the ` + "`glyph-icons`" + ` library.
I used this instead as the library is large and I only need a few icons.
`,
		"src/renderer/components/glyph-icons/pack/index.ts": `export function IconA() { return null; }`,
		"src/renderer/components/other-icons/README.md": `This is a stripped down version of the ` + "`other-icons`" + ` library, modified for our theme.
`,
		"src/renderer/components/other-icons/pack/index.ts": `export function IconB() { return null; }`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("src/renderer/components/glyph-icons/pack/index.ts"); reason == "" {
		t.Fatal("expected stripped down subset of named library to be contextual")
	}
	if reason := judge.Reason("src/renderer/components/other-icons/pack/index.ts"); reason != "" {
		t.Fatalf("expected stripped down library that was modified to stay visible, got %q", reason)
	}
}

func TestReadmeSubsetRequiresLibraryNounAndPreservesStrippedChanges(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"my-browser","repository":"https://github.com/acme/my-browser"}`,
		"src/renderer/components/dashboard/README.md": `This is a minimal version of dashboard.
`,
		"src/renderer/components/dashboard/index.ts": `export function Dashboard() { return null; }`,
		"src/renderer/components/custom-icons/README.md": `This is a stripped down version of the ` + "`custom-icons`" + ` library.
We stripped out unused badges.
`,
		"src/renderer/components/custom-icons/index.ts": `export function IconC() { return null; }`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("src/renderer/components/dashboard/index.ts"); reason != "" {
		t.Fatalf("expected minimal version without library/package noun to stay visible, got %q", reason)
	}
	if reason := judge.Reason("src/renderer/components/custom-icons/index.ts"); reason != "" {
		t.Fatalf("expected readme mentioning stripped out changes to stay visible, got %q", reason)
	}
}

func TestBannerProjectPageMatchesReleaseTitle(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"mobile-shell","repository":"https://github.com/acme/mobile-shell"}`,
		"js/zkit.js": `/*!
 * =====================================================
 * Zkit v3.7.0 (http://dev.vendor.example/zkit)
 * =====================================================
 */
var zkit = {};
`,
		"js/mobileshell.js": `/*!
 * =====================================================
 * MobileShell v1.0.0 (http://dev.acme.example/mobileshell)
 * =====================================================
 */
var mobileshell = {};
`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("js/zkit.js"); reason == "" {
		t.Fatal("expected release banner with matching project page URL to be contextual")
	}
	if reason := judge.Reason("js/mobileshell.js"); reason != "" {
		t.Fatalf("expected project's own banner to stay visible, got %q", reason)
	}
}

func TestIndentedIIFEBanner(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"calendar-app","repository":"https://github.com/acme/calendar-app"}`,
		"android/www/js/tapfix.js": `;(function () {
	'use strict';

	/**
	 * @preserve TapFix: polyfill to remove click delays on browsers with touch UIs.
	 *
	 * @copyright Example Times Limited [All Rights Reserved]
	 * @license MIT License (see LICENSE.txt)
	 */
	function TapFix() {}
})();
`,
		"src/app.js": `export function run() {
	/**
	 * Helper mentioning MIT License (see LICENSE.txt)
	 * @copyright Example Times Limited
	 */
	return 1;
}
`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("android/www/js/tapfix.js"); reason == "" {
		t.Fatal("expected IIFE-indented @preserve banner to be contextual")
	}
	if reason := judge.Reason("src/app.js"); reason != "" {
		t.Fatalf("expected ordinary indented doc comment to stay visible, got %q", reason)
	}
}

func TestUnlicensedLibraryUMDStaysVisible(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"screen-recorder","author":"Acme Team","repository":"https://github.com/acme/screen-recorder"}`,
		"packages/web/public/js/waveviz.js": `/**
 * Web Audio Visualization
 * @author Alice Smith
 * @version 2.1.1
 */
(function(factory) {
  if (typeof exports === 'object') {
    module.exports = factory();
  } else {
    window.WaveViz = factory();
  }
})(function() { return {}; });
`,
		"packages/web/public/js/ownviz.js": `/**
 * Own Visualization
 * @author Acme Team
 * @version 1.0.0
 */
(function(factory) {
  window.OwnViz = factory();
})(function() { return {}; });
`,
	}
	judge := judgeFor(files)
	if reason := judge.Reason("packages/web/public/js/waveviz.js"); reason != "" {
		t.Fatalf("expected unlicensed UMD without licence or upstream URL to stay visible, got %q", reason)
	}
	if reason := judge.Reason("packages/web/public/js/ownviz.js"); reason != "" {
		t.Fatalf("expected project-authored UMD in public/js/ to stay visible, got %q", reason)
	}
}

func TestVendoredByteIdenticalDuplicate(t *testing.T) {
	code := `"""Command allow list.

VENDORED, BYTE-IDENTICAL:
  src/backend/services/allow_list.py
  docker/agent_server/allow_list.py
Edit one, copy it to the others; parity test fails when they differ.
"""
def check(cmd):
    return bool(cmd)
`
	accidental := `"""Command allow list helper."""
def check(cmd):
    return bool(cmd)
`
	files := map[string]string{
		"src/backend/services/allow_list.py": code,
		"docker/agent_server/allow_list.py":  code,
		"src/backend/services/other.py":      accidental,
		"docker/agent_server/other.py":       accidental,
	}
	judge := judgeFor(files)
	if reason := judge.Verdict(duplicateRule, "docker/agent_server/allow_list.py", []string{"src/backend/services/allow_list.py"}); reason == "" {
		t.Fatal("expected explicitly marked VENDORED, BYTE-IDENTICAL duplicate to be contextual")
	}
	if reason := judge.Verdict(duplicateRule, "docker/agent_server/other.py", []string{"src/backend/services/other.py"}); reason != "" {
		t.Fatalf("expected unmarked duplicate to stay visible, got %q", reason)
	}
}
