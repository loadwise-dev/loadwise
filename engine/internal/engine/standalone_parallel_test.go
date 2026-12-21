package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestStandaloneReplyKeepsRequestOrder(t *testing.T) {
	root := t.TempDir()
	var files []string
	for index := range 120 {
		name := filepath.ToSlash(filepath.Join(root, fmt.Sprintf("tool%03d.mjs", index)))
		source := fmt.Sprintf("export function load%d(text) { try { return JSON.parse(text) } catch (error) {} }\n", index)
		switch index % 5 {
		case 1:
			source = "export const broken = (\n"
		case 2:
			source = ""
		}
		if index%5 != 3 {
			if err := os.WriteFile(name, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		files = append(files, name)
	}
	reply := func(concurrency int) []protocol.StandaloneFile {
		request := &protocol.Request{
			Version:               protocol.Version,
			CurrentDirectory:      filepath.ToSlash(root),
			Standalone:            files,
			ReadStandaloneSources: true,
			Concurrency:           concurrency,
		}
		run := &scanRun{request: request, fs: newDiskScanFS()}
		run.scan = run.newScan(request, run.fs)
		return run.standaloneReply().Standalone
	}
	serial, parallel := reply(1), reply(16)
	if len(serial[0].Findings) == 0 || serial[1].Unparsed == nil || serial[3].Skipped == "" {
		t.Fatalf("the files do not exercise findings, syntax failures and skips: %+v", serial[:4])
	}
	if !reflect.DeepEqual(serial, parallel) {
		t.Fatal("checking standalone files side by side changed the reply")
	}
}
