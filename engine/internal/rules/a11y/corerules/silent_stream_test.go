package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestSilentCameraPreview(t *testing.T) {
	const view = `<template><video :srcObject="feed" autoplay></video></template>
<script setup>const { stream: feed } = useUserMedia({ constraints: { video: true } })</script>`
	change := func(old, replacement string) string { return strings.Replace(view, old, replacement, 1) }
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"camera only":   {view, true},
		"with sound":    {change("video: true", "video: true, audio: true"), false},
		"unknown feed":  {change("useUserMedia(", "openRemoteCall("), false},
		"audio mention": {change("<video ", "<!-- audio is off --><video "), false},
		"file playback": {change(`:srcObject="feed"`, `src="talk.mp4"`), false},
		"source too":    {change(`:srcObject="feed"`, `:srcObject="feed" src="talk.mp4"`), false},
		"no request":    {change("useUserMedia({ constraints: { video: true } })", "props"), false},
	} {
		document := template.TemplateDocument("Preview.vue", sample.source, template.DialectVue, nil)
		var reasons []string
		for _, finding := range CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-media-autoplay" {
				reasons = append(reasons, finding.String("contextualReason"))
			}
		}
		if len(reasons) != 1 || (reasons[0] != "") != sample.contextual {
			t.Errorf("%s: got reasons %q, want contextual=%v", name, reasons, sample.contextual)
		}
	}
}
