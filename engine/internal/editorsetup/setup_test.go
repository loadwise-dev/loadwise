package editorsetup

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSetupInstallsALocalVsixAndRemovesOnlyTheLegacyExtension(t *testing.T) {
	for _, test := range []struct {
		listed     string
		uninstalls bool
	}{
		{"loadwise.loadwise,IbrahimHafez1.loadwise", true},
		{"IbrahimHafez1.loadwise", false},
		{"loadwise.loadwise", false},
	} {
		box := newSandbox(t)
		log := box.fakeEditor("code", "code", "1.105.0")
		t.Setenv("EDITOR_TEST_EXTENSIONS", test.listed)
		vsix := put(t, filepath.Join(box.project, "my extension.vsix"), "vsix")
		if _, err := box.run("setup", "--editor", "code", "--vsix", "my extension.vsix"); err != nil {
			t.Fatal(err)
		}
		calls := read(t, log)
		contains(t, calls, "--install-extension|"+vsix+"\n", "--list-extensions\n")
		if strings.Contains(calls, "--uninstall-extension|IbrahimHafez1.loadwise") != test.uninstalls {
			t.Fatalf("%s: %s", test.listed, calls)
		}
	}
}

func TestSetupRefusals(t *testing.T) {
	box := newSandbox(t)
	for args, message := range map[string]string{
		"install":                               "Usage: loadwise editor setup",
		"setup --editor nvim --vsix x.vsix":     "--vsix is available for antigravity-ide, cursor,",
		"setup --no-extension --vsix x.vsix":    "--no-extension cannot be combined with --vsix.",
		"setup --no-extension --editor zed":     "zed has no Loadwise setup using built-in diagnostics.",
		"setup --editor windsurf --vsix x.vsix": "Cannot find the windsurf editor CLI (devin-desktop or windsurf).",
		"setup":                                 "--editor must be supplied when no supported editor is detected.",
		"setup extra":                           "Unexpected argument 'extra'",
		"setup --nope":                          "Unknown option '--nope'",
	} {
		_, err := box.run(strings.Fields(args)...)
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: %v", args, err)
		}
	}
	log := box.fakeEditor("code", "code", "1.90.0")
	if _, err := box.run("setup", "--editor", "code"); err == nil || !strings.Contains(err.Error(), "requires VS Code API") {
		t.Fatalf("an old host: %v", err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("an old host must not be started")
	}
	if code, err := box.run("--help"); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	contains(t, box.stdout.String(), "Usage: loadwise editor setup")
}

func TestEditorDetection(t *testing.T) {
	for _, test := range []struct{ variable, value, editor string }{
		{"NVIM", "x", "nvim"},
		{"TERMINAL_EMULATOR", "JetBrains-JediTerm", "jetbrains"},
		{"VSCODE_GIT_ASKPASS_NODE", `C:\Programs\Microsoft VS Code Insiders\Code - Insiders.exe`, "code-insiders"},
		{"VSCODE_GIT_ASKPASS_MAIN", "/opt/cursor/resources/app/extensions/git/askpass-main.js", "cursor"},
		{"VSCODE_GIT_ASKPASS_NODE", "/home/kiro/.vscode-server/bin/abc/node", ""},
		{"__CFBundleIdentifier", "com.microsoft.VSCode", "code"},
		{"TERM_PROGRAM", "vscode", "code"},
	} {
		newSandbox(t)
		t.Setenv(test.variable, test.value)
		if got := editorFromTerminal(); got != test.editor {
			t.Errorf("%s=%s: %q", test.variable, test.value, got)
		}
	}
	box := newSandbox(t)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	put(t, filepath.Join(box.bin, "idea64"+suffix), "x")
	if editor, err := box.env.detectEditor(false); editor != "jetbrains" || err != nil {
		t.Fatal(editor, err)
	}
	put(t, filepath.Join(box.bin, "zed"+suffix), "x")
	if _, err := box.env.detectEditor(false); err == nil || !strings.Contains(err.Error(), "jetbrains, zed") {
		t.Fatal(err)
	}
	box.env.Interactive, box.env.Stdin = true, strings.NewReader("2\n")
	if editor, err := box.env.detectEditor(false); editor != "zed" || err != nil {
		t.Fatal(editor, err)
	}
}

func TestLanguageClientsUseThePerUserServer(t *testing.T) {
	box := newSandbox(t)
	cli := box.installServer(testVersion)
	if _, err := box.run("setup", "--editor", "stdio"); err != nil {
		t.Fatal(err)
	}
	quotedCli := strings.ReplaceAll(cli, `\`, `\\`)
	contains(t, box.stdout.String(), "{\n  \"command\": ", quotedCli, `"--stdio"`)
	for editor, file := range map[string]string{"nvim": "plugin/loadwise.lua", "helix": "languages.toml", "emacs": "loadwise-eglot.el"} {
		for _, expected := range []string{"Configured ", "Already configured in "} {
			if _, err := box.run("setup", "--editor", editor); err != nil {
				t.Fatal(err)
			}
			contains(t, box.stdout.String(), expected, filepath.FromSlash(file))
		}
	}
}

func TestManagedConfigPreservesUserEdits(t *testing.T) {
	file := filepath.Join(t.TempDir(), "plugin", "loadwise.vim")
	write := func(content string) string {
		status, err := writeManagedConfig(file, `"`, content)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	steps := []struct{ content, status string }{{"one\n", "created"}, {"one\n", "unchanged"}, {"two\n", "updated"}}
	for _, step := range steps {
		if status := write(step.content); status != step.status {
			t.Fatal(step, status)
		}
	}
	put(t, file, strings.ReplaceAll(read(t, file), "\n", "\r\n"))
	if status := write("three\n"); status != "updated" || !strings.HasSuffix(read(t, file), "three\r\n") {
		t.Fatal(status, read(t, file))
	}
	edited := read(t, file) + "mine\r\n"
	put(t, file, edited)
	if status := write("four\n"); status != "conflict" || read(t, file) != edited {
		t.Fatal(status)
	}
	put(t, file, "\" Generated by Loadwise editor setup.\nold\n")
	if status := write("old\n"); status != "updated" {
		t.Fatal("the unsigned header migrates", status)
	}
}

func TestVimJetBrainsAndSublime(t *testing.T) {
	box := newSandbox(t)
	box.installServer(testVersion)
	put(t, filepath.Join(box.env.PackageRoot, "integrations", "sublime", "plugin.py"), "plugin")
	packages := sublimePackages()
	if err := os.MkdirAll(packages, 0o777); err != nil {
		t.Fatal(err)
	}
	for _, editor := range []string{"vim", "jetbrains", "sublime", "sublime"} {
		if _, err := box.run("setup", "--editor", editor); err != nil {
			t.Fatal(editor, err)
		}
	}
	if content := read(t, filepath.Join(packages, sublimePackage, "plugin.py")); content != "plugin" {
		t.Fatal(content)
	}
	contains(t, read(t, filepath.Join(editorDataDirectory(), "jetbrains", "loadwise", "template.json")),
		`"*.tsx"`, `lsp --stdio"`)
	vim := ".vim"
	if runtime.GOOS == "windows" {
		vim = "vimfiles"
	}
	contains(t, read(t, filepath.Join(box.home, vim, "plugin", "loadwise.vim")), "json_decode('[")
	other := newSandbox(t)
	other.installServer(testVersion)
	put(t, filepath.Join(other.env.PackageRoot, "integrations", "sublime", "plugin.py"), "plugin")
	put(t, filepath.Join(sublimePackages(), sublimePackage, "mine"), "mine")
	if _, err := other.run("setup", "--editor", "sublime"); err == nil || !strings.Contains(err.Error(), "Another Sublime package") {
		t.Fatal(err)
	}
}

type answers func(*http.Request) *http.Response

func (answer answers) RoundTrip(request *http.Request) (*http.Response, error) {
	return answer(request), nil
}

func respond(status int, body string, headers ...string) *http.Response {
	response := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	for index := 0; index < len(headers); index += 2 {
		response.Header.Set(headers[index], headers[index+1])
	}
	return response
}

func TestDownloadVerifiesTheReleaseAsset(t *testing.T) {
	const content = "vsix bytes"
	release := func(digestOf string, size string) string {
		return `{"tag_name":"v1.0.0","assets":[{"name":"loadwise-1.0.0-linux-x64.vsix","digest":"sha256:` + digest(digestOf) +
			`","size":` + size + `}]}`
	}
	for _, test := range []struct {
		metadata *http.Response
		download *http.Response
		message  string
	}{
		{respond(200, release(content, "10")), respond(200, content), ""},
		{respond(404, ""), nil, "is not public"},
		{respond(429, "", "retry-after", "7"), nil, "in 7 seconds."},
		{respond(403, "", "x-ratelimit-remaining", "0", "x-ratelimit-reset", "0"), nil, "after Thu, 01 Jan 1970 00:00:00 GMT."},
		{respond(500, ""), nil, "GitHub HTTP 500"},
		{respond(200, `{"tag_name":"v1.0.0","assets":[]}`), nil, "has no loadwise-1.0.0-linux-x64.vsix"},
		{respond(200, release(content, "0")), nil, "valid SHA-256 digest and size"},
		{respond(200, release(content, "3")), respond(200, content), "exceeds the release size"},
		{respond(200, release("other", "10")), respond(200, content), "integrity check failed"},
		{respond(200, release(content, "10")), respond(502, ""), "Cannot download"},
	} {
		client := &http.Client{Transport: answers(func(request *http.Request) *http.Response {
			if request.URL.Host == "api.github.com" {
				return test.metadata
			}
			return test.download
		})}
		destination := filepath.Join(t.TempDir(), "loadwise.vsix")
		err := downloadVsix(client, destination, "1.0.0", "linux-x64")
		if test.message == "" {
			if err != nil || read(t, destination) != content {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%s: %v", test.message, err)
		}
		if _, statErr := os.Stat(destination); statErr == nil {
			t.Errorf("%s: left a file", test.message)
		}
	}
}

func TestServerInstall(t *testing.T) {
	box := newSandbox(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	box.env.NodePath = self
	t.Setenv("npm_execpath", put(t, filepath.Join(box.root, "npm", "npm-cli.js"), "npm"))
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	t.Setenv("DATABASE_URL", "postgres://secret")
	t.Setenv("NODE_ENV", "fail")
	versions := filepath.Dir(box.env.serverDestination())
	if _, err := box.run("setup", "--editor", "stdio"); err == nil || !strings.Contains(err.Error(), "registry down") {
		t.Fatal(err)
	}
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil {
		t.Fatal(err)
	}
	contains(t, box.stderr.String(), "could not install the Loadwise server", "which stops working")
	if entries, err := os.ReadDir(versions); err != nil || len(entries) != 0 {
		t.Fatal("the staging folder stays", entries, err)
	}
	t.Setenv("NODE_ENV", "")
	if _, err := box.run("setup", "--editor", "stdio"); err != nil {
		t.Fatal(err)
	}
	if status := box.env.statusOfServer(box.env.serverDestination()); status.status != "available" {
		t.Fatal(status)
	}
}
