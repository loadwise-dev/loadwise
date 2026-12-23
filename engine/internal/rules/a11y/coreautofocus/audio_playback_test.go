package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestAudioPlaybackChoice(t *testing.T) {
	const source = `class Player {
  load = url => { this.media.current.src = url; this.media.current.play() };
  change = async () => {
    if (paused) { await this.media.current.play(); update(false); }
    else { await this.media.current.pause(); update(true); }
  };
  render() { return <audio autoPlay ref={this.media} controls={false}/> }
}`
	for _, test := range []struct {
		from, to   string
		contextual bool
	}{
		{"", "", true},
		{"<audio ", `<audio src="/intro.mp3" `, false},
		{"/>", `><source src="/intro.mp3"/></audio>`, false},
		{"this.media.current.src", "this.other.current.src", false},
		{"this.media.current.pause()", "this.other.current.pause()", false},
		{"await this.media.current.pause()", "log('this.media.current.pause()')", false},
		{"await this.media.current.play()", "this.media.current.play()", true},
		{"change = async", "} class Other { change = async", false},
		{"load = url =>", "componentDidMount()", false},
		{"load = url =>", "componentDidMount = () =>", false},
		{"load = url =>", "componentDidUpdate = () =>", false},
		{"load = url =>", "static load = url =>", false},
	} {
		markup := strings.Replace(source, test.from, test.to, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/player.tsx", Path: "/r/player.tsx"}, markup, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "player.tsx")
		var count int
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-media-autoplay" {
				count++
				if _, found := finding.Get("contextualReason"); found != test.contextual {
					t.Errorf("replacement %q: contextual=%v, want %v", test.to, found, test.contextual)
				}
			}
		}
		if count != 1 {
			t.Errorf("replacement %q: got %d autoplay findings", test.to, count)
		}
	}
}
