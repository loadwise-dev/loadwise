package editorsetup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// The cases of test/editor/doctor*.test.ts.

func TestDoctorHost(t *testing.T) {
	box := newSandbox(t)
	install := filepath.Join(box.root, "editor")
	executable := put(t, filepath.Join(install, "Code.exe"), "x")
	application := filepath.Join(install, "abc123", "resources", "app")
	script := put(t, filepath.Join(application, "out", "cli.js"), "x")
	manifest := filepath.Join(application, "product.json")
	for _, test := range []struct{ editor, metadata, status, version, api string }{
		{"code", `"applicationName":"code","version":"1.101.0"`, "compatible", "1.101.0", "1.101.0"},
		{"code", `"applicationName":"Code","version":"1.149.0"`, "compatible", "1.149.0", "1.149.0"},
		{"code-insiders", `"applicationName":"code-insiders","version":"1.151.0-insider"`, "compatible", "1.151.0-insider", "1.151.0-insider"},
		{"qoder", `"applicationName":"qoder","version":"1.106.3","productVersion":"1.44.1"`, "compatible", "1.44.1", "1.106.3"},
		{"cursor", `"applicationName":"cursor","version":"3.34.14","vscodeVersion":"1.147.0"`, "compatible", "3.34.14", "1.147.0"},
		{"kiro", `"applicationName":"kiro","version":"1.4.154","vsCodeVersion":"1.131.0"`, "compatible", "1.4.154", "1.131.0"},
		{"windsurf", `"applicationName":"devin-desktop","version":"1.141.2","windsurfVersion":"3.17.16"`, "compatible", "3.17.16", "1.141.2"},
		{"qoder", `"applicationName":"qoder","productVersion":"0.2.19","version":"1.100.0"`, "incompatible", "0.2.19", "1.100.0"},
		{"qoder", `"applicationName":"qoder","version":"1.44.1"`, "unknown", "1.44.1", ""},
		{"code", `"applicationName":"cursor","version":"3.34.14"`, "wrong-editor", "", ""},
		{"code", `private invalid metadata`, "unknown", "", ""},
	} {
		put(t, manifest, "{"+test.metadata+"}")
		host := box.env.doctorHost(test.editor, editorLauncher{product: test.editor, executable: executable, args: []string{script}}, box.project)
		if host.status != test.status || host.version != test.version || host.api != test.api {
			t.Errorf("%s: %+v", test.metadata, host)
		}
		if strings.Contains(host.reason, "private invalid") || strings.Contains(host.reason, box.root) {
			t.Error("private data in", host.reason)
		}
	}
	// A Unix launcher lives in bin/ below resources/app.
	unix := editorLauncher{product: "code", executable: put(t, filepath.Join(install, "bin", "code"), "x")}
	put(t, filepath.Join(install, "resources", "app", "product.json"), `{"applicationName":"code","version":"1.149.0"}`)
	if host := box.env.doctorHost("code", unix, box.project); host.status != "compatible" {
		t.Fatal(host)
	}
	if host := box.env.doctorHost("code", unix, box.root); host.status != "unsafe" {
		t.Fatal(host)
	}
}

func TestDoctorRuntime(t *testing.T) {
	box := newSandbox(t)
	binary := "node"
	if runtime.GOOS == "windows" {
		binary = "node.exe"
	}
	running := put(t, filepath.Join(box.root, "runtime", binary), "running node")
	box.env.NodePath = running
	node := filepath.Join(box.bin, binary)
	status := func(directory string) (string, string) {
		found, _, _ := box.env.runtimeStatus(directory)
		return found.Str("status"), found.Str("version")
	}
	expect := func(directory, wanted string) {
		t.Helper()
		if got, _ := status(directory); got != wanted {
			t.Fatal(wanted, got)
		}
	}
	expect(box.project, "missing")
	put(t, node, "")
	expect(box.project, "invalid")
	put(t, node, "untrusted executable")
	expect(box.project, "unverified")
	t.Setenv("PATH", filepath.Dir(running))
	expect(box.project, "available")
	box.env.NodeVersion = "20.0.0"
	expect(box.project, "incompatible")
	box.env.NodeVersion = "24.1.0"

	// A relative entry is resolved from the task's workspace, in PATH order.
	tools := filepath.Join(box.project, "workspace-tools")
	put(t, filepath.Join(tools, binary), "untrusted")
	t.Setenv("PATH", "workspace-tools"+string(os.PathListSeparator)+filepath.Dir(running))
	expect(box.project, "unverified")
	expect(tools, "available")

	// npm is looked up where setup would find it.
	t.Setenv("PATH", box.bin)
	npm := func() string { _, found, _ := box.env.runtimeStatus(box.project); return found.Str("status") }
	if npm() != "missing" {
		t.Fatal(npm())
	}
	candidate := filepath.Join(box.bin, "npm")
	if runtime.GOOS == "windows" {
		candidate = filepath.Join(box.bin, "node_modules", "npm", "bin", "npm-cli.js")
	}
	put(t, candidate, "npm")
	if npm() != "available" {
		t.Fatal(npm())
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(candidate, 0o644); err != nil || npm() != "missing" {
			t.Fatal("npm needs the executable bit", err)
		}
	}
}

func TestDoctorServerHealth(t *testing.T) {
	box := newSandbox(t)
	cli := box.env.serverCli()
	root := filepath.Dir(filepath.Dir(filepath.Dir(cli)))
	server := func() (string, string) {
		_, _, found := box.env.runtimeStatus(box.project)
		if strings.Contains(found.Str("reason"), box.root) || strings.Contains(found.Str("reason"), "private metadata") {
			t.Fatal("private data", found.Str("reason"))
		}
		return found.Str("status"), found.Str("version")
	}
	expect := func(wanted string) {
		t.Helper()
		if got, _ := server(); got != wanted {
			t.Fatal(wanted, got)
		}
	}
	expect("missing")
	put(t, cli, "cli")
	pinned := `{"name":"loadwise","version":"` + testVersion + `","loadwiseEngine":{"sha256":{"` + nodePlatform() + "-" + nodeArch() +
		`":"` + digest("stand-in engine") + `"}}}`
	manifestFile := put(t, filepath.Join(root, "package.json"), pinned)
	expect("incomplete")
	put(t, filepath.Join(root, "dist", "bin", "go-check.js"), "server")
	expect("incomplete")
	name := "@loadwise/engine-" + nodePlatform() + "-" + nodeArch()
	engine := filepath.Join(root, "node_modules", filepath.FromSlash(name))
	put(t, filepath.Join(engine, "package.json"), `{"name":"`+name+`","version":"`+testVersion+`"}`)
	executable := put(t, filepath.Join(engine, "bin", engineExecutable()), "stand-in engine")
	expect("available")
	put(t, executable, "damaged")
	expect("incomplete")
	put(t, manifestFile, `{"name":"loadwise","version":"0.0.1"}`)
	expect("mismatch")
	put(t, manifestFile, "{private metadata")
	expect("incomplete")
}

func TestDoctorWorkspaceTasksAndListener(t *testing.T) {
	box := newSandbox(t)
	box.projectInstall()
	status := func() string { return box.env.taskStatus(box.project).Str("status") }
	if status() != "absent" {
		t.Fatal(status())
	}
	if _, err := box.env.setupTask(box.project, box.env.cliEntry(), false); err != nil || status() != "configured" {
		t.Fatal(status(), err)
	}
	configured := read(t, box.tasks())
	const task = `{"label":"Loadwise: watch","command":"private-path"}`
	for _, test := range []struct{ source, status string }{
		{strings.Replace(configured, `"dedicated"`, `"shared"`, 1), "unverified"},
		{strings.Repeat(" ", maxTaskBytes) + "{}", "unverified"},
		{"{", "invalid"},
		{`{"tasks":{}}`, "invalid"},
		{`{"tasks":[],"tasks":[]}`, "invalid"},
		{`{"tasks":[]}`, "absent"},
		{`{"tasks":[` + task + "," + task + `]}`, "duplicate"},
		{"{ // custom task\n\"tasks\":[" + task + "]}", "unverified"},
	} {
		put(t, box.tasks(), test.source)
		report := box.env.taskStatus(box.project)
		if report.Str("status") != test.status || strings.Contains(report.Str("reason"), "private-path") || read(t, box.tasks()) != test.source {
			t.Errorf("%.40s: %s %s", test.source, report.Str("status"), report.Str("reason"))
		}
	}
	signals, _ := box.env.SignalDirectory(box.project)
	if got := box.env.listenerStatus(box.project, true); got.Str("status") != "inactive" || !strings.Contains(got.Str("reason"), "Run Task") {
		t.Fatal(got.Str("reason"))
	}
	registration := put(t, filepath.Join(signals, "watch-"+strings.Repeat("a", 32)), "")
	if got := box.env.listenerStatus(box.project, false); got.Str("status") != "registered" || !exists(registration) {
		t.Fatal("doctor must not trigger the registration")
	}
}

func TestDoctorOutdatedTaskServer(t *testing.T) {
	box := newSandbox(t)
	previous := strings.Replace(box.env.serverCli(), testVersion+"-", "0.0.1-", 1)
	put(t, previous, "cli")
	if _, err := box.env.setupTask(box.project, previous, false); err != nil {
		t.Fatal(err)
	}
	report := box.env.taskStatus(box.project)
	if report.Str("status") != "outdated" || report.Str("version") != "0.0.1" || !strings.Contains(report.Str("reason"), "setup --no-extension") {
		t.Fatal(report.Str("status"), report.Str("reason"))
	}
	if err := os.Remove(previous); err != nil || box.env.taskStatus(box.project).Str("status") != "unverified" {
		t.Fatal(err)
	}
}

func (box *sandbox) doctorJSON(args ...string) map[string]any {
	box.t.Helper()
	if _, err := box.run(append([]string{"doctor", "--json"}, args...)...); err != nil {
		box.t.Fatal(err)
	}
	report := map[string]any{}
	if err := json.Unmarshal(box.stdout.Bytes(), &report); err != nil {
		box.t.Fatal(err)
	}
	return report
}

func compact(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestDoctorConfiguration(t *testing.T) {
	box := newSandbox(t)
	application := filepath.Join(box.project, "application")
	parent := put(t, filepath.Join(box.project, "shared-policy.json"), `{"checkers":["maint","rel"]}`)
	put(t, filepath.Join(application, "loadwise.config.json"), `{"extends":"../shared-policy.json"}`)
	config := func(directory string) string { return compact(t, box.doctorJSON(directory)["config"]) }
	contains(t, config(application), "configuration could not be read")
	if err := os.Mkdir(filepath.Join(box.project, ".git"), 0o777); err != nil {
		t.Fatal(err)
	}
	contains(t, config(application), `"checkers":["maint","rel"]`, `"file":"loadwise.config.json"`)
	put(t, parent, `{"extends":"missing-policy.json"}`)
	contains(t, config(application), "configuration could not be read")

	other := filepath.Join(box.project, "jsonc")
	put(t, filepath.Join(other, "loadwise.config.jsonc"), "{ // local policy\n \"checkers\":[\"rel\"] }")
	contains(t, config(other), `"checkers":["rel"]`, `"file":"loadwise.config.jsonc"`)
	put(t, filepath.Join(other, "loadwise.config.json"), `{"checkers":["perf"]}`)
	contains(t, config(other), `"checkers":["perf"]`, `"file":"loadwise.config.json"`)
}

// Links that leave the project stand for the mocked realpath of the old tests.
func TestDoctorReadsOnlyWithinTheProject(t *testing.T) {
	box := newSandbox(t)
	outside := filepath.Join(box.root, "unrelated-project")
	put(t, filepath.Join(outside, "package.json"), `{"name":"private-outside"}`)
	put(t, filepath.Join(box.project, "package.json"), `{"workspaces":["packages/*"]}`)
	tooling := filepath.Join(box.project, "packages", "tooling")
	put(t, filepath.Join(tooling, "package.json"), `{"name":"tooling"}`)
	put(t, filepath.Join(tooling, "jsconfig.json"), `{}`)
	if err := linkDirectory(outside, filepath.Join(box.project, "packages", "application")); err != nil {
		t.Fatal(err)
	}
	report := box.doctorJSON()
	if got := compact(t, report["workspaces"]); got != `[{"location":"packages/tooling","name":"tooling","project":"packages/tooling/jsconfig.json"}]` {
		t.Fatal(got)
	}
	if runtime.GOOS != "windows" {
		put(t, filepath.Join(outside, "tsconfig.json"), `{}`)
		put(t, filepath.Join(box.project, "jsconfig.json"), `{}`)
		for link, target := range map[string]string{"tsconfig.json": "tsconfig.json", "loadwise.config.json": "package.json"} {
			if err := os.Symlink(filepath.Join(outside, target), filepath.Join(box.project, link)); err != nil {
				t.Fatal(err)
			}
		}
		report = box.doctorJSON()
		if report["project"] != "jsconfig.json" || compact(t, report["config"]) != `{"checkers":null,"file":null}` {
			t.Fatal(compact(t, report))
		}
	}
}

func TestDoctorWorkspaces(t *testing.T) {
	box := newSandbox(t)
	put(t, filepath.Join(box.project, "package.json"), `{"workspaces":["packages/*"]}`)
	name := "application\r\ncontinued\u2028section\u2029end"
	manifestFile := filepath.Join(box.project, "packages", "application", "package.json")
	put(t, manifestFile, compact(t, map[string]string{"name": name}))
	if _, err := box.run("doctor"); err != nil {
		t.Fatal(err)
	}
	contains(t, box.stdout.String(), `Workspace  application\r\ncontinued\u2028section\u2029end (packages/application)`)
	first := box.doctorJSON()["workspaces"].([]any)[0].(map[string]any)
	if first["name"] != name {
		t.Fatal(first)
	}
	put(t, manifestFile, "{")
	for _, format := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		if _, err := box.run(format...); err != nil || box.stderr.Len() > 0 || strings.Contains(box.stdout.String(), box.root) {
			t.Fatal(err, box.stdout.String())
		}
		contains(t, box.stdout.String(), "workspace manifests")
	}
	put(t, filepath.Join(box.project, "packages", "healthy", "package.json"), `{"name":"@demo/healthy"}`)
	for _, selector := range []string{"@demo/healthy", "packages/healthy"} {
		report := box.doctorJSON("--workspace", selector)
		if compact(t, report["workspaces"]) != `[{"location":"packages/healthy","name":"@demo/healthy","project":null}]` || report["workspaceReason"] != nil {
			t.Fatal(selector, compact(t, report))
		}
	}
	report := box.doctorJSON("--workspace", "packages/application")
	contains(t, compact(t, report), `"workspaces":[]`, "workspace manifests")
}

func TestDoctorArgumentsAndClients(t *testing.T) {
	box := newSandbox(t)
	for _, args := range [][]string{{"--editor", "unknown"}, {"--workspace", filepath.Join(box.project, "missing")}} {
		_, err := box.run(append([]string{"doctor"}, args...)...)
		wanted := map[string]string{"--editor": "Choose one of the VSIX editors", "--workspace": "Invalid --workspace selector"}[args[0]]
		if err == nil || !strings.Contains(err.Error(), wanted) || box.stdout.Len() > 0 {
			t.Fatal(args, err)
		}
	}
	t.Setenv("TERM_PROGRAM", "vscode")
	for _, client := range []string{"nvim", "helix", "vim", "emacs", "jetbrains", "sublime", "zed", "stdio"} {
		report := box.doctorJSON("--editor", client)
		editor := report["editor"].(map[string]any)
		if report["selectionAdvice"] != nil || editor["status"] != "check-server" || editor["editor"] != client ||
			!strings.Contains(editor["reason"].(string), "setup --editor "+client) {
			t.Fatal(client, compact(t, report))
		}
	}
	t.Setenv("VSCODE_GIT_ASKPASS_NODE", "/opt/trae/trae")
	if _, err := box.run("doctor", "--editor", "nvim"); err != nil {
		t.Fatal(err)
	}
	contains(t, box.stdout.String(), "--editor trae", ":checkhealth vim.lsp", "tsconfig.json")
}

func TestExtensionStatus(t *testing.T) {
	for _, test := range []struct{ output, expected, status, version, reason string }{
		{"other.editor@1.2.3\r\nloadwise.loadwise@0.6.2", "0.7.0", "mismatch", "0.6.2", "Rerun loadwise editor setup"},
		{"loadwise.loadwise@0.10.0", "0.7.0", "mismatch", "0.10.0", "Update the Loadwise CLI"},
		{"Loadwise.loadwise@0.7.0", "0.7.0", "matching", "0.7.0", ""},
		{"other.editor@1.2.3", "0.7.0", "missing", "", "setup --editor"},
		{"other.editor@1.2.3\nIbrahimHafez1.loadwise@0.10.3", "0.11.0", "legacy", "", "Only the old IbrahimHafez1.loadwise extension is installed. Run loadwise editor setup again"},
		{"ibrahimhafez1.loadwise@0.10.3\r\nloadwise.loadwise@0.11.0", "0.11.0", "legacy", "0.11.0", "reports every finding twice"},
	} {
		status, version, reason := extensionStatus(test.output, test.expected)
		if status != test.status || version != test.version || !strings.Contains(reason, test.reason) {
			t.Error(test.output, status, version, reason)
		}
	}
}

// doctor compares engines.node as a lower bound only.
func TestTheNodeRangeIsOneDoctorReads(t *testing.T) {
	object, ok := readObject(filepath.Join("..", "..", "..", "package.json"))
	if !ok {
		t.Fatal("no package.json")
	}
	bound, lower := strings.CutPrefix(manifestOf(object).nodeRange, ">=")
	if version, valid := semverValid(bound); !lower || !valid || version != bound {
		t.Fatalf("doctor cannot read the Node range %q", manifestOf(object).nodeRange)
	}
}

func TestStalledNpmFallsBack(t *testing.T) {
	box := newSandbox(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	box.env.NodePath = self
	t.Setenv("npm_execpath", put(t, filepath.Join(box.root, "npm", "npm-cli.js"), "npm"))
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	t.Setenv("NODE_ENV", "stall")
	limit := installTimeout
	installTimeout = 500 * time.Millisecond
	defer func() { installTimeout = limit }()
	began := time.Now()
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil || time.Since(began) > 20*time.Second {
		t.Fatal(err, time.Since(began))
	}
	contains(t, box.stderr.String(), "could not install the Loadwise server")
	if entries, err := os.ReadDir(filepath.Dir(box.env.serverDestination())); err != nil || len(entries) != 0 {
		t.Fatal("the staging folder stays", entries, err)
	}
}

func TestCompetingWriters(t *testing.T) {
	defer func() { beforeReplace, linkFile = func(string) {}, os.Link }()
	box := newSandbox(t)
	box.projectInstall()
	install := func() error {
		_, err := box.env.setupTask(box.project, box.env.cliEntry(), false)
		return err
	}
	original := "{\n  \"tasks\": [ { \"label\": \"build\" } ]\n}\n"

	// An edit saved between reading and replacing the task file survives.
	put(t, box.tasks(), original)
	beforeReplace = func(file string) { put(t, file, "// edited\n"+original) }
	if err := install(); err == nil || !strings.Contains(err.Error(), "changed during setup") || read(t, box.tasks()) != "// edited\n"+original {
		t.Fatal(err)
	}
	// Another setup cannot publish while this one holds the claim.
	put(t, box.tasks(), original)
	var second error
	beforeReplace = func(string) {
		beforeReplace = func(string) {}
		second = install()
	}
	if err := install(); err != nil {
		t.Fatal(err)
	}
	if _, busy := errors.AsType[*fixwrite.ClaimBusyError](second); !busy {
		t.Fatal(second)
	}
	// Another setup's same task counts as success.
	installed := read(t, box.tasks())
	put(t, box.tasks(), original)
	beforeReplace = func(file string) { put(t, file, installed) }
	if err := install(); err != nil || read(t, box.tasks()) != installed {
		t.Fatal(err)
	}
	beforeReplace = func(string) {}
	// Without hard links a new task file is copied, and never over one the editor just made.
	linkFile = func(string, string) error { return fs.ErrPermission }
	if err := os.Remove(box.tasks()); err != nil {
		t.Fatal(err)
	}
	if err := install(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(box.tasks()); err != nil {
		t.Fatal(err)
	}
	linkFile = func(_, file string) error { put(t, file, "mine"); return fs.ErrPermission }
	if err := install(); err == nil || !strings.Contains(err.Error(), "changed during setup") || read(t, box.tasks()) != "mine" {
		t.Fatal(err)
	}
	// A publish a killed setup left linked is recovered.
	linkFile = os.Link
	put(t, box.tasks(), installed)
	stage := filepath.Join(box.project, ".vscode", ".tasks.json.00000000-0000-0000-0000-000000000000.tmp")
	if err := os.Link(box.tasks(), stage); err != nil {
		t.Fatal(err)
	}
	if err := install(); err != nil || exists(stage) {
		t.Fatal(err)
	}

	// An edit saved while a plugin upgrade is staged survives it.
	plugin := filepath.Join(box.home, "plugin", "loadwise.vim")
	if _, err := writeManagedConfig(plugin, `"`, "one\n"); err != nil {
		t.Fatal(err)
	}
	beforeReplace = func(file string) { put(t, file, "mine") }
	if _, err := writeManagedConfig(plugin, `"`, "two\n"); err == nil || read(t, plugin) != "mine" {
		t.Fatal(err)
	}
}

// launcherAt installs a launcher of the command below root and returns its bin folder and what it resolves to.
func launcherAt(t *testing.T, root, command, executable string) (string, editorLauncher) {
	t.Helper()
	bin := filepath.Join(root, "bin")
	if runtime.GOOS != "windows" {
		return bin, editorLauncher{executable: put(t, filepath.Join(bin, command), "#!/bin/sh\n"), args: []string{}}
	}
	script := put(t, filepath.Join(root, "resources", "app", "out", "cli.js"), "cli")
	put(t, filepath.Join(bin, command+".cmd"), "\"%~dp0..\\"+executable+"\" \"%~dp0..\\resources\\app\\out\\cli.js\" %*\r\n")
	return bin, editorLauncher{executable: put(t, filepath.Join(root, executable), "exe"), args: []string{script}}
}

func TestLauncherDiscovery(t *testing.T) {
	for _, known := range products {
		box := newSandbox(t)
		for _, command := range known.commands {
			root := filepath.Join(box.root, command)
			bin, wanted := launcherAt(t, root, command, known.exes[0])
			shadow, _ := launcherAt(t, filepath.Join(root, "node_modules", "dependency"), command, known.exes[0])
			t.Setenv("PATH", shadow+string(os.PathListSeparator)+bin)
			wanted.product = known.name
			found, err := launcherOf(known.name)
			if err != nil || compact(t, []any{found.product, found.executable, found.args}) != compact(t, []any{wanted.product, wanted.executable, wanted.args}) {
				t.Fatal(command, found, wanted, err)
			}
		}
	}
}

func TestQoderBridge(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("batch launchers are Windows")
	}
	box := newSandbox(t)
	install := filepath.Join(box.root, "Programs", "Qoder IDE")
	bin, _ := launcherAt(t, install, "code", "Qoder IDE.exe")
	bridge := filepath.Join(bin, "qoder.cmd")
	t.Setenv("LOCALAPPDATA", box.root)
	t.Setenv("PATH", "")
	found := func() bool { _, err := launcherOf("qoder"); return err == nil }
	if found() {
		t.Fatal("no bridge yet")
	}
	put(t, bridge, "set \"BRIDGE_NATIVE=%~dp0elsewhere\\code.cmd\"\r\n")
	if found() {
		t.Fatal("a redirected bridge")
	}
	put(t, bridge, "set \"BRIDGE_NATIVE=%~dp0code.cmd\"\r\n\"%BRIDGE_NATIVE%\" %*\r\n")
	if launcher, err := launcherOf("qoder"); err != nil || launcher.executable != filepath.Join(install, "Qoder IDE.exe") {
		t.Fatal(launcher, err)
	}
	launcherAt(t, install, "code", "Code.exe")
	if found() {
		t.Fatal("VS Code is not Qoder")
	}
}

func TestUnixLaunchers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable bits are POSIX")
	}
	box := newSandbox(t)
	bin, _ := launcherAt(t, filepath.Join(box.root, "stable"), "code", "Code")
	t.Setenv("PATH", bin)
	if _, err := launcherOf("code-insiders"); err == nil {
		t.Fatal("stable VS Code on PATH is not Insiders")
	}
	bundle := filepath.Join(box.home, "Applications", "Visual Studio Code - Insiders.app", "Contents", "Resources", "app", "bin", "code")
	put(t, bundle, "#!/bin/sh\n")
	hostSystem = "darwin"
	defer func() { hostSystem = runtime.GOOS }()
	if launcher, err := launcherOf("code-insiders"); err != nil || !strings.HasSuffix(launcher.executable, "Visual Studio Code - Insiders.app/Contents/Resources/app/bin/code") {
		t.Fatal(launcher, err)
	}
	if err := os.Chmod(bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	if launcher, err := launcherOf("code-insiders"); err == nil && launcher.executable == bundle {
		t.Fatal("a launcher needs the executable bit")
	}
}
