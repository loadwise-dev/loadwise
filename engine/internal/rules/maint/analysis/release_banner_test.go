package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUpstreamReleaseBanners(t *testing.T) {
	const manifest = `{"name": "@pqr/photo-shop", "author": "Acme Labs <dev@acme.example>"}`
	const code = "\nvar counter = (function () { return 1; })();\n"
	countdown := func(title, holder string) string {
		return "/*global window module */\n/**\n * @license " + title + "\n * Copyright (c)2006-2014 " + holder + ".\n * Licensed under The MIT License.\n */" + code
	}
	patched := func(link, holder, version string) string {
		return "/*\nPatched original select2: " + link + "\n\nCopyright 2012 " + holder + "\n\n" + version +
			"\n\nThis software is licensed under the Apache License, Version 2.0 (the \"Apache License\").\n*/" + code
	}
	files := vfstest.FromMap(map[string]string{"/repo/package.json": manifest}, true)
	for _, sample := range []struct {
		name, file, source, want string
	}{
		{"release with its address on the title line", "src/libraries/countdown.ts", countdown("countdown.js v2.6.1 http://countdownjs.org", "Stephen M. McKamey"), upstreamReleaseReason},
		{"own release on the title line", "src/libraries/countdown.ts", countdown("countdown.js v2.6.1 http://countdownjs.org", "Acme Labs"), ""},
		{"title address of the project", "src/libraries/countdown.ts", countdown("countdown.js v2.6.1 http://photo-shop.example/countdown", "Stephen M. McKamey"), ""},
		{"title address that does not name the library", "src/libraries/countdown.ts", countdown("countdown.js v2.6.1 http://mckamey.example", "Stephen M. McKamey"), ""},
		{"title of another file", "src/libraries/timer.ts", countdown("countdown.js v2.6.1 http://countdownjs.org", "Stephen M. McKamey"), ""},
		{"patched copy of a repository", "js/select2-patched.js", patched("https://github.com/select2/select2/issues/2264", "Igor Vaynberg", "Version: 3.5.2 Timestamp: Sat Nov  1 2014"), upstreamReleaseReason},
		{"repository without a release", "js/select2-patched.js", patched("https://github.com/select2/select2/issues/2264", "Igor Vaynberg", "Timestamp: Sat Nov  1 2014"), ""},
		{"only the licence has a version", "js/select2-patched.js", patched("https://github.com/select2/select2", "Igor Vaynberg", "Licensed under the Apache License,\nVersion 2.0"), ""},
		{"repository of another library", "js/select2-patched.js", patched("https://github.com/igor/widgets/issues/2264", "Igor Vaynberg", "Version: 3.5.2"), ""},
		{"repository of the project's owner", "js/select2-patched.js", patched("https://github.com/acme/select2", "Igor Vaynberg", "Version: 3.5.2"), ""},
		{"own copyright beside the repository", "js/select2-patched.js", patched("https://github.com/select2/select2", "Acme Labs", "Version: 3.5.2"), ""},
		{"own code built on the library", "js/select2-checkout.js", strings.Replace(patched("https://github.com/select2/select2", "Jane Doe", "@version 1.4"), "Patched original select2", "Checkout forms on", 1), ""},
	} {
		finding := rule.NewFinding(sample.file, strings.Count(sample.source, "\n"), 1, "high-branch-complexity", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, parseSource(sample.source), "/repo", sample.file, findings)
		if got := findings[0].String("contextualReason"); got != sample.want {
			t.Errorf("%s: got %q", sample.name, got)
		}
		if finding.String("contextualReason") != "" {
			t.Errorf("%s: the cached finding changed", sample.name)
		}
	}
}

func TestUMDLibraryInLibraryFolder(t *testing.T) {
	const wrapper = "(function() {\n  'use strict';\n  var Levenshtein = { get: function(a, b) { return a.length - b.length; } };\n" +
		"  if (typeof define === \"function\" && define.amd) {\n    define(function() { return Levenshtein; });\n  }\n" +
		"  else if (typeof module !== \"undefined\" && module.exports === exports) {\n    module.exports = Levenshtein;\n  }\n" +
		"  else if (typeof window !== \"undefined\") {\n    window.Levenshtein = Levenshtein;\n  }\n}());\n"
	files := vfstest.FromMap(map[string]string{"/repo/package.json": `{"name": "archive-extension"}`}, true)
	for _, sample := range []struct {
		name, file, source, want string
	}{
		{"library named like the file", "webextension/libs/levenshtein.js", wrapper, umdLibraryReason},
		{"application folder", "webextension/scripts/levenshtein.js", wrapper, ""},
		{"export named unlike the file", "webextension/libs/distance.js", wrapper, ""},
		{"library of the project itself", "webextension/libs/archive.js", strings.ReplaceAll(wrapper, "Levenshtein", "Archive"), ""},
		{"local code after the wrapper", "webextension/libs/levenshtein.js", wrapper + "window.Levenshtein.extra = 1;\n", ""},
		{"browser global only", "webextension/libs/levenshtein.js", strings.ReplaceAll(strings.ReplaceAll(wrapper, "define.amd", "define"), "module.exports", "exports"), ""},
	} {
		finding := rule.NewFinding(sample.file, 3, 1, "deep-control-flow", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, parseSource(sample.source), "/repo", sample.file, findings)
		if got := findings[0].String("contextualReason"); got != sample.want {
			t.Errorf("%s: got %q", sample.name, got)
		}
	}
}
