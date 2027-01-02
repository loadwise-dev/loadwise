package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestStaticDocumentEncodedIDReferences(t *testing.T) {
	for _, test := range []struct {
		body                            string
		invalid, unlabelled, unnamedSVG int
	}{
		{`<input aria-labelledby="&#32;&Tab;">`, 0, 1, 0},
		{`<svg role="img" aria-labelledby="miss&#105;ng"></svg>`, 1, 0, 1},
		{`<span id="missing">Title</span><svg role="img" aria-labelledby="miss&#105;ng"></svg>`, 0, 0, 0},
		{`<span id="n&#97;me">Name</span><input aria-labelledby="name&#x20;absent">`, 1, 0, 0},
		{`<span id="&amp;#32;">Name</span><input aria-labelledby="&amp;#32;">`, 0, 0, 0},
		{`<label for="a&#98;">Name</label><input id="ab" aria-label="Name"><span id="a&#98;"></span>`, 1, 0, 0},
		{`<input aria-labelledby="&unknown;">`, 0, 0, 0},
		{`<script></script><input aria-labelledby="miss&#105;ng">`, 0, 0, 0},
	} {
		source := `<html lang="en"><body>` + test.body + `</body></html>`
		document := template.TemplateDocument("index.html", source, template.DialectHTML, nil)
		counts := map[string]int{}
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			counts[finding.RuleID()]++
		}
		if counts["a11y-invalid-id-reference"] != test.invalid || counts["a11y-missing-form-label"] != test.unlabelled ||
			counts["a11y-svg-image-missing-name"] != test.unnamedSVG {
			t.Errorf("%s: got %v, want %d invalid references, %d unlabelled controls, %d unnamed SVGs", test.body, counts, test.invalid, test.unlabelled, test.unnamedSVG)
		}
	}
}

func TestStaticCaptionTrackNeedsSource(t *testing.T) {
	for _, test := range []struct {
		tracks string
		review bool
	}{
		{`<track kind="captions">`, true},
		{`<track kind="subtitles" src="">`, true},
		{`<track src=" &#32;&Tab;">`, true},
		{`<track kind="metadata" src="info.vtt">`, true},
		{`<track kind="captions" src="en.vtt">`, false},
		{`<track kind="captions"><track kind="subtitles" src="en.vtt">`, false},
		{`<track src="en.vtt">`, false},
		{`<track src="&amp;#32;">`, false},
	} {
		source := `<video controls src="talk.mp4">` + test.tracks + `</video>`
		document := template.TemplateDocument("index.html", source, template.DialectHTML, nil)
		review := false
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-video-captions-review" {
				review = true
				if finding.String("contextualReason") == "" {
					t.Errorf("%s: caption review should stay contextual", test.tracks)
				}
			}
		}
		if review != test.review {
			t.Errorf("%s: caption review = %v, want %v", test.tracks, review, test.review)
		}
	}
}
