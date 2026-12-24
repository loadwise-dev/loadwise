package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestHiddenFocusNeedsProofOfDisplay(t *testing.T) {
	for name, sample := range map[string]struct {
		file, source string
		contextual   bool
	}{
		"dismiss button":              {"a.html", `<button class="close" aria-hidden="true">x</button>`, false},
		"button with hiding class":    {"a.html", `<button class="js-hidden" aria-hidden="true">x</button>`, true},
		"utilities that hide nothing": {"a.html", `<button class="btn outline-none select-none text-decoration-none border-collapse pointer-events-none" aria-hidden="true">x</button>`, false},
		"display utility":             {"a.html", `<button class="btn d-none" aria-hidden="true">x</button>`, true},
		"display utility by name":     {"a.html", `<button class="u-display-none" aria-hidden="true">x</button>`, true},
		"overflow is not hiding":      {"a.html", `<button class="overflow-hidden" aria-hidden="true">x</button>`, false},
		"button run from elsewhere":   {"a.html", `<button id="to-top" aria-hidden="true">Top</button>`, true},
		"icon in the tab order":       {"a.html", `<i class="info" role="button" tabindex="0" aria-hidden="true"></i>`, false},
		"button in an open dialog":    {"a.html", `<div class="modal" aria-hidden="true"><button class="close" aria-hidden="true">x</button></div>`, false},
		"tab panel":                   {"a.html", `<section role="tabpanel" tabindex="0" aria-hidden="true"><p>One</p></section>`, true},
		"control in a tab panel":      {"a.html", `<section role="tabpanel" aria-hidden="true"><button>Go</button></section>`, true},
		"plain list item":             {"a.html", `<ul><li aria-hidden="true"><a href="#">Dismiss</a></li></ul>`, false},
		"list item with a class":      {"a.html", `<ul><li class="back" aria-hidden="true"><a href="#">Back</a></li></ul>`, true},
		"region with an id":           {"a.html", `<div id="creator" aria-hidden="true"><button>Go</button></div>`, true},
		"file input":                  {"a.vue", `<template><input type="file" class="upload" aria-hidden="true"></template>`, true},
		"field without a handle":      {"a.html", `<input type="text" aria-hidden="true">`, false},
		"component wrapper":           {"a.vue", `<template><div class="status" aria-hidden="true"><button>Help</button></div></template>`, false},
		"component drawer":            {"a.vue", `<template><div class="side-drawer" aria-hidden="true"><button>Help</button></div></template>`, true},
		"component held by ref":       {"a.vue", `<template><div ref="box" class="status" aria-hidden="true"><button>Help</button></div></template>`, true},
		"hidden inner wrapper":        {"a.vue", `<template><div aria-hidden="true"><p class="is-hidden"><button>Help</button></p></div></template>`, true},
		"shown on wide screens":       {"a.vue", `<template><div class="hidden md:flex" aria-hidden="true"><button>Help</button></div></template>`, false},
		"own stylesheet hides it":     {"a.vue", `<template><button class="ghost" aria-hidden="true">Go</button></template><style>.ghost { display: none }</style>`, true},
		"own stylesheet colours it":   {"a.vue", `<template><button class="ghost" aria-hidden="true">Go</button></template><style>.ghost { color: red }</style>`, false},
		"focus guard":                 {"a.html", `<div on:focus="back()" tabindex="0" aria-hidden="true"></div>`, true},
	} {
		dialect := template.DialectHTML
		if sample.file == "a.vue" {
			dialect = template.DialectVue
		}
		expectOneReason(t, name, sample.file, sample.source, dialect, "a11y-aria-hidden-focus", sample.contextual)
	}
}

func TestScriptedPlaybackIsContext(t *testing.T) {
	const pauses = `<script setup>function halt() { player.value.pause() }</script>`
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"source from code, paused by code": {`<template><video ref="player" :src="clip" autoplay></video></template>` + pauses, true},
		"source from code alone":           {`<template><video ref="player" :src="clip" autoplay></video></template>`, false},
		"nothing holds the player":         {`<template><video :src="clip" autoplay></video></template>` + pauses, false},
		"written source":                   {`<template><video ref="player" src="intro.mp4" autoplay></video></template>` + pauses, false},
		"audio that receives a stream":     {`<template><audio id="voice" autoplay></audio></template><script setup>voice.srcObject = stream</script>`, true},
		"audio without a script":           {`<template><audio id="voice" autoplay></audio></template>`, false},
	} {
		expectOneReason(t, name, "a.vue", sample.source, template.DialectVue, "a11y-media-autoplay", sample.contextual)
	}
}

func expectOneReason(t *testing.T, name, file, source string, dialect template.TemplateDialect, ruleID string, contextual bool) {
	t.Helper()
	var reasons []string
	for _, finding := range CheckMarkupInFileSystem(nil, template.TemplateDocument(file, source, dialect, nil)) {
		if finding.RuleID() == ruleID {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	if len(reasons) != 1 || (reasons[0] != "") != contextual {
		t.Errorf("%s: got reasons %q, want contextual=%v", name, reasons, contextual)
	}
}
