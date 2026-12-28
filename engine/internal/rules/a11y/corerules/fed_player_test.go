package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPlayerFedByHookRef(t *testing.T) {
	const view = `<template><audio ref="voice" autoplay></audio></template>
<script setup>import { useVoiceRefs } from './voice-refs'
const { voice } = useVoiceRefs(id)</script>`
	const hook = `export function useVoiceRefs(id) {
  const voice = ref(null), level = ref(null)
  watch(stream, () => { voice.value.srcObject = stream.value })
  return { voice, level }
}`
	inView := func(old, replacement string) [2]string {
		return [2]string{strings.Replace(view, old, replacement, 1), hook}
	}
	inHook := func(old, replacement string) [2]string {
		return [2]string{view, strings.Replace(hook, old, replacement, 1)}
	}
	for name, sample := range map[string]struct {
		files      [2]string
		contextual bool
	}{
		"destructured":       {[2]string{view, hook}, true},
		"renamed":            {inView("{ voice }", "{ level, voice : voice }"), true},
		"returned":           {inView("const { voice }", "const voice"), true},
		"plain holder":       {inView("const { voice } = useVoiceRefs(id)", "const voice = useTemplateRef('voice')"), false},
		"other name":         {inView("{ voice }", "{ level }"), false},
		"other value":        {inView("{ voice }", "{ level: voice }"), false},
		"second declaration": {inView("</script>", "\nfunction Other() { const voice = ref(null) }</script>"), false},
		"parameter":          {inView("</script>", "\nfunction Other({ voice }) {}</script>"), false},
		"file from the view": {inView("</script>", "\nonMounted(() => { voice.value.src = '/intro.mp3' })</script>"), false},
		"written source":     {inView("<audio ", `<audio src="intro.mp3" `), false},
		"lazy source":        {inView("<audio ", `<audio data-src="/intro" `), false},
		"source in child":    {inView("></audio>", `><source src="intro.mp3"></audio>`), false},
		"library hook":       {inView("./voice-refs", "voice-refs"), false},
		"observer only":      {inHook("voice.value.srcObject = stream.value", "observe(voice.value)"), false},
		"commented out":      {inHook("voice.value.srcObject", "// voice.value.srcObject"), false},
		"stream taken away":  {inHook("= stream.value", "= null"), false},
		"file from the hook": {inHook("voice.value.srcObject = stream.value", "voice.value.srcObject = stream.value; audio.src = station.url"), false},
		"other hook of the file": {[2]string{strings.Replace(view, "const { voice }", "const voice", 1), `export function useVoiceRefs(id) {
  return ref(null)
}
export function useCall() {
  call.value.srcObject = stream.value
}`}, false},
		"hook declared apart": {inHook("function useVoiceRefs", "function useOther"), false},
	} {
		files := map[string]string{"/app/voice-refs.ts": sample.files[1]}
		document := template.TemplateDocument("/app/voice.vue", sample.files[0], template.DialectVue, nil)
		if got := reasonFor(document, files, "a11y-media-autoplay"); (got != "") != sample.contextual {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestPlayerWithoutSourceOnScriptedPage(t *testing.T) {
	const page = `<video autoplay></video><script src="/bundle.js"></script>`
	for source, wantShown := range map[string]bool{
		page: false,
		strings.Replace(page, "<video autoplay></video>", `<video autoplay src="intro.mp4"></video>`, 1):         true,
		strings.Replace(page, "<video autoplay></video>", `<video autoplay><source src="intro.mp4"></video>`, 1): true,
		page + `<script>document.querySelector("video").src = "intro.mp4"</script>`:                              true,
		`<video autoplay></video><script type="application/ld+json">{}</script>`:                                 true,
		`<video autoplay></video><script type="text/x-template"><p></p></script>`:                                true,
		`<video autoplay></video>`:                                                                       true,
		strings.Replace(page, "<video ", `<video data-src="/intro" `, 1):                                 true,
		strings.Replace(page, "<video ", `<video data-setup='{"file": "intro.mp4"}' `, 1):                true,
		page + `<script>const intro = "intro.mp4"; document.querySelector("video").src = intro</script>`: true,
		page + `<script>video.src = intro</script>`:                                                      true,
		page + `<script>video.src = URL.createObjectURL(stream)</script>`:                                false,
	} {
		got := outcomeOf("page.html", source, "a11y-media-autoplay")
		if got == "none" || (got == "shown") != wantShown {
			t.Errorf("%s: %s", source, got)
		}
	}
}

func TestPlayerGivenAFileByALoadedScript(t *testing.T) {
	const page = `<video autoplay></video><script src="start.js"></script>`
	for script, want := range map[string]bool{
		`document.querySelector("video").srcObject = stream`:                 true,
		`Object.assign(document.querySelector("video"), {src: "talk.webm"})`: false,
	} {
		got := reasonInProject("/app/page.html", page, map[string]string{"/app/start.js": script}, "a11y-media-autoplay")
		if (got != "") != want {
			t.Errorf("%s: %q", script, got)
		}
	}
}

func TestPlayerFedByPageScript(t *testing.T) {
	const view = `<audio id="loop" autoplay></audio>`
	const script = `let player
function start(stream) { player.srcObject = stream }
player = document.getElementById('loop')`
	change := func(old, replacement string) string { return strings.Replace(script, old, replacement, 1) }
	for name, sample := range map[string]struct {
		script     string
		contextual bool
	}{
		"stream assigned": {script, true},
		"other element":   {change("'loop'", "'other'"), false},
		"stream removed":  {change("srcObject = stream", "srcObject = null"), false},
		"commented out":   {change("function start", "// function start"), false},
		"no stream":       {change("player.srcObject = stream", "player.load()"), false},
		"media file":      {script + "\nplayer.src = 'intro.mp3'", false},
	} {
		files := map[string]string{"/app/voice.js": sample.script}
		if got := reasonInProject("/app/voice.html", view, files, "a11y-media-autoplay"); (got != "") != sample.contextual {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestCameraPreviewSelectedByTag(t *testing.T) {
	const view = `<template><video autoplay></video></template>
<script setup>const video = document.querySelector('video')
navigator.mediaDevices.getUserMedia({ audio: false, video: true }).then(feed => { video.srcObject = feed })</script>`
	change := func(old, replacement string) string { return strings.Replace(view, old, replacement, 1) }
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"camera only":    {view, true},
		"with sound":     {change("audio: false", "audio: true"), false},
		"other receiver": {change("video.srcObject", "other.srcObject"), false},
		"person on call": {change("navigator", "new RTCPeerConnection().ontrack = show\nnavigator"), false},
		"two videos":     {change("</template>", "<video></video></template>"), false},
	} {
		expectOneReason(t, name, "a.vue", sample.source, template.DialectVue, "a11y-media-autoplay", sample.contextual)
	}
}

func TestPageOfMacApp(t *testing.T) {
	const page = `<meta name="viewport" content="width=device-width, user-scalable=no">`
	const controller = `import Cocoa
var webView: WKWebView!
let url = Bundle.main.url(forResource: "Main", withExtension: "html")!
webView.loadFileURL(url, allowingReadAccessTo: url)`
	change := func(old, replacement string) string { return strings.Replace(controller, old, replacement, 1) }
	for name, sample := range map[string]struct {
		controller string
		contextual bool
	}{
		"mac app":    {controller, true},
		"iOS app":    {change("Cocoa", "UIKit"), false},
		"both":       {"import UIKit\n" + controller, false},
		"other page": {change(`"Main"`, `"Help"`), false},
		"browser":    {change("webView.loadFileURL(url, allowingReadAccessTo: url)", "NSWorkspace.shared.open(url)"), false},
		"commented":  {change("let url", "// let url"), false},
		"shared":     {"#if os(iOS)\n#endif\n" + controller, false},
		"none":       {"", false},
	} {
		files := map[string]string{"/app/ViewController.swift": sample.controller}
		got := reasonInProject("/app/Resources/Base.lproj/Main.html", page, files, "a11y-viewport-zoom-disabled")
		if (got != "") != sample.contextual {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func reasonInProject(path, source string, files map[string]string, ruleID string) string {
	return reasonFor(template.TemplateDocument(path, source, template.DialectHTML, nil), files, ruleID)
}

func reasonFor(document *template.MarkupDocument, files map[string]string, ruleID string) string {
	for _, finding := range CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
		if finding.RuleID() == ruleID {
			return finding.String("contextualReason")
		}
	}
	panic("no " + ruleID + " finding in " + document.File)
}
