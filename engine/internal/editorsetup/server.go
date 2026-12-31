package editorsetup

// The per-user install of the language server.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// installTimeout is a variable so that a test can stall npm.
var installTimeout = 5 * time.Minute

const (
	maxManifestBytes = 1024 * 1024
)

var (
	serverPackage = filepath.Join("node_modules", "loadwise")
	serverCli     = filepath.Join(serverPackage, "dist", "bin", "loadwise.js")
)

type serverCommand struct {
	command string
	cli     string
}

func (server serverCommand) args() []string { return []string{server.cli, "lsp", "--stdio"} }
func (server serverCommand) argv() []string {
	return append([]string{server.command}, server.args()...)
}

func editorDataDirectory() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(firstNonEmpty(absoluteSetting("LOCALAPPDATA"), filepath.Join(homeDirectory(), "AppData", "Local")),
			"loadwise", "editor")
	case "darwin":
		return filepath.Join(homeDirectory(), "Library", "Application Support", "loadwise", "editor")
	}
	return filepath.Join(firstNonEmpty(absoluteSetting("XDG_DATA_HOME"), filepath.Join(homeDirectory(), ".local", "share")),
		"loadwise", "editor")
}

// serverDestination is the folder of this version's per-user install.
func (env *Env) serverDestination() string {
	own, _ := env.manifest()
	return filepath.Join(editorDataDirectory(), "servers", own.version+"-"+nodePlatform()+"-"+nodeArch())
}

func (env *Env) serverCli() string { return filepath.Join(env.serverDestination(), serverCli) }

// serverVersionOf is the version of a per-user install that cli belongs to: a generated task can still use a previous
// install for this user and platform.
func (env *Env) serverVersionOf(cli string) (string, bool) {
	if !isAbsolute(cli) {
		return "", false
	}
	servers := filepath.Dir(env.serverDestination())
	relative, err := filepath.Rel(servers, cli)
	if err != nil {
		return "", false
	}
	install, _, _ := strings.Cut(relative, string(filepath.Separator))
	suffix := "-" + nodePlatform() + "-" + nodeArch()
	platformFolder := install
	if runtime.GOOS == "windows" {
		platformFolder = strings.ToLower(install)
	}
	if !strings.HasSuffix(platformFolder, suffix) ||
		system.FileKey(cli) != system.FileKey(filepath.Join(servers, install, serverCli)) {
		return "", false
	}
	return semverValid(install[:len(install)-len(suffix)])
}

// installedVersion is serverVersion: the version a server's package.json claims, "" when the install cannot be used.
func (env *Env) installedVersion(manifestFile string) string {
	if !accessibleFile(manifestFile, false) {
		return ""
	}
	source, ok, err := fixwrite.ReadBoundedText(manifestFile, maxManifestBytes)
	if err != nil || !ok || source == "" {
		return ""
	}
	metadata, ok := parseObject(source)
	own, ownErr := env.manifest()
	if !ok || ownErr != nil || metadata.Str("name") != own.name {
		return ""
	}
	version, valid := semverValid(metadata.Str("version"))
	if !valid || semverCompare(version, own.version) != 0 {
		return version
	}
	// A checkout and a later release can share a version. A release must retain its own engine pins.
	if own.hasEngine && !reflect.DeepEqual(normalizeValue(metadata.Get("loadwiseEngine")), normalizeValue(own.engine)) {
		return ""
	}
	override, overridden := os.LookupEnv("LOADWISE_ENGINE_BINARY")
	if _, found := env.engineBinary(filepath.Dir(manifestFile), override, overridden); !found {
		return ""
	}
	return version
}

type serverStatus struct {
	status, version, reason string
}

// statusOfServer: setup and doctor must agree on whether a versioned installation can be used.
func (env *Env) statusOfServer(installation string) serverStatus {
	if !exists(installation) {
		return serverStatus{status: "missing", reason: "For a separate language server, run loadwise editor setup --editor <name>. The VSIX bundles its own server."}
	}
	cli := filepath.Join(installation, serverCli)
	programs := filepath.Dir(cli)
	version := env.installedVersion(filepath.Join(filepath.Dir(filepath.Dir(programs)), "package.json"))
	const repair = "Move the affected per-user server installation aside, then rerun loadwise editor setup for your editor."
	if version == "" || !accessibleFile(cli, false) ||
		!accessibleFile(filepath.Join(programs, "go-check.js"), false) {
		return serverStatus{status: "incomplete", reason: "Server files are missing or unreadable, or the package is inconsistent. " + repair}
	}
	own, _ := env.manifest()
	if semverCompare(version, own.version) != 0 {
		return serverStatus{status: "mismatch", version: version, reason: "The per-user server version differs from the CLI. " + repair}
	}
	return serverStatus{status: "available", version: version}
}

// npmCommand launches the npm JavaScript entry directly, so paths never need cmd.exe quoting.
func (env *Env) npmCommand() ([]string, error) {
	current := absoluteSetting("npm_execpath")
	if current != "" && filepath.Base(current) == "npm-cli.js" && accessibleFile(current, false) {
		return []string{env.NodePath, current}, nil
	}
	if runtime.GOOS != "windows" {
		return []string{"npm"}, nil
	}
	for _, directory := range append([]string{filepath.Dir(env.NodePath)}, absolutePathEntries()...) {
		if candidate := filepath.Join(directory, "node_modules", "npm", "bin", "npm-cli.js"); accessibleFile(candidate, false) {
			return []string{env.NodePath, candidate}, nil
		}
	}
	return nil, errors.New("Loadwise editor setup needs npm to prepare the language server. Install npm alongside Node.js and rerun setup.")
}

// stageCheckoutEngine: npm packs the checkout without engine/bin. A release instead installs its pinned platform package.
func (env *Env) stageCheckoutEngine(checkout, installed string) error {
	own, err := env.manifest()
	if err != nil {
		return err
	}
	if own.hasEngine || !exists(filepath.Join(checkout, "engine", "go.mod")) {
		return nil
	}
	// The editor may start outside this shell. Prefer a durable build over its temporary override.
	if _, found := env.engineBinary(installed, "", false); found {
		return nil
	}
	engine, found := env.engineBinary(checkout, "", false)
	if !found {
		override, overridden := os.LookupEnv("LOADWISE_ENGINE_BINARY")
		if _, found := env.engineBinary(installed, override, overridden); found {
			return nil
		}
		return lwconfig.NewUsageError("Build the checkout engine with npm run build:engine before editor setup.")
	}
	target := filepath.Join(installed, "engine", "bin")
	if err := os.MkdirAll(target, 0o777); err != nil {
		return err
	}
	return copyExclusive(engine, filepath.Join(target, filepath.Base(engine)))
}

// copyExclusive is copyFile with COPYFILE_EXCL: it keeps the source's permissions and never replaces a file.
func copyExclusive(source, target string) error {
	input, err := observed.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, output.Close())
}

// ensureServer is ensureEditorServer: it installs this version for the user unless a usable install is there.
func (env *Env) ensureServer() (serverCommand, error) {
	destination := env.serverDestination()
	versions := filepath.Dir(destination)
	command := serverCommand{command: env.NodePath, cli: env.serverCli()}
	switch existing := env.statusOfServer(destination); existing.status {
	case "available":
		return command, nil
	case "missing":
	default:
		return command, lwconfig.NewUsageError(existing.reason)
	}
	if err := os.MkdirAll(versions, 0o777); err != nil {
		return command, err
	}
	stage, err := os.MkdirTemp(versions, ".install-")
	if err != nil {
		return command, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := env.installServer(stage); err != nil {
		return command, err
	}
	if err := env.stageCheckoutEngine(env.PackageRoot, filepath.Join(stage, serverPackage)); err != nil {
		return command, err
	}
	if env.statusOfServer(stage).status != "available" {
		return command, lwconfig.NewUsageError("npm prepared an incomplete or mismatched Loadwise server. Rerun editor setup.")
	}
	if err := fixwrite.RenameWithRetry(stage, destination, nil); err != nil {
		// Concurrent setups may finish the same immutable version while this one is preparing it.
		if env.statusOfServer(destination).status != "available" {
			return command, err
		}
	}
	return command, nil
}

// installServer packs the running distribution, including an unreleased checkout or npx install, into stage instead
// of linking back to an evictable package cache.
func (env *Env) installServer(stage string) error {
	npm, err := env.npmCommand()
	if err != nil {
		return err
	}
	argv := append(npm, "install", "--prefix", stage, "--install-links", "--global=false", "--prefer-offline",
		"--omit=dev", "--include=optional", "--ignore-scripts", "--no-bin-links", "--no-audit", "--no-fund", "--no-save",
		env.PackageRoot)
	limited, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	child := exec.CommandContext(limited, argv[0], argv[1:]...)
	var stderr bytes.Buffer
	child.Dir, child.Env, child.Stderr = stage, networkEnvironment(), &stderr
	child.WaitDelay = time.Second
	if err := child.Run(); err != nil {
		return errors.New("Command failed: " + strings.Join(argv, " ") + "\n" + stderr.String())
	}
	return nil
}
