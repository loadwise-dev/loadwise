package analysismodule

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMarkdownReferencesAcrossFences(t *testing.T) {
	doc := "Instructions\r\n~~~sh\r\nnode first.js\r\ncd subdir\r\nnode ignored.js\r\n~~~\r\nRun `node last.js`"
	files := vfstest.FromMap(map[string]string{"/proj/README.md": doc}, true)
	known := jskit.NewSet("first.js", "ignored.js", "last.js")
	found := operatorReferences(files, "/proj", []string{"README.md"}, known, 1)
	if got := found.Commands.Values(); !slices.Equal(got, []string{"first.js", "last.js"}) {
		t.Fatalf("unexpected Markdown commands %v", got)
	}
}

func TestMarkdownScriptCandidatesMatchUnfilteredSpans(t *testing.T) {
	known := jskit.NewSet[string]()
	var lines []string
	for _, extension := range []string{"js", "jsx", "ts", "tsx", "mjs", "mjsx", "mts", "mtsx", "cjs", "cjsx", "cts", "ctsx", "JS", "json", "md"} {
		name := "tools/build." + extension
		known.Add(name)
		lines = append(lines, "See `"+name+"` and `$ node './"+name+"' --dry-run`.")
	}
	known.Add("tools/run")
	lines = append(lines, "See `tools/run`, `node tools/run`, `1.0.3` and `not a command`",
		"`node tools/build.j", "s`", "`node tools/build.\\js`", "日本語 `node \"tools/build.ts\"`")
	// Use the unfiltered tokenizers as the oracle, including rejected paths.
	wantCommands, wantMentions := jskit.NewSet[string](), jskit.NewSet[string]()
	for _, line := range lines {
		for _, match := range inlineCodeSpan.All(line) {
			span, _ := match.Group(1)
			target, invoked, _ := spanTarget(span, false)
			if file, ok := localScript(target, ".", known); ok {
				if invoked {
					wantCommands.Add(file)
				} else {
					wantMentions.Add(file)
				}
			}
		}
	}
	for _, separator := range []string{"\n", "\r\n"} {
		commands, mentions := jskit.NewSet[string](), jskit.NewSet[string]()
		collectMarkdown(strings.Join(lines, separator), ".", known, commands, mentions)
		if !slices.Equal(commands.Values(), wantCommands.Values()) || !slices.Equal(mentions.Values(), wantMentions.Values()) {
			t.Errorf("separator %q: commands %v, mentions %v, want %v and %v", separator, commands.Values(), mentions.Values(), wantCommands.Values(), wantMentions.Values())
		}
	}
}

func TestMarkdownFenceMatchesUnfilteredDelimiter(t *testing.T) {
	for _, indent := range []string{"", " ", "   ", "    ", "\t", "text "} {
		for _, marker := range []string{"``", "```", "~~~~~", "~~~", "~~", "~`~"} {
			line := indent + marker + "sh"
			got, want := markdownFence(line), fenceDelimiter.Exec(line)
			if (got == nil) != (want == nil) || got != nil && !slices.Equal(got.Groups, want.Groups) {
				t.Errorf("fence mismatch on %q", line)
			}
		}
	}
}

func TestMarkdownControlLinesWithoutScriptNames(t *testing.T) {
	known := jskit.NewSet("ignored.js", "entry.mts", "later.tsx")
	for _, stop := range []string{"cd child", "echo ok && pushd child", "cat <<EOF", "Set-Location child"} {
		text := "   ````sh\nnode 'entry.mts'\n" + stop + "\nnode ignored.js\n````\n~~~other\n`node ignored.js`\n~~~\n`node later.tsx`"
		commands := jskit.NewSet[string]()
		collectMarkdown(text, ".", known, commands, jskit.NewSet[string]())
		if got := commands.Values(); !slices.Equal(got, []string{"entry.mts", "later.tsx"}) {
			t.Errorf("after %q: commands %v", stop, got)
		}
	}
}

func TestOperatorReferencesKeepInventoryOrderAcrossWorkers(t *testing.T) {
	files := map[string]string{"/proj/Dockerfile": `CMD ["node", "tools/run0.js"]`}
	inventory := []string{"Dockerfile"}
	scripts := []string{}
	want := []string{}
	for index := range 40 {
		script := fmt.Sprintf("tools/run%d.js", index)
		document := fmt.Sprintf("docs%02d.md", index)
		files["/proj/"+document] = "Run `node " + script + "`."
		inventory = append(inventory, document)
		scripts = append(scripts, script)
		want = append(want, script)
	}
	got := operatorReferences(vfstest.FromMap(files, true), "/proj", inventory, jskit.NewSet(scripts...), 8)
	if !slices.Equal(got.Commands.Values(), want) {
		t.Fatalf("commands = %v, want %v", got.Commands.Values(), want)
	}
}

func TestForEachInParallelReportsTheFirstFailureInOrder(t *testing.T) {
	defer func() {
		if failure := recover(); failure != 3 {
			t.Fatalf("recovered %v, want 3", failure)
		}
	}()
	forEachInParallel(20, 4, func(index int) {
		if index >= 3 {
			panic(index)
		}
	})
}
