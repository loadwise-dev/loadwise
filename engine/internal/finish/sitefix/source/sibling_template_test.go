package source_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// A relative HTML finding names a sibling component's template only from the folder of the loaded file.
func TestAngularSiblingTemplatesDeclineHtmlOnlyFixes(t *testing.T) {
	for _, test := range []struct{ rule, text string }{
		{"a11y-html-missing-lang", `<html xml:lang="en"><body>Welcome</body></html>`},
		{"a11y-media-autoplay", `<audio src="song.ogg" controls autoplay></audio>`},
	} {
		offered := func(files map[string]string) bool {
			files["card.html"] = test.text
			project := sourcetest.NewProject(t, nil, files)
			loader := sourcetest.NewDiskLoader(project.Folder)
			finding, err := jsv.Parse(`{"ruleId":"` + test.rule + `","file":"card.html","line":1,"column":1,"contextualReason":"Playback controls are present. Review whether the media should start by itself."}`)
			if err != nil {
				t.Fatal(err)
			}
			build := source.BuildersWith(source.Options{Cwd: project.Folder, FS: osvfs.FS()})[test.rule]
			return build(sitefix.Input{Finding: finding.(*jsv.Object), File: loader.Load("card.html"), Load: loader}) != nil
		}
		if !offered(map[string]string{}) {
			t.Errorf("%s: no fix without a component", test.rule)
		}
		if offered(map[string]string{"card.ts": `@Component({templateUrl: "./card.html"}) class Card {}`}) {
			t.Errorf("%s: fix offered for an Angular template", test.rule)
		}
	}
}
