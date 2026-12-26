package corerules

import (
	"strings"
	"testing"
)

func TestPeerVideoAutoplay(t *testing.T) {
	const preview = `<div><video id="local-feed" autoplay muted></video></div>`
	const remote = `<div><video id="remote-feed" autoplay></video></div>`
	const hangUp = `<button id="hang-up">Leave</button>`
	const call = preview + remote + hangUp
	const other = `<video autoplay id="intro"></video>`
	for _, test := range []struct {
		name       string
		content    string
		contextual bool
	}{
		{"call", call, true},
		{"linked control", preview + remote + `<div><a href="#" id="end-call" style="min-width:4rem">Leave</a></div>`, true},
		{"call footer", preview + remote + `<div><button id="end-call-button" href="#">Leave</button></div>`, true},
		{"reversed IDs", strings.NewReplacer("local-feed", "camera_local", "remote-feed", "camera_remote").Replace(call), true},
		{"ordinary player", other, false},
		{"other player in call", other + call, false},
		{"no preview", remote + hangUp, false},
		{"no hangup", preview + remote, false},
		{"unrelated control", preview + remote + `<button id="mute">Mute</button>`, false},
		{"disabled hangup", strings.Replace(call, "<button", "<button disabled", 1), false},
		{"hidden hangup", preview + remote + "<div hidden>" + hangUp + "</div>", false},
		{"other section", preview + remote + "</section><section>" + hangUp, false},
		{"unrelated link", preview + remote + `<a href="/help" id="end-call-help">Help</a>`, false},
		{"other preview", strings.Replace(call, "local-feed", "local-movie", 1), false},
		{"duplicate preview", preview + call, false},
		{"unmuted preview", remote + strings.Replace(preview, " muted", "", 1) + hangUp, false},
		{"preview source", strings.Replace(call, "muted", `muted src="demo.mp4"`, 1), false},
		{"source object", strings.Replace(call, "autoplay>", `autoplay srcobject="other">`, 1), false},
		{"src", strings.Replace(call, "autoplay>", `autoplay src="promo.mp4">`, 1), false},
		{"source", strings.Replace(call, "autoplay>", `autoplay><source src="promo.mp4">`, 1), false},
		{"audio", strings.ReplaceAll(call, "video", "audio"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			page := "<html><body><section>" + test.content + "</section></body></html>"
			result := outcomeOf("page.html", page, "a11y-media-autoplay")
			if result == "none" || (result != "shown") != test.contextual {
				t.Fatalf("expected contextual=%v, got %q", test.contextual, result)
			}
		})
	}
}
