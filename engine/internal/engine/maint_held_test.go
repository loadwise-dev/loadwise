package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

const heldAnalysis = `{"findings":[{"file":"other.py","line":1,"column":1,"ruleId":"example","message":"example"}],"languageCounts":{},"unparsable":[{"file":"other.py","parseError":"other.py:1:1 broken"}]}`

func TestMaintHeldPolyglotMatchesCarriedAnalysis(t *testing.T) {
	root := t.TempDir()
	for file, source := range map[string]string{"app.ts": "export const app = 1;", "other.py": "print(1)"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, changed := range [][]string{nil, {"other.py"}} {
		payload := map[string]any{"root": root, "languages": map[string]string{".py": "Python"},
			"inventory": []string{"app.ts", "other.py"}, "changedFiles": changed,
			"polyglot": json.RawMessage(heldAnalysis)}
		scan := func(session *Session) *protocol.Reply {
			encoded, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			replies, err := session.Run(&protocol.Request{Version: protocol.Version, CurrentDirectory: root,
				Scans: []protocol.ScanRequest{{Kind: "maint", Payload: encoded}}})
			if err != nil {
				t.Fatal(err)
			}
			for _, reply := range replies {
				if reply.Scan == "maint" {
					return reply
				}
			}
			t.Fatal("no maint reply")
			return nil
		}
		carried := scan(NewSession())

		payload["polyglot"] = json.RawMessage(`{"findings":[]}`)
		payload["polyglotToken"] = "first"
		session := NewSession()
		awaited := 0
		session.HoldPolyglot("first", func() (json.RawMessage, bool) {
			awaited++
			return json.RawMessage(heldAnalysis), true
		})
		held := scan(session)
		if carried.Kind != "scan" || string(held.Result) != string(carried.Result) || awaited != 1 {
			t.Fatalf("changed %v, awaited %d: carried %+v %s, held %+v %s", changed, awaited, carried, carried.Result, held, held.Result)
		}

		session.HoldPolyglot("first", func() (json.RawMessage, bool) { return nil, false })
		if failed := scan(session); failed.Kind != "error" {
			t.Fatalf("a failed analysis: %+v", failed)
		}
		if unknown := scan(NewSession()); unknown.Kind != "error" {
			t.Fatalf("an unheld token: %+v", unknown)
		}
	}
}
