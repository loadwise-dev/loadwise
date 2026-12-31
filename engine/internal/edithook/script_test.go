package edithook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Claude-style hosts take exit code 2 for a refused edit, which is also the code of a crashed Go program.
func TestTheHookScriptExitsZeroWhenTheEngineFails(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is not installed")
	}
	script, err := os.ReadFile("../../../agent/hooks/check-edited-file.mjs")
	if err != nil {
		t.Fatal(err)
	}
	install, session := t.TempDir(), t.TempDir()
	writeFile(t, install, "package.json", `{"type":"module"}`)
	writeFile(t, install, "agent/hooks/check-edited-file.mjs", string(script))
	writeFile(t, install, "dist/lib/shared/system/engine-binary.js", "export const resolveEngineBinary = () => process.execPath;\n")
	// The script starts Node as the engine, which runs its first argument as a file of the session folder.
	writeFile(t, session, "agent-edit-hook", "process.exit(2);\n")
	command := exec.Command(node, filepath.Join(install, "agent/hooks/check-edited-file.mjs"), "claude")
	command.Dir = session
	command.Env = append(os.Environ(), "LOADWISE_HOOK_DEBUG=1", "NODE_OPTIONS=")
	command.Stdin = strings.NewReader(`{"tool_input":{"file_path":"a.ts"}}`)
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "ended with an error") {
		t.Errorf("%v %s", err, output)
	}
}
