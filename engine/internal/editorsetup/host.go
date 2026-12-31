package editorsetup

// The host check of editor doctor: the selected distribution is verified before its launcher runs.

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// The npm package does not include the desktop extension manifest. A test checks this range against it.
const (
	requiredAPI     = "^1.101.0"
	requiredFrom    = "1.101.0-0"
	requiredBefore  = "2.0.0-0"
	maxProductBytes = 1024 * 1024
)

type hostStatus struct {
	status, version, api, reason string
}

// report keeps the key order of the object doctor-host.ts builds for each status.
func (host hostStatus) report() *jsv.Object {
	object := jsv.NewObject(jsv.Member{Key: "status", Value: host.status}, jsv.Member{Key: "required", Value: requiredAPI})
	if host.status == "unknown" || host.status == "unsafe" || host.status == "wrong-editor" {
		object.Set("reason", host.reason)
	}
	setIfPresent(object, "version", host.version)
	setIfPresent(object, "api", host.api)
	if host.status == "incompatible" {
		object.Set("reason", host.reason)
	}
	return object
}

func setIfPresent(object *jsv.Object, key, value string) {
	if value != "" {
		object.Set(key, value)
	}
}

// Windows script paths include any build-hash directory. Unix launchers live in bin/.
func applicationDirectory(launcher editorLauncher) (string, error) {
	if len(launcher.args) > 0 {
		script, err := realpath(launcher.args[0])
		return filepath.Dir(filepath.Dir(script)), err
	}
	executable, err := realpath(launcher.executable)
	root := filepath.Dir(filepath.Dir(executable))
	if filepath.Base(root) == "app" {
		return root, err
	}
	return filepath.Join(root, "resources", "app"), err
}

// projectFileGuard answers whether a file belongs to the project, the working folder or a dependency.
func (env *Env) projectFileGuard(directory string) (func(file string) (bool, error), error) {
	roots := []string{}
	for _, root := range []string{directory, env.Cwd} {
		real, err := realpath(root)
		if err != nil {
			return nil, err
		}
		roots = append(roots, root, real)
	}
	return func(file string) (bool, error) {
		real, err := realpath(file)
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc([]string{file, real}, func(candidate string) bool {
			return slices.Contains(strings.Split(strings.ToLower(candidate), string(filepath.Separator)), "node_modules") ||
				slices.ContainsFunc(roots, func(root string) bool { return system.IsPathInsideOrEqual(root, candidate) })
		}), nil
	}, nil
}

// These forks identify the release separately from the VS Code base in product.version.
var releaseFields = map[string]string{"qoder": "productVersion", "antigravity-ide": "ideVersion",
	"windsurf": "windsurfVersion", "positron": "positronVersion", "trae": "appVersion"}

func productVersion(metadata *jsv.Object, key string) string {
	version, _ := semverValid(metadata.Str(key))
	return version
}

func hostVersions(editor string, metadata *jsv.Object) (version, api string) {
	release := ""
	if field, listed := releaseFields[editor]; listed {
		release = productVersion(metadata, field)
	}
	// Cursor and Kiro store a fork release in version and use different casing for the API.
	var base jsv.Value
	if release != "" || editor == "code" || editor == "code-insiders" || editor == "codium" {
		base = metadata.Get("version")
	}
	for _, key := range []string{"vscodeVersion", "vsCodeVersion"} {
		if value := metadata.Get(key); value != nil && !jsv.IsUndefined(value) {
			base = value
			break
		}
	}
	text, _ := base.(string)
	api, _ = semverValid(text)
	return firstNonEmpty(release, productVersion(metadata, "version")), api
}

func productID(applicationName string) string {
	name := strings.ToLower(applicationName)
	switch name {
	case "devin-desktop":
		return "windsurf"
	case "qoder-ide":
		return "qoder"
	}
	return canonicalEditor(name)
}

// doctorHost verifies the selected local distribution before its launcher is executed. File errors and malformed JSON
// may hold machine paths or arbitrary metadata, so they all answer "unknown".
func (env *Env) doctorHost(editor string, launcher editorLauncher, directory string) hostStatus {
	unknown := hostStatus{status: "unknown",
		reason: "Cannot verify the editor or its VS Code API. Check Help > About and put the official CLI first on PATH."}
	application, err := applicationDirectory(launcher)
	if err != nil {
		return unknown
	}
	filename := filepath.Join(application, "product.json")
	inProject, err := env.projectFileGuard(directory)
	if err != nil {
		return unknown
	}
	for _, file := range append(append([]string{launcher.executable}, launcher.args...), filename) {
		inside, err := inProject(file)
		if err != nil {
			return unknown
		}
		if inside {
			return hostStatus{status: "unsafe",
				reason: "Skipped a project or dependency launcher. Put an editor installed outside the workspace first on PATH."}
		}
	}
	source, ok, err := fixwrite.ReadBoundedText(filename, maxProductBytes)
	if err != nil || !ok || source == "" {
		return unknown
	}
	metadata, ok := parseObject(source)
	if !ok {
		return unknown
	}
	applicationName, ok := metadata.String("applicationName")
	if !ok {
		return unknown
	}
	if productID(applicationName) != editor {
		return hostStatus{status: "wrong-editor",
			reason: "Launcher metadata identifies another editor. Check --editor and the order of editors on PATH."}
	}
	version, api := hostVersions(editor, metadata)
	if api == "" {
		unknown.version = version
		return unknown
	}
	if semverCompare(api, requiredFrom) < 0 || semverCompare(api, requiredBefore) >= 0 {
		return hostStatus{status: "incompatible", version: version, api: api, reason: "Loadwise requires VS Code API " +
			requiredAPI + ". Update the editor or run loadwise editor setup --no-extension --editor " + editor + "."}
	}
	return hostStatus{status: "compatible", version: version, api: api}
}
