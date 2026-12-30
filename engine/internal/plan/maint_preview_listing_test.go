package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestAnUnreadableEntryStopsTheEngineFromPreviewing(t *testing.T) {
	for _, skipped := range []bool{false, true} {
		settings, err := lwconfig.Load(t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, options, err := lwconfig.MaintPayload(lwconfig.MaintPayloadInput{Settings: settings, Preview: true, InventorySkips: skipped})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "previewIdentifiers") == skipped {
			t.Errorf("inventory skips %v: options %s", skipped, encoded)
		}
	}
}

// Fix previews may search only a listing that names every file the project holds.
func TestPreviewsShareOnlyACompleteUnfilteredListing(t *testing.T) {
	const witnesses = `"identifierWitnesses":[["line",["app.ts"]]]`
	for name, test := range map[string]struct {
		config, result string
		shared         bool
	}{
		"a complete listing": {"", `{"findings":[],` + witnesses + `}`, true},
		"a skipped source":   {"", `{"findings":[],"skippedFiles":[{"file":"broken.ts","reason":"parse"}],` + witnesses + `}`, false},
		"an exclusion":       {`{"maintainability":{"exclude":["consumer.d.ts"]}}`, `{"findings":[],` + witnesses + `}`, false},
		"an ignore":          {`{"ignore":["consumer.d.ts"]}`, `{"findings":[],` + witnesses + `}`, false},
	} {
		root := t.TempDir()
		written := map[string]string{"app.ts": "export const app = 1;", "consumer.d.ts": "declare const line: string;"}
		if test.config != "" {
			written["loadwise.config.json"] = test.config
		}
		for file, source := range written {
			if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		getenv := func(string) string { return "" }
		check, err := lwconfig.ParseCommandLine([]string{"check"}, root, getenv)
		if err != nil {
			t.Fatal(err)
		}
		options := Options{
			Polyglot: func(PolyglotRequest) (PolyglotResult, error) {
				return PolyglotResult{Analysis: json.RawMessage(`{"findings":[]}`)}, nil
			},
			Engine: func(*protocol.Request) ([]*protocol.Reply, error) {
				return []*protocol.Reply{{Kind: "scan", Scan: "maint", Result: json.RawMessage(test.result)}}, nil
			},
		}
		scan := startMaint(options, check, root, files.NewWorkingTree(), getenv).scan.Wait()
		if scan.Err != nil || scan.Unsupported != "" {
			t.Fatalf("%s: %v %q", name, scan.Err, scan.Unsupported)
		}
		if (scan.ProjectFiles != nil) != test.shared || (scan.IdentifierWitnesses != nil) != test.shared {
			t.Errorf("%s: files %v, witnesses %v, want shared %v", name, scan.ProjectFiles, scan.IdentifierWitnesses, test.shared)
		}
		for _, key := range []string{"projectFiles", "identifierIndex", "identifierWitnesses"} {
			if scan.Report.Has(key) {
				t.Errorf("%s: the report holds %s", name, key)
			}
		}
	}
}
