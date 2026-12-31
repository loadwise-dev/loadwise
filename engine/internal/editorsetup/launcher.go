package editorsetup

// The editors setup knows and how their command line is found.

import (
	"bufio"
	"errors"
	"fmt"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// Devin (formerly Windsurf) and Grok Build (formerly Cursor) keep their old product ids. `terminal` matches the
// environment evidence of an integrated terminal. Products are tested in table order, so a product whose evidence also
// matches another (Insiders and stable VS Code) comes first.
type product struct {
	name                          string
	folders, apps, exes, commands []string
	terminal                      *lazyregexp.Regexp
}

var products = []product{
	{"antigravity-ide", []string{"Antigravity IDE"}, []string{"Antigravity IDE.app"}, []string{"Antigravity IDE.exe"},
		[]string{"antigravity-ide"}, lazyregexp.MustCompile(`(?i)antigravity[ -]ide`)},
	{"cursor", []string{"cursor"}, []string{"Cursor.app"}, []string{"Cursor.exe"}, []string{"cursor", "grok-build"},
		lazyregexp.MustCompile(`(?i)cursor|grok-build`)},
	// Match Devin's product files, not a bare "devin" that could be a user name.
	{"windsurf", []string{"Devin", "Windsurf"}, []string{"Devin.app", "Windsurf.app"}, []string{"Devin.exe", "Windsurf.exe"},
		[]string{"devin-desktop", "windsurf"}, lazyregexp.MustCompile(`(?i)windsurf|devin-desktop|devin\.(?:exe|app)|/devin/resources/|^devin$`)},
	{"trae", []string{"Trae"}, []string{"Trae.app"}, []string{"Trae.exe"}, []string{"trae"},
		lazyregexp.MustCompile(`(?i)trae\.(?:exe|app)|[/\\]trae[/\\]resources[/\\]|com\.trae\.`)},
	{"qoder", []string{"Qoder IDE", "Qoder"}, []string{"Qoder.app"}, []string{"Qoder IDE.exe", "Qoder.exe"}, []string{"qoder"},
		lazyregexp.MustCompile(`(?i)qoder(?: ide)?\.(?:exe|app)|[/\\]qoder(?: ide)?[/\\]resources[/\\]|com\.qoder\.`)},
	{"kiro", []string{"Kiro"}, []string{"Kiro.app"}, []string{"Kiro.exe"}, []string{"kiro"},
		lazyregexp.MustCompile(`(?i)kiro\.(?:exe|app)|[/\\]kiro[/\\]resources[/\\]`)},
	{"positron", []string{"Positron"}, []string{"Positron.app"}, []string{"Positron.exe"}, []string{"positron"},
		lazyregexp.MustCompile(`(?i)positron\.(?:exe|app)|[/\\]positron[/\\]resources[/\\]`)},
	{"code-insiders", []string{"Microsoft VS Code Insiders"}, []string{"Visual Studio Code - Insiders.app"},
		[]string{"Code - Insiders.exe"}, []string{"code-insiders"}, lazyregexp.MustCompile(`(?i)code[ -]+insiders|vscodeinsiders`)},
	{"codium", []string{"VSCodium"}, []string{"VSCodium.app"}, []string{"VSCodium.exe"}, []string{"codium"},
		lazyregexp.MustCompile(`(?i)vscodium|com\.vscodium\.codium|[/\\]codium[/\\]|^codium$`)},
	{"code", []string{"Microsoft VS Code"}, []string{"Visual Studio Code.app"}, []string{"Code.exe"}, []string{"code"},
		lazyregexp.MustCompile(`(?i)visual studio code|microsoft vs code|com\.microsoft\.vscode|[/\\]code(?:\.exe|[/\\]resources)`)},
}

var productAliases = map[string]string{"devin": "windsurf", "grok-build": "cursor"}

const (
	extensionID = "loadwise.loadwise"
	// Earlier releases shipped the desktop extension under the maintainer's personal publisher.
	legacyExtensionID = "IbrahimHafez1.loadwise"
)

type editorLauncher struct {
	product    string
	executable string
	args       []string
}

func productNamed(name string) (product, bool) {
	index := slices.IndexFunc(products, func(known product) bool { return known.name == name })
	if index < 0 {
		return product{}, false
	}
	return products[index], true
}

func isProduct(name string) bool {
	_, known := productNamed(name)
	return known
}

// canonicalEditor maps editor names that alias a product, such as `devin` for the renamed Windsurf.
func canonicalEditor(name string) string {
	if canonical, aliased := productAliases[name]; aliased {
		return canonical
	}
	return name
}

func vsixEditorList() string {
	names := make([]string, len(products))
	for index, known := range products {
		names[index] = known.name
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// npm prepends dependency launchers to PATH. They must not shadow an installed editor.
func dependencyPath(file string) bool {
	return slices.Contains(strings.Split(strings.ToLower(filepath.Clean(file)), string(filepath.Separator)), "node_modules")
}

func pathDirectories() []string {
	return slices.DeleteFunc(absolutePathEntries(), dependencyPath)
}

func launcherFile(file string) bool {
	if dependencyPath(file) || !accessibleFile(file, true) {
		return false
	}
	real, err := realpath(file)
	return err == nil && !dependencyPath(real)
}

// launcherScript is "" for a locked Windows shim, which should not hide a later installation on PATH.
func launcherScript(file string) string {
	content, err := observed.ReadFile(file)
	if err != nil {
		return ""
	}
	return string(content)
}

type binDirectory struct {
	directory string
	commands  []string
}

// hostSystem is a variable so that a test can look through the macOS bundles.
var hostSystem = runtime.GOOS

func binDirectories(known product) []binDirectory {
	found := []binDirectory{}
	for _, directory := range pathDirectories() {
		found = append(found, binDirectory{directory, known.commands})
	}
	if runtime.GOOS == "windows" {
		bases := []string{absoluteSetting("LOCALAPPDATA"), absoluteSetting("ProgramFiles"), absoluteSetting("ProgramFiles(x86)")}
		if bases[0] != "" {
			bases[0] = filepath.Join(bases[0], "Programs")
		}
		for _, base := range bases {
			if base == "" {
				continue
			}
			for _, folder := range known.folders {
				found = append(found, binDirectory{filepath.Join(base, folder, "bin"), known.commands},
					binDirectory{filepath.Join(base, folder, "resources", "app", "bin"), known.commands})
			}
		}
	}
	if hostSystem == "darwin" {
		// The macOS Insiders bundle ships `bin/code`. Only that product's own bundle may use the stable name, because
		// on PATH `code` would be stable VS Code.
		commands := known.commands
		if known.name == "code-insiders" {
			commands = []string{"code"}
		}
		for _, base := range []string{"/Applications", filepath.Join(homeDirectory(), "Applications")} {
			for _, app := range known.apps {
				found = append(found, binDirectory{filepath.Join(base, app, "Contents", "Resources", "app", "bin"), commands})
			}
		}
	}
	return found
}

var (
	qoderBridge = lazyregexp.MustCompile(`(?im)^set "BRIDGE_NATIVE=%~dp0code\.cmd"\r?$`)
	// Windows distributions may move the CLI under a build hash.
	launchLine = lazyregexp.MustCompile(`(?im)^"%~dp0((?:\.\.\\){1,3}[^"\\]+\.exe)"\s+"%~dp0((?:\.\.\\){1,3}(?:[\da-f]+\\)?(?:resources\\app\\)?out\\cli\.js)"(?:\s|$)`)
)

func launcherFromFile(known product, directory, file string) (editorLauncher, bool) {
	none := editorLauncher{}
	if !launcherFile(file) {
		return none, false
	}
	if runtime.GOOS != "windows" {
		return editorLauncher{product: known.name, executable: file, args: []string{}}, true
	}
	source := launcherScript(file)
	if source == "" {
		return none, false
	}
	// Qoder IDE's bridge can dispatch to a user script. Read only its fixed sibling launcher, then validate the Qoder
	// executable below without executing either batch file.
	if known.name == "qoder" && qoderBridge.MatchString(source) {
		native := filepath.Join(directory, "code.cmd")
		if !launcherFile(native) {
			return none, false
		}
		if source = launcherScript(native); source == "" {
			return none, false
		}
	}
	// Read the official launcher's relative path, then execute Electron directly with an argument array.
	launch := launchLine.FindStringSubmatch(source)
	if launch == nil || !slices.ContainsFunc(known.exes, func(exe string) bool { return strings.EqualFold(exe, filepath.Base(launch[1])) }) {
		return none, false
	}
	executable, script := resolve(directory, launch[1]), resolve(directory, launch[2])
	if !launcherFile(executable) || !launcherFile(script) {
		return none, false
	}
	return editorLauncher{product: known.name, executable: executable, args: []string{script}}, true
}

func locate(known product) (editorLauncher, bool) {
	for _, directory := range binDirectories(known) {
		for _, command := range directory.commands {
			if runtime.GOOS == "windows" {
				command += ".cmd"
			}
			file := filepath.Join(directory.directory, command)
			if launcher, ok := launcherFromFile(known, directory.directory, file); ok {
				return launcher, true
			}
		}
	}
	return editorLauncher{}, false
}

func launcherOf(name string) (editorLauncher, error) {
	known, _ := productNamed(name)
	if launcher, ok := locate(known); ok {
		return launcher, nil
	}
	return editorLauncher{}, lwconfig.NewUsageError(fmt.Sprintf(
		"Cannot find the %s editor CLI (%s). Install the editor, add its bin directory to PATH, or choose another editor with --editor.",
		name, strings.Join(known.commands, " or ")))
}

var (
	bundleEvidence    = lazyregexp.MustCompile(`(?i)(?:^|/)([^/]+\.app)/Contents/`)
	resourcesEvidence = lazyregexp.MustCompile(`(?i)(?:^|/)([^/]+)/(?:[\da-f]+/)?resources/app/`)
)

// Electron and askpass scripts often have generic names. Keep the enclosing app or resources directory as evidence,
// but never search unrelated ancestors such as the user's home.
func terminalPathEvidence(value string) string {
	normalized := strings.ReplaceAll(value, `\`, "/")
	if bundle := bundleEvidence.FindStringSubmatch(normalized); bundle != nil {
		return bundle[1]
	}
	if resources := resourcesEvidence.FindStringSubmatch(normalized); resources != nil {
		return "/" + resources[1] + "/resources/"
	}
	if normalized = strings.TrimRight(normalized, "/"); normalized == "" {
		return ""
	}
	return path.Base(normalized)
}

func terminalProduct() string {
	// A known executable is stronger evidence than a product name in a parent directory.
	node := strings.ReplaceAll(os.Getenv("VSCODE_GIT_ASKPASS_NODE"), `\`, "/")
	executable := strings.ToLower(node[strings.LastIndex(node, "/")+1:])
	for _, known := range products {
		if slices.Contains(known.commands, executable) ||
			slices.ContainsFunc(known.exes, func(exe string) bool { return strings.ToLower(exe) == executable }) {
			return known.name
		}
	}
	// Every VS Code host sets TERM_PROGRAM=vscode, so that value alone names no product.
	for _, name := range []string{"VSCODE_GIT_ASKPASS_NODE", "VSCODE_GIT_ASKPASS_MAIN", "__CFBundleIdentifier", "TERM_PROGRAM"} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		evidence := terminalPathEvidence(value)
		for _, known := range products {
			if known.terminal.MatchString(evidence) {
				return known.name
			}
		}
	}
	return ""
}

func nativeTerminal() string {
	switch {
	case os.Getenv("NVIM") != "":
		return "nvim"
	case os.Getenv("VIM_TERMINAL") != "":
		return "vim"
	case os.Getenv("INSIDE_EMACS") != "":
		return "emacs"
	case strings.ToLower(os.Getenv("TERM_PROGRAM")) == "zed":
		return "zed"
	case os.Getenv("TERMINAL_EMULATOR") == "JetBrains-JediTerm":
		return "jetbrains"
	}
	return ""
}

// identifiedTerminal: a generic TERM_PROGRAM=vscode is shared by forks and cannot identify the host.
func identifiedTerminal() string { return firstNonEmpty(nativeTerminal(), terminalProduct()) }

func editorFromTerminal() string {
	if identified := identifiedTerminal(); identified != "" {
		return identified
	}
	if os.Getenv("TERM_PROGRAM") == "vscode" {
		return "code"
	}
	return ""
}

var nativeCommands = []struct {
	editor   string
	commands []string
}{
	{"nvim", []string{"nvim"}},
	{"helix", []string{"hx", "helix"}},
	{"vim", []string{"vim", "gvim"}},
	{"emacs", []string{"emacs", "emacsclient"}},
	{"jetbrains", strings.Fields("idea idea64 pycharm pycharm64 webstorm webstorm64 goland goland64 clion clion64 rider rider64 rustrover rustrover64 rubymine rubymine64 phpstorm phpstorm64 datagrip datagrip64 studio studio64")},
	{"zed", []string{"zed"}},
	{"sublime", []string{"subl", "sublime_text"}},
}

func hasNativeExecutable(command string, directories []string) bool {
	suffixes := []string{""}
	if runtime.GOOS == "windows" {
		suffixes = []string{".exe", ".cmd", ".bat"}
	}
	return slices.ContainsFunc(directories, func(directory string) bool {
		return slices.ContainsFunc(suffixes, func(suffix string) bool { return launcherFile(filepath.Join(directory, command+suffix)) })
	})
}

func (env *Env) chooseEditor(available []string) (string, error) {
	names := strings.Join(available, ", ")
	if !env.Interactive {
		return "", errors.New("Choose one of the detected editors with --editor: " + names + ". See loadwise editor --help for all integrations.")
	}
	choices := make([]string, len(available))
	for index, name := range available {
		choices[index] = strconv.Itoa(index+1) + ") " + name
	}
	fmt.Fprintf(env.Stdout, "Install Loadwise in which editor? %s\nEnter a name or number: ", strings.Join(choices, "  "))
	line, err := bufio.NewReader(env.Stdin).ReadString('\n')
	if err == nil || line != "" {
		answer := strings.ToLower(strings.TrimSpace(line))
		for index, name := range available {
			if answer == name || answer == strconv.Itoa(index+1) {
				return name, nil
			}
		}
	}
	return "", errors.New("Invalid editor selection. Use --editor with one of: " + names + ".")
}

func (env *Env) detectEditor(vsixOnly bool) (string, error) {
	preferred := terminalProduct()
	if !vsixOnly {
		preferred = firstNonEmpty(nativeTerminal(), preferred)
	}
	if preferred != "" {
		return preferred, nil
	}
	available := []string{}
	for _, known := range products {
		if _, ok := locate(known); ok {
			available = append(available, known.name)
		}
	}
	if !vsixOnly {
		directories := pathDirectories()
		for _, native := range nativeCommands {
			if slices.ContainsFunc(native.commands, func(command string) bool { return hasNativeExecutable(command, directories) }) {
				available = append(available, native.editor)
			}
		}
	}
	switch len(available) {
	case 1:
		return available[0], nil
	case 0:
		return "", errors.New("--editor must be supplied when no supported editor is detected. See loadwise editor --help for the full --editor list.")
	}
	return env.chooseEditor(available)
}
