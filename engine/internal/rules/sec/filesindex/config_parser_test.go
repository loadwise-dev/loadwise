package filesindex

import (
	"strings"
	"testing"
)

func TestJenkinsfileQuotedAndUnquotedComments(t *testing.T) {
	const source = "// heading\necho /* note */ 'a // b' // trailing\necho \"/* literal */\""
	tokens := tokenizeJenkinsfile(source)
	if len(tokens) != 6 || tokens[0].kind != "newline" || tokens[3].kind != "newline" {
		t.Fatalf("unexpected tokens: %v", tokens)
	}
	for index, literal := range []string{"a // b", "/* literal */"} {
		command, argument := tokens[1+index*3], tokens[2+index*3]
		if command.text != "echo" || argument.kind != "string" || argument.text != literal ||
			argument.offset != strings.Index(source, literal)-1 {
			t.Errorf("unexpected echo tokens: %v %v", command, argument)
		}
	}
}

func TestDockerfileCommentsWithinContinuation(t *testing.T) {
	const source = "RUN echo \\\n# ignored\n  '# first'\n# heading\nWORKDIR /site"
	instructions := logicalInstructions(source)
	if len(instructions) != 2 {
		t.Fatalf("got %d instructions, want two", len(instructions))
	}
	first, second := instructions[0], instructions[1]
	if first.line != 1 || first.name != "RUN" || strings.Join(strings.Fields(first.args), " ") != "echo '# first'" {
		t.Fatalf("continued instruction: %v", first)
	}
	if second.line != 5 || second.name != "WORKDIR" || second.args != "/site" {
		t.Fatalf("following instruction: %v", second)
	}
}
