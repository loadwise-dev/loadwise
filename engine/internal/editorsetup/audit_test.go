package editorsetup

// The remaining cases of the TypeScript tests of lib/editor, which imported the replaced modules.

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func server(directory, cli string) serverCommand {
	return serverCommand{command: filepath.Join(directory, "node"), cli: cli}
}

func quotedSlashes(file string) string { return `\"` + filepath.ToSlash(file) + `\"` }

func TestJetBrainsTemplate(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "IDE data", "loadwise")
	command := serverCommand{command: filepath.Join(root, "Node runtime", "node"), cli: filepath.Join(root, "Loadwise server", "loadwise.js")}
	file := filepath.Join(directory, "template.json")
	if err := writeJetBrainsTemplate(directory, command); err != nil {
		t.Fatal(err)
	}
	content := read(t, file)
	contains(t, content, `"id": "loadwise"`, `"default": "`+quotedSlashes(command.command)+" "+quotedSlashes(command.cli)+` lsp --stdio"`)
	template, ok := parseObject(content)
	if !ok {
		t.Fatal("not JSON")
	}
	languages := map[string]bool{}
	mappings, _ := template.Array("fileTypeMappings")
	compact := regexp.MustCompile(`\s+`).ReplaceAllString(content, "")
	for _, pair := range [][2]string{{"*.tsx", "typescriptreact"}, {"*.cs", "csharp"}, {"*.rs", "rust"}, {"*.sql", "sql"},
		{"*.prisma", "prisma"}, {"*.astro", "astro"}, {"*.yml", "yaml"}, {"Dockerfile", "dockerfile"}} {
		found := regexp.MustCompile(`"patterns":\[[^\]]*"` + regexp.QuoteMeta(pair[0]) + `"[^\]]*\]\},"languageId":"` + pair[1] + `"`)
		if !found.MatchString(compact) {
			t.Error(pair, "is not mapped")
		}
	}
	for _, list := range regexp.MustCompile(`"patterns":\[([^\]]*)\]`).FindAllStringSubmatch(compact, -1) {
		for _, pattern := range strings.Split(list[1], ",") {
			if languages[pattern] {
				t.Error(pattern, "is mapped twice")
			}
			languages[pattern] = true
		}
	}
	if len(mappings) == 0 || writeJetBrainsTemplate(directory, command) != nil || read(t, file) != content {
		t.Fatal("a rerun changes the template")
	}
}

func TestVimPlugin(t *testing.T) {
	directory := t.TempDir()
	command := server(filepath.Join(directory, "user's | node"), filepath.Join(directory, "language server.js"))
	vimrc := put(t, filepath.Join(directory, "vimrc"), "let g:my_settings = 1\n")
	file, err := writeVimPlugin(directory, command)
	if err != nil || file != filepath.Join(directory, "plugin", "loadwise.vim") {
		t.Fatal(file, err)
	}
	original := read(t, file)
	contains(t, original, "'sql'", "'prisma'", "'astro'", "'yaml'", "'dockerfile'", "autocmd User lsp_setup", "lsp#get_server_names()",
		"\n  let root = lsp#utils#find_nearest_parent_file_directory(lsp#utils#get_buffer_path(), ['loadwise.config.json', 'loadwise.config.jsonc',")
	serialized := regexp.MustCompile(`json_decode\('(.*)'\)`).FindStringSubmatch(original)
	quote := func(text string) string { return `"` + strings.ReplaceAll(text, `\`, `\\`) + `"` }
	wanted := "[" + quote(command.command) + "," + quote(command.cli) + `,"lsp","--stdio"]`
	if serialized == nil || strings.ReplaceAll(serialized[1], "''", "'") != wanted {
		t.Fatal("the command is not passed literally", serialized)
	}
	guard := strings.Join([]string{
		"  if has('win32unix')",
		"    let winpid = '/proc/' . getpid() . '/winpid'",
		"    if filereadable(winpid)",
		"      let pid = get(readfile(winpid, '', 1), 0, '')",
		"      if pid =~# '^[1-9][0-9]*$'",
		"        call add(command, '--clientProcessId=' . pid)",
		"      endif",
		"    endif",
		"  endif",
	}, "\n")
	registration := strings.Index(original, "  call lsp#register_server({")
	if registration < 0 || !strings.Contains(original[:registration], guard) ||
		strings.Contains(strings.Replace(original, guard, "", 1), "--clientProcessId=") ||
		!strings.Contains(original[registration:], "'cmd': command,") {
		t.Fatal("only MSYS Vim passes its Windows PID", original)
	}
	if _, err := writeVimPlugin(directory, command); err != nil || read(t, file) != original {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(original, "\n", "\r\n")
	put(t, file, crlf)
	if _, err := writeVimPlugin(directory, command); err != nil || read(t, file) != crlf {
		t.Fatal("a CRLF copy is left as it is", err)
	}
	command.cli = "new-server.js"
	if _, err := writeVimPlugin(directory, command); err != nil {
		t.Fatal(err)
	}
	updated := read(t, file)
	if !strings.Contains(updated, "new-server.js") || strings.Contains(strings.ReplaceAll(updated, "\r\n", ""), "\n") {
		t.Fatal("line endings are lost", updated)
	}
	for _, mine := range []string{original + "\" User customizations\n", "let g:my_settings = 1\n"} {
		put(t, file, mine)
		if _, err := writeVimPlugin(directory, command); err == nil || !strings.Contains(err.Error(), "user-managed") || read(t, file) != mine {
			t.Fatal("a user's plugin is replaced", err)
		}
	}
	put(t, file, original)
	beforeReplace = func(target string) { put(t, target, "mine") }
	defer func() { beforeReplace = func(string) {} }()
	if _, err := writeVimPlugin(directory, command); err == nil || !strings.Contains(err.Error(), "changed during setup") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Dir(file)); err != nil || len(entries) != 1 || read(t, file) != "mine" {
		t.Fatal("the staged copy stays", entries, err)
	}
	if read(t, vimrc) != "let g:my_settings = 1\n" {
		t.Fatal("the vimrc changed")
	}
}

func TestVimRefusesARelativeHome(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("HOME", "relative-home")
	t.Setenv("USERPROFILE", "relative-home")
	if directory, err := box.env.vimDirectory(); err == nil || !strings.Contains(err.Error(), "HOME must be an absolute path") {
		t.Fatal(directory, err)
	}
}

func TestNativeEditorFiles(t *testing.T) {
	box := newSandbox(t)
	config := filepath.Join(box.home, "my config dir")
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("APPDATA", config)
	t.Setenv("NVIM_APPNAME", "nvim-test")
	first := server(box.root, filepath.Join(box.root, "server v1", "loadwise.js"))
	second := server(box.root, filepath.Join(box.root, "server v2", "loadwise.js"))
	for _, editor := range []struct {
		name, file string
		expected   []string
	}{
		{"nvim", "nvim-test/plugin/loadwise.lua", []string{"vim.lsp.enable('loadwise')",
			"filetypes = { 'javascript', 'javascriptreact', 'typescript',", "'ruby', 'php', 'kotlin', 'c', 'cpp' }",
			"'sql', 'prisma', 'yaml', 'dockerfile'", "'astro'", "root_dir = function(bufnr, on_dir)",
			"if file == '' then return end",
			"local root = vim.fs.root(bufnr, { 'loadwise.config.json', 'loadwise.config.jsonc', 'tsconfig.json', 'jsconfig.json', 'package.json', 'Gemfile', '.git' })",
			"on_dir(root or vim.fs.dirname(file))"}},
		{"helix", "helix/languages.toml", []string{`language-servers = ["typescript-language-server", "loadwise"]`,
			"[language-server.astro-ls]", `["yaml-language-server", "ansible-language-server", "loadwise"]`}},
		{"emacs", "loadwise/loadwise-eglot.el", []string{"(defun loadwise-eglot ()", "eglot-current-server",
			"(let ((eglot-server-programs"}},
	} {
		file := filepath.Join(config, filepath.FromSlash(editor.file))
		setup := func(command serverCommand) string {
			text, err := setupNativeEditor(editor.name, command)
			if err != nil {
				t.Fatal(editor.name, err)
			}
			return text
		}
		contains(t, setup(first), "Configured ")
		contains(t, read(t, file), editor.expected...)
		if editor.name == "helix" {
			for _, language := range strings.Fields("sql prisma astro yaml dockerfile html vue svelte python go java c-sharp rust ruby php kotlin c cpp") {
				contains(t, read(t, file), `name = "`+language+"\"\nlanguage-servers = [")
			}
		}
		contains(t, setup(first), "Already configured")
		contains(t, setup(second), "Updated ")
		updated := read(t, file)
		contains(t, updated, "server v2")
		custom := updated + "\nuser changes\n"
		put(t, file, custom)
		contains(t, setup(first), "manual merge", "server v1")
		if read(t, file) != custom {
			t.Fatal(editor.name, "replaced a custom file")
		}
	}
}

func TestNvimProfileStaysInsideAnAbsoluteConfigFolder(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("XDG_CONFIG_HOME", "relative-editor-profile")
	t.Setenv("LOCALAPPDATA", "relative-local")
	directory, err := nvimConfigDirectory()
	if err != nil || !filepath.IsAbs(directory) || !strings.HasPrefix(directory, box.home) {
		t.Fatal("a relative setting is used", directory, err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(box.home, "config"))
	for _, profile := range []string{"../outside", `..\outside`, ".", ".."} {
		t.Setenv("NVIM_APPNAME", profile)
		if directory, err := nvimConfigDirectory(); err == nil || !strings.Contains(err.Error(), "NVIM_APPNAME") {
			t.Fatal(profile, directory, err)
		}
	}
}

func TestZedSettingsRepeatedAndEmptyObjects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	const off = `{ "loadwise": false }`
	for before, after := range map[string]string{
		`{ "auto_update_extensions": {} }`:                              `{ "auto_update_extensions": ` + off + ` }`,
		"\uFEFF// settings\n" + `{"auto_update_extensions": {}}`:        "\uFEFF// settings\n" + `{"auto_update_extensions": ` + off + `}`,
		`{ "auto_update_extensions": 1, "auto_update_extensions": {} }`: `{ "auto_update_extensions": 1, "auto_update_extensions": ` + off + ` }`,
	} {
		put(t, file, before)
		for _, status := range []string{"written", "unchanged"} {
			result, err := disableZedAutoUpdate(file, "loadwise")
			if err != nil || result.status != status || read(t, file) != after {
				t.Errorf("%q: %v %v %q", before, result, err, read(t, file))
			}
		}
	}
	for content, reason := range map[string]string{
		`{ "theme": `: "could not be parsed", "[]": "settings object", `{ "auto_update_extensions": true }`: "not an object",
		`{ "auto_update_extensions": { "loadwise": true } }`: `already sets "loadwise"`,
	} {
		put(t, file, content)
		result, err := disableZedAutoUpdate(file, "loadwise")
		if err != nil || result.status != "manual" || !strings.Contains(result.reason, reason) || read(t, file) != content {
			t.Errorf("%q: %+v %v", content, result, err)
		}
	}
}

func TestZedPrebuiltAndDevelopmentInstall(t *testing.T) {
	root := t.TempDir()
	paths := zedPaths{zed: filepath.Join(root, "Zed data"), packaged: filepath.Join(root, "package with space"),
		development: filepath.Join(root, "development"), settings: filepath.Join(root, "Zed config", "settings.json")}
	for _, file := range []string{"extension.toml", "Cargo.toml", "Cargo.lock", "LICENSE", "src/lib.rs"} {
		put(t, filepath.Join(paths.packaged, file), "packaged "+file)
	}
	registration := filepath.Join(paths.zed, "extensions", "work", "loadwise", "server.json")
	installed := filepath.Join(paths.zed, "extensions", "installed", "loadwise")
	text, err := setupZed(paths, server(root, "v1.js"))
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "zed: install dev extension", paths.development)
	contains(t, read(t, registration), "v1.js")
	if exists(installed) || exists(paths.settings) || read(t, filepath.Join(paths.development, "src", "lib.rs")) != "packaged src/lib.rs" {
		t.Fatal("without a module only the development copy is prepared")
	}
	if err := os.RemoveAll(paths.development); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(paths.packaged, "extension.wasm"), "\x00asm")
	for _, version := range []string{"v1.js", "v2.js"} {
		text, err = setupZed(paths, server(root, version))
		if err != nil {
			t.Fatal(err)
		}
		contains(t, text, installed)
		contains(t, read(t, registration), version)
		entries, err := os.ReadDir(installed)
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if err != nil || !slices.Equal(names, []string{"LICENSE", "extension.toml", "extension.wasm"}) ||
			read(t, filepath.Join(installed, "extension.wasm")) != "\x00asm" || exists(paths.development) {
			t.Fatal(names, err)
		}
	}
	contains(t, read(t, paths.settings), `"loadwise": false`)
}

func TestCheckoutStagesItsOwnEngine(t *testing.T) {
	box := newSandbox(t)
	checkout, installed := filepath.Join(box.root, "checkout"), filepath.Join(box.root, "installed")
	put(t, filepath.Join(checkout, "engine", "go.mod"), "module test")
	put(t, filepath.Join(installed, "package.json"), `{"name":"loadwise","version":"`+testVersion+`"}`)
	if err := box.env.stageCheckoutEngine(checkout, installed); err == nil || !strings.Contains(err.Error(), "build:engine") {
		t.Fatal(err)
	}
	built := put(t, filepath.Join(checkout, "engine", "bin", engineExecutable()), "build")
	t.Setenv("LOADWISE_ENGINE_BINARY", built)
	if err := box.env.stageCheckoutEngine(checkout, installed); err != nil {
		t.Fatal(err)
	}
	staged, found := box.env.engineBinary(installed, "", false)
	if !found || !strings.HasPrefix(staged, installed+string(filepath.Separator)) {
		t.Fatal("no engine of its own", staged)
	}
	if info, err := os.Stat(staged); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0) {
		t.Fatal("not executable", err)
	}
	put(t, built, "rebuilt")
	if read(t, staged) != "build" {
		t.Fatal("the staged engine follows the checkout")
	}
}

func TestSetupNeverHandsOutAnUnusableServer(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("npm_execpath", put(t, filepath.Join(box.root, "npm", "npm-cli.js"), "npm"))
	cli := box.env.serverCli()
	root := filepath.Dir(filepath.Dir(filepath.Dir(cli)))
	metadata := filepath.Join(root, "package.json")
	put(t, cli, "ready")
	put(t, metadata, `{"name":"loadwise","version":"0.0.1"}`)
	refused := func(reason string) {
		t.Helper()
		if command, err := box.env.ensureServer(); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatal(command, err)
		}
	}
	refused("missing or unreadable")
	put(t, filepath.Join(root, "dist", "bin", "go-check.js"), "ready")
	put(t, filepath.Join(root, "engine", "bin", engineExecutable()), "build")
	refused("version differs")
	put(t, metadata, `{"name":"loadwise","version":"`+testVersion+`"}`)
	if command, err := box.env.ensureServer(); err != nil || command.cli != cli {
		t.Fatal(command, err)
	}
	// A release can follow a source build with the same version and a different engine.
	put(t, filepath.Join(box.env.PackageRoot, "package.json"),
		`{"name":"loadwise","version":"`+testVersion+`","loadwiseEngine":{"sha256":{"test":"release"}}}`)
	refused("package is inconsistent")
}

func TestRegisteredServerFollowsPlatformPathCasing(t *testing.T) {
	box := newSandbox(t)
	cli := box.env.serverCli()
	for candidate, accepted := range map[string]bool{
		cli:          true,
		cli + ".old": false,
		strings.Replace(cli, "node_modules", "NODE_MODULES", 1): runtime.GOOS == "windows",
	} {
		if version, ok := box.env.serverVersionOf(candidate); ok != accepted || (ok && version != testVersion) {
			t.Error(candidate, version, ok)
		}
	}
}

func environmentOf(entries []string) map[string]string {
	named := map[string]string{}
	for _, entry := range entries {
		name, value, _ := strings.Cut(entry, "=")
		named[name] = value
	}
	return named
}

func TestChildEnvironments(t *testing.T) {
	newSandbox(t)
	passed := map[string]string{"HTTPS_PROXY": "http://proxy.example:8080", "no_proxy": "localhost", "npm_config_strict_ssl": "false"}
	window := map[string]string{"VSCODE_IPC_HOOK_CLI": "/run/vscode-ipc.sock", "WSL_INTEROP": "/run/WSL/1_interop"}
	for _, group := range []map[string]string{passed, window, {"VSCODE_GIT_IPC_AUTH_TOKEN": "placeholder", "DATABASE_URL": "placeholder"}} {
		for name, value := range group {
			t.Setenv(name, value)
		}
	}
	network, editor := environmentOf(networkEnvironment()), environmentOf(editorEnvironment())
	for name, value := range passed {
		// Windows names are case-insensitive, so no_proxy may come back under another casing.
		if network[name] != value && network[strings.ToUpper(name)] != value {
			t.Error("npm does not get", name)
		}
	}
	for name, value := range window {
		if editor[name] != value {
			t.Error("the editor CLI does not get", name)
		}
	}
	for _, name := range []string{"VSCODE_GIT_IPC_AUTH_TOKEN", "DATABASE_URL"} {
		if _, ok := editor[name]; ok {
			t.Error("the editor CLI gets", name)
		}
		if _, ok := network[name]; ok {
			t.Error("npm gets", name)
		}
	}
}

func TestTerminalDetectionNamesTheHost(t *testing.T) {
	const programs = `C:\Users\me\AppData\Local\Programs\`
	for evidence, editor := range map[string]string{
		programs + `Microsoft VS Code Insiders\Code - Insiders.exe`:               "code-insiders",
		"/Applications/Visual Studio Code - Insiders.app/Contents/MacOS/Electron": "code-insiders",
		programs + `Microsoft VS Code\Code.exe`:                                   "code",
		programs + `Trae\Trae.exe`:                                                "trae",
		"/Applications/Qoder.app/Contents/MacOS/Electron":                         "qoder",
		programs + `Kiro\Kiro.exe`:                                                "kiro",
		`C:\Program Files\Positron\Positron.exe`:                                  "positron",
		"/Applications/Cursor.app/Contents/MacOS/Cursor":                          "cursor",
		"/Applications/Trae.app/Contents/MacOS/Electron":                          "trae",
		"com.trae.app":                       "trae",
		"com.qoder.ide":                      "qoder",
		programs + `Qoder\Qoder.exe`:         "qoder",
		programs + `Qoder IDE\Qoder IDE.exe`: "qoder",
		"/usr/share/codium/codium":           "codium",
		"/opt/positron/positron":             "positron",
		"/opt/qoder/qoder":                   "qoder",
		"/opt/kiro/kiro":                     "kiro",
		"/Users/Cursor/Applications/Visual Studio Code.app/Contents/MacOS/Electron": "code",
	} {
		newSandbox(t)
		t.Setenv("TERM_PROGRAM", "vscode")
		t.Setenv("VSCODE_GIT_ASKPASS_NODE", evidence)
		if got := editorFromTerminal(); got != editor {
			t.Errorf("%s: %q", evidence, got)
		}
	}
	// A home folder named after a product does not hide stable VS Code.
	for _, user := range strings.Fields("Trae Qoder Kiro Positron Cursor grok-build code-insiders Windsurf VSCodium") {
		newSandbox(t)
		t.Setenv("TERM_PROGRAM", "vscode")
		t.Setenv("VSCODE_GIT_ASKPASS_NODE", `C:\Users\`+user+`\AppData\Local\Programs\Microsoft VS Code\Code.exe`)
		if got := editorFromTerminal(); got != "code" {
			t.Errorf("user %s: %q", user, got)
		}
	}
	for _, test := range []struct {
		variables map[string]string
		editor    string
	}{
		{map[string]string{"VSCODE_GIT_ASKPASS_MAIN": `C:\Users\grok-build\Programs\Microsoft VS Code\fd90a6deb0\resources\app\extensions\git\dist\askpass-main.js`}, "code"},
		{map[string]string{"VSCODE_GIT_ASKPASS_NODE": "/Users/Cursor/bin/node", "__CFBundleIdentifier": "com.microsoft.VSCodeInsiders"}, "code-insiders"},
		{map[string]string{"TERM_PROGRAM": "/Users/Windsurf/bin/node"}, ""},
		{map[string]string{"VSCODE_GIT_ASKPASS_MAIN": `C:\Programs\Devin\resources\app\extensions\git\dist\askpass-main.js`}, "windsurf"},
		{map[string]string{"VSCODE_GIT_ASKPASS_MAIN": "/opt/Cursor/resources/app/extensions/git/dist/askpass-main.js"}, "cursor"},
	} {
		newSandbox(t)
		for name, value := range test.variables {
			t.Setenv(name, value)
		}
		if got := editorFromTerminal(); got != test.editor {
			t.Errorf("%v: %q", test.variables, got)
		}
	}
}

func executableName(command string) string {
	if runtime.GOOS == "windows" {
		return command + ".exe"
	}
	return command
}

func TestALoneNativeExecutableSelectsItsIntegration(t *testing.T) {
	for command, editor := range map[string]string{"studio64": "jetbrains", "webstorm64": "jetbrains",
		"rustrover64": "jetbrains", "studio": "jetbrains", "nvim": "nvim"} {
		box := newSandbox(t)
		put(t, filepath.Join(box.bin, executableName(command)), "x")
		if found, err := box.env.detectEditor(false); found != editor || err != nil {
			t.Error(command, found, err)
		}
		// A VSIX needs a VS Code host.
		if _, err := box.env.detectEditor(true); err == nil || !strings.Contains(err.Error(), "full --editor list") {
			t.Error(command, err)
		}
	}
}

func TestAnUnusableLauncherNeverHidesAUsableOne(t *testing.T) {
	box := newSandbox(t)
	broken, _ := launcherAt(t, filepath.Join(box.root, "broken"), "trae", "Trae.exe")
	usable, wanted := launcherAt(t, filepath.Join(box.root, "usable"), "trae", "Trae.exe")
	lock := unusableLauncher(t, box, broken)
	defer lock()
	t.Setenv("PATH", broken+string(os.PathListSeparator)+usable)
	if editor, err := box.env.detectEditor(false); editor != "trae" || err != nil {
		t.Fatal(editor, err)
	}
	if launcher, err := launcherOf("trae"); err != nil || launcher.executable != wanted.executable {
		t.Fatal(launcher, err)
	}
}

func TestReleaseTargetFollowsTheEditorArchitecture(t *testing.T) {
	box := newSandbox(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR_TEST_LOG", filepath.Join(box.root, "version.log"))
	launcher := editorLauncher{product: "code", executable: self, args: []string{"cli.js"}}
	other := "arm64"
	if nodeArch() == "arm64" {
		other = "x64"
	}
	version := filepath.Join(box.root, "version.log.version")
	put(t, version, "1.99.0\ncommit\n"+other)
	if target, err := box.env.releaseTarget(launcher); err != nil || target != nodePlatform()+"-"+other {
		t.Fatal(target, err)
	}
	put(t, version, "1.99.0")
	if _, err := box.env.releaseTarget(launcher); err == nil || !strings.Contains(err.Error(), "--vsix <file> with a package matching your editor") {
		t.Fatal(err)
	}
}

func replaceReleaseClient(t *testing.T, answer func(*http.Request) (*http.Response, error)) {
	previous := releaseClient
	t.Cleanup(func() { releaseClient = previous })
	releaseClient = func() *http.Client { return &http.Client{Transport: roundTrip(answer)} }
}

type roundTrip func(*http.Request) (*http.Response, error)

func (answer roundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return answer(request)
}

func TestAnOlderHostDownloadsNothingButTakesALocalVsix(t *testing.T) {
	box := newSandbox(t)
	log := box.fakeEditor("code", "code", "1.100.0")
	replaceReleaseClient(t, func(request *http.Request) (*http.Response, error) {
		t.Error("requested", request.URL)
		return nil, errors.New("unexpected release request")
	})
	_, err := box.run("setup", "--editor", "code")
	if err == nil || !regexp.MustCompile(`Update the editor.*--no-extension --editor code`).MatchString(err.Error()) || exists(log) {
		t.Fatal(err)
	}
	t.Setenv("EDITOR_TEST_EXTENSIONS", "loadwise.loadwise")
	put(t, filepath.Join(box.project, "older.vsix"), "vsix")
	if _, err := box.run("setup", "--editor", "code", "--vsix", "older.vsix"); err != nil {
		t.Fatal(err)
	}
	contains(t, read(t, log), "--install-extension")
}

func TestAFilledStagingFolderDoesNotHideTheDownloadError(t *testing.T) {
	box := newSandbox(t)
	log := box.fakeEditor("code", "code", "1.105.0")
	put(t, log+".version", "1.105.0\nabc\n"+nodeArch())
	replaceReleaseClient(t, func(*http.Request) (*http.Response, error) {
		stages, _ := filepath.Glob(filepath.Join(os.TempDir(), "loadwise-editor-*"))
		if len(stages) != 1 || !strings.HasPrefix(stages[0], box.root) {
			t.Fatal("staging folders", stages)
		}
		put(t, filepath.Join(stages[0], "unexpected.txt"), "")
		return nil, errors.New("metadata request failed")
	})
	_, err := box.run("setup", "--editor", "code")
	if err == nil || !strings.Contains(err.Error(), "metadata request failed") {
		t.Fatal(err)
	}
	contains(t, box.stderr.String(), "Could not clean up ")
}

func TestReleaseFailuresAreExplained(t *testing.T) {
	const name = "loadwise-0.7.0-linux-arm64.vsix"
	const page = "https://github.com/loadwise-dev/loadwise/releases/tag/v0.7.0"
	metadata := `{"tag_name":"v0.7.0","assets":[{"name":"` + name + `","size":1,"digest":"sha256:` + strings.Repeat("0", 64) + `"}]}`
	asset := func() *http.Response { return respond(200, metadata) }
	const reset = "Wed, 02 Dec 2026 16:00:00 GMT"
	for _, test := range []struct {
		first, second *http.Response
		message       string
		releasePage   bool
	}{
		{respond(404, ""), nil, "v0.7.0 is not public (GitHub HTTP 404). It may still be pending. Retry the same setup command after publication.", true},
		{respond(200, `{"tag_name":"v0.7.0","assets":[]}`), nil, "has no " + name, true},
		{respond(200, `{"tag_name":"v0.6.0","assets":[{"name":"`+name+`"}]}`), nil, "Release v0.7.0 has no " + name, true},
		{respond(403, "", "x-ratelimit-remaining", "0"), nil, "rate limit for Loadwise release v0.7.0. Retry", true},
		{respond(429, "", "retry-after", "120"), nil, "in 120 seconds", true},
		{respond(429, "", "retry-after", reset), nil, "after " + reset, true},
		{respond(403, "", "x-ratelimit-remaining", "0", "x-ratelimit-reset", "1796227200"), nil, "after " + reset, true},
		{respond(403, ""), nil, "GitHub HTTP 403). Use --vsix", false},
		{asset(), respond(429, "", "retry-after", "30"), "rate limit downloading " + name + ". Retry the same setup command in 30 seconds", true},
		{asset(), respond(403, "", "x-ratelimit-remaining", "0"), "rate limit downloading " + name, true},
		{asset(), respond(403, ""), "Cannot download " + name + " (GitHub HTTP 403)", false},
	} {
		asked := []string{}
		client := &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
			asked = append(asked, request.URL.String()+" "+request.Header.Get("Accept"))
			if len(asked) == 1 {
				return test.first, nil
			}
			return test.second, nil
		})}
		destination := filepath.Join(t.TempDir(), "pending.vsix")
		err := downloadVsix(client, destination, "0.7.0", "linux-arm64")
		if err == nil || !strings.Contains(err.Error(), test.message) || strings.Contains(err.Error(), page) != test.releasePage {
			t.Errorf("%s: %v", test.message, err)
		}
		wanted := []string{"https://api.github.com/repos/loadwise-dev/loadwise/releases/tags/v0.7.0 application/vnd.github+json",
			"https://github.com/loadwise-dev/loadwise/releases/download/v0.7.0/" + name + " "}
		if test.second == nil {
			wanted = wanted[:1]
		}
		if !slices.Equal(asked, wanted) || exists(destination) {
			t.Error(test.message, asked)
		}
	}
	existing := put(t, filepath.Join(t.TempDir(), "kept.vsix"), "kept")
	if err := saveVerified(io.NopCloser(strings.NewReader("new")), existing, name, 3, "sha256:"+digest("new")); err == nil || read(t, existing) != "kept" {
		t.Fatal("an existing file is replaced", err)
	}
}

func TestTaskSetupYieldsToAnotherWriter(t *testing.T) {
	box := newSandbox(t)
	box.projectInstall()
	claim := put(t, filepath.Join(box.project, ".vscode", ".loadwise-tasks.reversal-active.lock"), "busy")
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(20 * time.Millisecond)
		_ = os.Remove(claim)
	}()
	file, err := retryEditorWrite(func() (string, error) { return box.env.setupTask(box.project, box.env.cliEntry(), false) })
	<-released
	if err != nil || file != box.tasks() || !box.env.hasWorkspaceTask(box.project) {
		t.Fatal(file, err)
	}
}

func (box *sandbox) taskCli() string {
	box.t.Helper()
	found := regexp.MustCompile(`"args": \[\s*("(?:[^"\\]|\\.)*")`).FindStringSubmatch(read(box.t, box.tasks()))
	if found == nil {
		box.t.Fatal("no task argument", read(box.t, box.tasks()))
	}
	return strings.ReplaceAll(strings.Trim(found[1], `"`), `\\`, `\`)
}

func (box *sandbox) writeTask(directory, fallback string) {
	box.t.Helper()
	if _, err := box.env.setupTask(directory, fallback, false); err != nil {
		box.t.Fatal(err)
	}
}

// installDistribution fakes a project install that can produce the editor format.
func installDistribution(t *testing.T, folder string) string {
	t.Helper()
	distribution := filepath.Join(folder, "node_modules", "loadwise", "dist")
	put(t, filepath.Join(distribution, "lib", "shared", "formats", "editor.js"), "")
	return put(t, filepath.Join(distribution, "bin", "loadwise.js"), "cli")
}

func TestInactiveServerTasksAreRecognizedAcrossUpgrades(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("TERM_PROGRAM", "vscode")
	previous := put(t, strings.Replace(box.env.serverCli(), testVersion+"-", "0.0.1-", 1), "")
	box.writeTask(box.project, previous)
	hint := func() string { return box.env.SetupHint(box.project, time.Time{}, true) }
	contains(t, hint(), "automatic tasks")
	installDistribution(t, box.project)
	contains(t, hint(), "automatic tasks")
	if err := os.Remove(previous); err != nil || box.env.hasWorkspaceTask(box.project) {
		t.Fatal("a task without its CLI is not one", err)
	}
	put(t, previous, "")
	box.writeTask(box.project, "")
	if cli := box.taskCli(); cli != "./node_modules/loadwise/dist/bin/loadwise.js" {
		t.Fatal(cli)
	}
}

func TestTaskCliChoice(t *testing.T) {
	box := newSandbox(t)
	// An installed version without the editor format cannot feed Problems.
	put(t, filepath.Join(box.project, "node_modules", "loadwise", "dist", "bin", "loadwise.js"), "")
	box.writeTask(box.project, box.env.cliEntry())
	if cli := box.taskCli(); cli != box.env.cliEntry() {
		t.Fatal(cli)
	}
	hoisted := newSandbox(t)
	installDistribution(t, hoisted.project)
	nested := filepath.Join(hoisted.project, "packages", "project")
	put(t, filepath.Join(nested, "node_modules", "loadwise", "dist", "bin", "loadwise.js"), "older")
	hoisted.writeTask(nested, "")
	contains(t, read(t, filepath.Join(nested, ".vscode", "tasks.json")), `"../../node_modules/loadwise/dist/bin/loadwise.js"`)

	outside := newSandbox(t)
	installed := installDistribution(t, outside.root)
	put(t, filepath.Join(outside.project, ".git", "config"), "")
	nested = filepath.Join(outside.project, "packages", "project")
	outside.writeTask(nested, "")
	contains(t, read(t, filepath.Join(nested, ".vscode", "tasks.json")), `"`+strings.ReplaceAll(installed, `\`, `\\`)+`"`)
}

func TestOnlyAGeneratedTaskCounts(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("TERM_PROGRAM", "vscode")
	put(t, box.tasks(), `{"version":"2.0.0","tasks":[{"label":"Loadwise: watch","command":"echo"}]}`)
	nested := filepath.Join(box.project, "src", "components")
	put(t, filepath.Join(box.project, "src", ".git", "config"), "")
	hint := func() string { return box.env.SetupHint(nested, time.Time{}, true) }
	if box.env.hasWorkspaceTask(box.project) {
		t.Fatal("a label alone is not a task")
	}
	contains(t, hint(), "editor setup")
	put(t, box.tasks(), "{}")
	installDistribution(t, box.project)
	box.writeTask(box.project, "")
	contains(t, hint(), "workspace open in your editor", "Loadwise: watch", "separate folder")
	generated := read(t, box.tasks())
	if strings.Contains(generated, `"owner"`) {
		t.Fatal("each editor folder allocates its own matcher owner")
	}
	broken := strings.Replace(generated, `"file": 1`, `"file": 100`, 1)
	if broken == generated {
		t.Fatal("no matcher pattern", generated)
	}
	put(t, box.tasks(), broken)
	contains(t, hint(), "editor setup")

	// A task whose CLI argument alone was customized stays as it is.
	task := regexp.MustCompile(`"\./node_modules/loadwise/dist/bin/loadwise\.js"`)
	for _, wrapper := range []string{`"${workspaceFolder}/scripts/loadwise-wrapper.js"`, `"./scripts/loadwise.js"`,
		`"` + filepath.ToSlash(filepath.Join(box.project, "tools", "dist", "bin", "loadwise.js")) + `"`} {
		custom := task.ReplaceAllLiteralString(generated, wrapper)
		put(t, box.tasks(), custom)
		if box.env.hasWorkspaceTask(box.project) {
			t.Fatal(wrapper, "is recognized")
		}
		if _, err := box.env.setupTask(box.project, "", false); err == nil || !strings.Contains(err.Error(), "already exists") ||
			read(t, box.tasks()) != custom {
			t.Fatal(wrapper, err)
		}
	}
}

func TestTheCheckoutTaskIsRecognized(t *testing.T) {
	box := newSandbox(t)
	// The entry is a build output, which a checkout that only tests Go does not have.
	checkout := filepath.Join(box.root, "contributor")
	put(t, filepath.Join(checkout, ".vscode", "tasks.json"), read(t, filepath.Join("..", "..", "..", ".vscode", "tasks.json")))
	put(t, filepath.Join(checkout, "dist", "bin", "loadwise.js"), "cli")
	put(t, filepath.Join(checkout, selfScanConfig), "{}")
	// The checked-in task runs the checkout itself, which is then the package that runs.
	box.env.PackageRoot = checkout
	if !box.env.hasWorkspaceTask(checkout) {
		t.Fatal("the checked-in contributor task is not recognized")
	}
	linked := filepath.Join(box.root, "checkout")
	if err := linkDirectory(checkout, linked); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(linked)
	if !box.env.hasWorkspaceTask(linked) {
		t.Fatal("not recognized through a directory link")
	}
}

func TestRepairKeepsTheRestOfTheTaskFile(t *testing.T) {
	box := newSandbox(t)
	installDistribution(t, box.project)
	nested := filepath.Join(box.project, "packages", "example")
	local := installDistribution(t, nested)
	file := put(t, filepath.Join(nested, ".vscode", "tasks.json"), `{ "tasks": [{"label":"Build"}] }`)
	box.writeTask(nested, "")
	legacy := strings.Replace(read(t, file), `"problemMatcher": {`, `"problemMatcher": {"owner":"loadwise-legacy",`, 1)
	put(t, file, legacy)
	if !box.env.hasWorkspaceTask(nested) {
		t.Fatal("a legacy owner is recognized")
	}
	abandoned := filepath.Join(nested, ".vscode", ".tasks.json.00000000-0000-0000-0000-000000000000.tmp")
	if err := os.Link(file, abandoned); err != nil {
		t.Fatal(err)
	}
	unrelated := put(t, filepath.Join(nested, ".vscode", ".tasks.json.11111111-1111-1111-1111-111111111111.tmp"), "unrelated staged data")
	if err := os.Remove(local); err != nil || box.env.hasWorkspaceTask(nested) {
		t.Fatal(err)
	}
	box.writeTask(nested, "")
	repaired := strings.Replace(legacy, `"./node_modules/loadwise`, `"../../node_modules/loadwise`, 1)
	if got := read(t, file); got != repaired || repaired == legacy {
		t.Fatal("more than the CLI changed", got)
	}
	if exists(abandoned) || read(t, unrelated) != "unrelated staged data" {
		t.Fatal("staged files")
	}
}

func TestANewerServerTaskIsNeverDowngraded(t *testing.T) {
	box := newSandbox(t)
	current := box.env.serverCli()
	newer := put(t, strings.Replace(current, testVersion+"-", "999.0.0-", 1), "")
	put(t, box.tasks(), `{"version":"2.0.0","tasks":[]}`)
	var second error
	beforeReplace = func(file string) {
		beforeReplace = func(string) {}
		if !exists(file) {
			t.Error("the task file is gone while it is replaced")
		}
		_, second = box.env.setupTask(box.project, newer, false)
	}
	defer func() { beforeReplace = func(string) {} }()
	if written, err := box.env.setupTask(box.project, "", true); err != nil || written != "" {
		t.Fatal(written, err)
	}
	if read(t, box.tasks()) != `{"version":"2.0.0","tasks":[]}` {
		t.Fatal("changed before a server is there")
	}
	box.writeTask(box.project, box.env.cliEntry())
	if second == nil || !regexp.MustCompile(`already in progress.*claim file .*\.loadwise-tasks.*\.lock and retry`).MatchString(second.Error()) {
		t.Fatal("a competing setup published", second)
	}
	put(t, current, "")
	for _, fallback := range []string{current, newer, current, ""} {
		box.writeTask(box.project, fallback)
	}
	if cli := box.taskCli(); cli != newer {
		t.Fatal("downgraded to", cli)
	}
	if entries, err := os.ReadDir(filepath.Dir(box.tasks())); err != nil || len(entries) != 1 {
		t.Fatal("files are left behind", entries, err)
	}
}

func TestTheSameTaskFromAnotherSetupIsAccepted(t *testing.T) {
	box := newSandbox(t)
	defer func() { linkFile = os.Link }()
	box.projectInstall()
	linkFile = func(staged, file string) error {
		put(t, file, read(t, staged))
		return os.Link(staged, file)
	}
	box.writeTask(box.project, box.env.cliEntry())
	if !box.env.hasWorkspaceTask(box.project) {
		t.Fatal("no task")
	}
}

func TestAmbiguousTasksAreRefusedBeforeAServerIsInstalled(t *testing.T) {
	box := newSandbox(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	box.env.NodePath = self
	t.Setenv("npm_execpath", put(t, filepath.Join(box.root, "npm", "npm-cli.js"), "npm"))
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	box.writeTask(box.project, box.env.cliEntry())
	generated := read(t, box.tasks())
	for _, source := range []string{
		strings.Replace(generated, `"tasks": [`, `"tasks": [ { "label": "Loadwise: watch", "command": "custom" },`, 1),
		strings.Replace(generated, `"tasks": [`, `"tasks": [], "tasks": [`, 1),
	} {
		put(t, box.tasks(), source)
		if box.env.hasWorkspaceTask(box.project) {
			t.Fatal("an ambiguous task is recognized", source)
		}
		_, err := box.run("setup", "--no-extension", "--editor", "code")
		if err == nil || !regexp.MustCompile(`already exists|Expected one tasks array`).MatchString(err.Error()) || read(t, box.tasks()) != source {
			t.Fatal(err)
		}
	}
	if exists(filepath.Dir(box.env.serverDestination())) {
		t.Fatal("a server was installed for an unusable task")
	}
}

func TestSetupHintRegistrations(t *testing.T) {
	box := newSandbox(t)
	t.Setenv("NVIM", "1")
	register := func(directory, name string) string {
		t.Helper()
		signals, ok := box.env.SignalDirectory(directory)
		if !ok {
			t.Fatal("no signal folder")
		}
		return put(t, filepath.Join(signals, "watch-"+strings.Repeat(name, 32)), "")
	}
	shown := func(directory string, started time.Time) bool {
		return box.env.SetupHint(directory, started, true) != ""
	}

	// An empty signal folder and a stale registration both leave the hint.
	signals, _ := box.env.SignalDirectory(box.project)
	if err := os.MkdirAll(signals, 0o700); err != nil || !shown(box.project, time.Time{}) {
		t.Fatal(err)
	}
	stale := register(box.project, "a")
	if !shown(box.project, time.Time{}) || exists(stale) {
		t.Fatal("a stale registration counts as a watch")
	}
	// One stamped exactly at the start of the check was not armed during it.
	equal := register(box.project, "d")
	start := time.Now().Truncate(time.Second)
	if err := os.Chtimes(equal, start, start); err != nil || !shown(box.project, start) {
		t.Fatal(err)
	}
	// One armed during the check counts without another request.
	rearmed := register(box.project, "e")
	if shown(box.project, time.Now().Add(-10*time.Second)) || !exists(rearmed) {
		t.Fatal("a registration armed during the check was requested again")
	}
	_ = os.Remove(rearmed)

	// Another check removed the registration just now, so this one waits for it to come back and asks again.
	in := register(box.project, "c")
	if err := os.Remove(in); err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	go func() { done <- box.env.SetupHint(box.project, time.Time{}, true) }()
	time.Sleep(200 * time.Millisecond)
	register(box.project, "c")
	for range 200 {
		if !exists(in) {
			register(box.project, "c")
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if text := <-done; text != "" {
		t.Fatal("an in-flight refresh is not waited for:", text)
	}

	// A watch of the terminal's folder does not cover another scan root.
	other := filepath.Join(box.root, "other")
	mine := register(box.project, "f")
	if !shown(other, time.Time{}) || !exists(mine) {
		t.Fatal("the terminal folder covers another root")
	}
	// Stale registrations of nested folders are all requested at once and share one wait.
	fresh := newSandbox(t)
	box = fresh
	sub := filepath.Join(box.project, "sub")
	files := []string{register(box.project, "b"), register(sub, "b")}
	began := time.Now()
	if !shown(sub, time.Time{}) || exists(files[0]) || exists(files[1]) || time.Since(began) > 1900*time.Millisecond {
		t.Fatal("waited one after another", time.Since(began))
	}
}

func TestDoctorExplainsConflictsAndPrerequisites(t *testing.T) {
	box := newSandbox(t)
	box.projectInstall()
	box.fakeEditor("code", "code", "1.105.0")
	t.Setenv("EDITOR_TEST_EXTENSIONS", "loadwise.loadwise@"+testVersion)
	box.writeTask(box.project, "")
	contains(t, box.doctorJSON()["conflict"].(string), "--editor")
	contains(t, box.doctorJSON("--editor", "code")["conflict"].(string), "stop the watch task")
	put(t, box.tasks(), strings.Replace(read(t, box.tasks()), `"dedicated"`, `"shared"`, 1))
	report := box.doctorJSON("--editor", "code")
	contains(t, report["conflict"].(string), "stop the watch task")
	contains(t, compact(t, report["task"]), `"status":"unverified"`)

	empty := newSandbox(t)
	report = empty.doctorJSON("--editor", "nvim")
	contains(t, report["projectAdvice"].(string), "tsconfig.json")
	contains(t, compact(t, report["nodePath"]), `"status":"missing"`, "PATH")
	contains(t, compact(t, report["server"]), `"status":"missing"`, "VSIX")
	if entries, err := os.ReadDir(empty.project); err != nil || len(entries) != 0 {
		t.Fatal("doctor wrote into the project", entries, err)
	}
	if entries, err := os.ReadDir(empty.home); err != nil || len(entries) != 0 {
		t.Fatal("doctor wrote into the home folder", entries, err)
	}
	// npm running this command counts, and nothing runs it.
	npm := func() string { _, found, _ := empty.env.runtimeStatus(empty.project); return found.Str("status") }
	t.Setenv("npm_execpath", put(t, filepath.Join(empty.root, "npm", "npm-cli.js"), "throw new Error()"))
	if npm() != "available" {
		t.Fatal(npm())
	}
	if runtime.GOOS != "windows" {
		t.Setenv("npm_execpath", "")
		put(t, filepath.Join(empty.project, "tools", "npm"), "npm")
		t.Chdir(empty.project)
		t.Setenv("PATH", "tools")
		if npm() != "missing" {
			t.Fatal("a relative PATH entry provides npm")
		}
	}
	_, _, broken := empty.env.runtimeStatus(empty.project)
	put(t, empty.env.serverCli(), "cli")
	_, _, broken = empty.env.runtimeStatus(empty.project)
	contains(t, broken.Str("reason"), "editor setup")
}

func TestDoctorHostRequirement(t *testing.T) {
	manifest, ok := readObject(filepath.Join("..", "..", "..", "editor", "package.json"))
	if !ok || manifest.Object("engines").Str("vscode") != requiredAPI {
		t.Fatal("the required API differs from editor/package.json")
	}
	box := newSandbox(t)
	install := filepath.Join(box.root, "editor")
	executable := put(t, filepath.Join(install, "Code.exe"), "x")
	script := put(t, filepath.Join(install, "resources", "app", "out", "cli.js"), "x")
	put(t, filepath.Join(install, "resources", "app", "product.json"), `{"applicationName":"qoder","productVersion":"0.2.19","version":"1.100.0"}`)
	host := box.env.doctorHost("qoder", editorLauncher{product: "qoder", executable: executable, args: []string{script}}, box.project)
	contains(t, host.reason, "Update the editor")
	contains(t, host.report().Str("required"), requiredAPI)
	_, _, reason := extensionStatus("ibrahimhafez1.loadwise@0.10.3\nloadwise.loadwise@0.11.0", "0.11.0")
	contains(t, reason, "uninstall IbrahimHafez1.loadwise")
}

func TestDoctorWritesNoEngineStamp(t *testing.T) {
	box := newSandbox(t)
	cache := filepath.Join(box.root, "cache")
	t.Setenv("LOADWISE_SCAN_CACHE_ROOT", cache)
	cli := box.env.serverCli()
	root := filepath.Dir(filepath.Dir(filepath.Dir(cli)))
	name := "@loadwise/engine-" + nodePlatform() + "-" + nodeArch()
	put(t, cli, "cli")
	put(t, filepath.Join(root, "package.json"), `{"name":"loadwise","version":"`+testVersion+
		`","loadwiseEngine":{"sha256":{"`+nodePlatform()+"-"+nodeArch()+`":"`+digest("stand-in")+`"}}}`)
	put(t, filepath.Join(root, "dist", "bin", "go-check.js"), "server")
	put(t, filepath.Join(root, "node_modules", filepath.FromSlash(name), "package.json"), `{"name":"`+name+`","version":"`+testVersion+`"}`)
	put(t, filepath.Join(root, "node_modules", filepath.FromSlash(name), "bin", engineExecutable()), "stand-in")
	if _, _, found := box.env.runtimeStatus(box.project); found.Str("status") != "available" || exists(cache) {
		t.Fatal(found.Str("status"))
	}
}

func TestDoctorFollowsOnlyLinksThatStayInTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file links need rights Windows does not give")
	}
	box := newSandbox(t)
	settings := put(t, filepath.Join(box.project, "project-settings.json"), `{"checkers":["rel"]}`)
	if err := os.Symlink(settings, filepath.Join(box.project, "loadwise.config.json")); err != nil {
		t.Fatal(err)
	}
	contains(t, compact(t, box.doctorJSON()["config"]), `"checkers":["rel"]`, `"file":"loadwise.config.json"`)
}

func TestALinkedTaskFolderIsNotFollowed(t *testing.T) {
	box := newSandbox(t)
	box.projectInstall()
	elsewhere := filepath.Join(box.root, "elsewhere")
	const tasks = `{"version":"2.0.0","tasks":[]}`
	file := put(t, filepath.Join(elsewhere, "tasks.json"), tasks)
	if err := linkDirectory(elsewhere, filepath.Join(box.project, ".vscode")); err != nil {
		t.Fatal(err)
	}
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err == nil || !strings.Contains(err.Error(), "linked workspace task folder") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 1 || read(t, file) != tasks {
		t.Fatal("written through the link", entries, err)
	}
	contains(t, box.env.taskStatus(box.project).Str("reason"), "is linked")
}
