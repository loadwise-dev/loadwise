package replay

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// unkeyedVariables are the environment variables that never reach a check's output: the shell's bookkeeping and the
// file the engine appends its timings to, and what names the terminal's editor, which only the editor setup hint reads
// (checkrun/editor_hint.go): a replay words that hint again. Every other variable is part of the key, because a variable this list does
// not know costs a rescan when it changes, while a relevant variable left out would replay a stale result.
var unkeyedVariables = map[string]bool{
	"_":                      true,
	"OLDPWD":                 true,
	"PWD":                    true,
	"SHLVL":                  true,
	"LOADWISE_CHECK_TIMINGS": true,

	"INSIDE_EMACS":            true,
	"NVIM":                    true,
	"TERMINAL_EMULATOR":       true,
	"TERM_PROGRAM":            true,
	"VIM_TERMINAL":            true,
	"VSCODE_GIT_ASKPASS_MAIN": true,
	"VSCODE_GIT_ASKPASS_NODE": true,
	"__CFBUNDLEIDENTIFIER":    true,
	"__CFBundleIdentifier":    true,
}

// launcherRequestVariable names a file the Node launcher makes anew for each run that could ask it for something
// (checkrun/launcher.go). The check only writes there, on a replay too, so only whether it is set reaches the result.
const launcherRequestVariable = "LOADWISE_LAUNCHER_REQUEST"

// presenceVariables are read only as "set or not" (isAgentSession of checkrun and system.TerminalStyle), and an
// agent gives them a new value on every call.
var presenceVariables = map[string]bool{
	"CODEX_TOOL_CALL_ID": true,
	"CODEX_THREAD_ID":    true,
}

func writeField(digest hash.Hash, value string) {
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], uint64(len(value)))
	digest.Write(length[:])
	digest.Write([]byte(value))
}

// keyedEnvironment is the environment a key covers, sorted.
func keyedEnvironment(environment []string) []string {
	keyed := make([]string, 0, len(environment))
	for _, variable := range environment {
		name, value, _ := strings.Cut(variable, "=")
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		switch {
		case unkeyedVariables[name]:
			continue
		case name == launcherRequestVariable && value != "", presenceVariables[name] && surelyNotBlank(value):
			value = "set"
		}
		keyed = append(keyed, name+"="+value)
	}
	sort.Strings(keyed)
	return keyed
}

// surelyNotBlank reports whether a value is one that JavaScript's trim leaves non-empty: only printable ASCII
// without a space. Any other value keeps its own text in the key.
func surelyNotBlank(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] <= ' ' || value[index] > '~' {
			return false
		}
	}
	return true
}

// keyOf names the stored result of a check: the engine build, where and how the check was started, its whole
// environment and its terminal. Everything else a result depends on is in its manifest.
func keyOf(check Check) ([digestSize]byte, error) {
	var key [digestSize]byte
	executable, err := os.Executable()
	if err != nil {
		return key, err
	}
	// The engine is identified by its file's stamp: a rebuilt or reinstalled binary is a new file.
	real, err := nativepath.Realpath(executable)
	if err != nil {
		return key, err
	}
	engine, err := newDisk().lookup(filepath.Dir(real), filepath.Base(real))
	if err != nil {
		return key, err
	}
	if engine == nil || engine.stamp.kind != kindFile {
		return key, unobservable(real, "stat")
	}
	digest := sha256.New()
	writeField(digest, entryMagic)
	writeField(digest, executable)
	writeField(digest, real)
	engine.stamp.write(digest)
	writeField(digest, check.PackageRoot)
	writeField(digest, check.Cwd)
	writeField(digest, strings.Join(check.Argv, "\x00"))
	writeField(digest, strings.Join(keyedEnvironment(os.Environ()), "\x00"))
	terminal := []byte{0, 0}
	columns := 0
	if check.StdoutTTY {
		terminal[0], columns = 1, check.StdoutColumns
	}
	if check.StderrTTY {
		terminal[1] = 1
	}
	digest.Write(terminal)
	var numbers [16]byte
	binary.LittleEndian.PutUint64(numbers[:], uint64(columns))
	binary.LittleEndian.PutUint64(numbers[8:], uint64(int64(os.Getuid())))
	digest.Write(numbers[:])
	digest.Sum(key[:0])
	return key, nil
}
