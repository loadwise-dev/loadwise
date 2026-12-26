package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestProgramSkipsUnreadableInputAndKeepsSiblings(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first.tsx")
	gone := filepath.Join(root, "gone.ts")
	last := filepath.Join(root, "last.tsx")
	for _, path := range []string{first, last} {
		if err := os.WriteFile(path, []byte(`export const View = () => <img src="x.png" />`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{first, gone, last}
	request := &protocol.Request{
		Version: protocol.Version, CurrentDirectory: root, Pillars: []string{"accessibility"},
		Jobs: []protocol.Job{{
			Roots: paths, Inputs: append(paths, gone),
			Settings: map[string]json.RawMessage{"jsx": json.RawMessage(`"react-jsx"`)},
		}},
	}
	replies := runReplies(t, request)
	out := replies[1].Outcome
	if out == nil {
		t.Fatalf("lost outcome: %s", replies[1].Message)
	}
	if len(out.Scanned) != 2 || filepath.Base(out.Scanned[0]) != "first.tsx" || filepath.Base(out.Scanned[1]) != "last.tsx" {
		t.Fatalf("scanned %v", out.Scanned)
	}
	if len(out.Groups) != 2 || len(out.Groups[0].Findings) == 0 || len(out.Groups[1].Findings) == 0 {
		t.Fatalf("lost sibling findings: %v", out.Groups)
	}
	if len(out.SkippedFiles) != 1 || filepath.Base(out.SkippedFiles[0].File) != "gone.ts" || !strings.Contains(out.SkippedFiles[0].Reason, "ENOENT") {
		t.Fatalf("skips %v", out.SkippedFiles)
	}
}

func TestProgramSkipsUnreadableInputsOnly(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input.ts")
	unrelated := filepath.Join(root, "other.ts")
	reply := runReplies(t, &protocol.Request{
		Version: protocol.Version, CurrentDirectory: root,
		Jobs: []protocol.Job{{Roots: []string{input, unrelated}, Inputs: []string{input}}},
	})[1]
	if reply.Outcome != nil || !strings.Contains(reply.Message, "other.ts") || strings.Contains(reply.Message, "input.ts") {
		t.Fatalf("unrelated diagnostics must remain fatal: %s", reply.Message)
	}
}
