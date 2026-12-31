package editorsetup

// The generated "Loadwise: watch" task in .vscode/tasks.json.

import (
	"crypto/rand"
	"errors"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	tasksVersion   = "2.0.0"
	taskLabel      = "Loadwise: watch"
	ownerPrefix    = "loadwise-"
	selfScanConfig = "./scripts/self-scan/loadwise.config.json"
)

func (env *Env) isLoadwiseCheckout(directory string) bool {
	real, err := realpath(directory)
	own, ownErr := realpath(env.PackageRoot)
	return err == nil && ownErr == nil && real == own && exists(filepath.Join(directory, selfScanConfig))
}

// projectCli is a task-compatible install in the project or a folder above it, "" when there is none.
func (env *Env) projectCli(directory string) string {
	if env.isLoadwiseCheckout(directory) {
		return "./dist/bin/loadwise.js"
	}
	portable := true
	for folder := directory; ; folder = filepath.Dir(folder) {
		distribution := filepath.Join(folder, "node_modules/loadwise/dist")
		installed := filepath.Join(distribution, "bin/loadwise.js")
		// Older installed packages can launch the CLI but cannot produce the built-in matcher format.
		if isFile(installed) && isFile(filepath.Join(distribution, "lib/shared/formats/editor.js")) {
			if !portable {
				return installed
			}
			relative, err := filepath.Rel(directory, installed)
			if err != nil {
				return installed
			}
			if relative = filepath.ToSlash(relative); strings.HasPrefix(relative, "../") {
				return relative
			}
			return "./" + relative
		}
		if exists(filepath.Join(folder, ".git")) {
			portable = false
		}
		if folder == filepath.Dir(folder) {
			return ""
		}
	}
}

func object(pairs ...any) *jsv.Object {
	built := jsv.NewObject()
	for index := 0; index < len(pairs); index += 2 {
		built.Set(pairs[index].(string), pairs[index+1])
	}
	return built
}

// workspaceTask leaves the owner unset for portable tasks so editors isolate each folder's diagnostics.
func (env *Env) workspaceTask(directory string, owner jsv.Value, cli string) *jsv.Object {
	args := []any{cli, "check", "--watch", "--format", "editor"}
	if env.isLoadwiseCheckout(directory) {
		args = append(args, "--config", selfScanConfig)
	}
	matcher := jsv.NewObject()
	if owner != nil {
		matcher.Set("owner", owner)
	}
	matcher.Set("source", "Loadwise")
	matcher.Set("fileLocation", "absolute")
	matcher.Set("pattern", object("regexp", formats.EditorProblemPattern, "line", 1.0, "column", 2.0, "severity", 3.0,
		"code", 4.0, "message", 5.0, "file", 6.0))
	matcher.Set("background", object(
		"beginsPattern", object("regexp", formats.EditorScanBeginPattern, "file", 1.0),
		"endsPattern", "^"+formats.EditorScanEnd+"$"))
	return object("label", taskLabel, "type", "process", "command", "node", "args", args,
		"options", object("cwd", "${workspaceFolder}"), "isBackground", true,
		"runOptions", object("runOn", "folderOpen"),
		"presentation", object("revealProblems", "always", "panel", "dedicated"),
		"problemMatcher", matcher)
}

// generatedCli is the CLI of a task that setup generated and nobody has customized.
func (env *Env) generatedCli(directory string, entry jsv.Value) (string, bool) {
	task, ok := entry.(*jsv.Object)
	if !ok {
		return "", false
	}
	matcher := task.Object("problemMatcher")
	args, isArray := task.Array("args")
	if matcher == nil || !isArray || len(args) == 0 {
		return "", false
	}
	cli, ok := args[0].(string)
	if !ok {
		return "", false
	}
	var owner jsv.Value
	if matcher.Has("owner") {
		text, isString := matcher.Str("owner"), false
		if _, isString = matcher.String("owner"); !isString || !strings.HasPrefix(text, ownerPrefix) {
			return "", false
		}
		owner = text
	}
	if !reflect.DeepEqual(normalizeValue(task), normalizeValue(env.workspaceTask(directory, owner, cli))) {
		return "", false
	}
	return cli, true
}

// canMigrateCli: a moved or removed install can still be migrated. User-supplied wrapper scripts are left alone.
func (env *Env) canMigrateCli(cli string) bool {
	if cli == env.cliEntry() {
		return true
	}
	const installed = "/node_modules/loadwise/dist/bin/loadwise.js"
	prefix, ok := strings.CutSuffix(strings.ReplaceAll(cli, `\`, "/"), installed)
	if !ok {
		return false
	}
	return windowsAbsolute.MatchString(cli) || prefix == "." ||
		!slices.ContainsFunc(strings.Split(prefix, "/"), func(part string) bool { return part != ".." })
}

// windowsAbsolute is path.win32.isAbsolute.
var windowsAbsolute = lazyregexp.MustCompile(`^(?:[\\/]|[A-Za-z]:[\\/])`)

func cliArgument(task *jsoncNode) *jsoncNode {
	arguments := propertiesNamed(task, "args")
	if len(arguments) != 1 || arguments[0].kind != "array" || len(arguments[0].members) == 0 {
		return nil
	}
	if first := arguments[0].members[0].value; first.kind == "string" {
		return first
	}
	return nil
}

func lineEndingOf(source string) string {
	if strings.Contains(source, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func insertFirst(source string, opening int, item, indent string, populated bool) string {
	ending := lineEndingOf(source)
	lines := strings.Split(item, "\n")
	for index := range lines {
		lines[index] = indent + lines[index]
	}
	comma := ""
	if populated {
		comma = ","
	}
	return source[:opening+1] + ending + strings.Join(lines, ending) + comma + ending + source[opening+1:]
}

func (env *Env) patchTaskFile(directory, file, source, cli string) (string, error) {
	task := env.workspaceTask(directory, nil, cli)
	if strings.TrimSpace(strings.ReplaceAll(source, "\uFEFF", " ")) == "" {
		return jsv.MustStringify(object("version", tasksVersion, "tasks", []any{task}), 2) + "\n", nil
	}
	root := parseJsonc(source)
	if root == nil {
		return "", errors.New("Expected a JSONC object in " + file + ".")
	}
	config, ok := root.value.(*jsv.Object)
	if !ok {
		return "", errors.New("Expected a JSONC object in " + file + ".")
	}
	if config.Has("version") && config.Str("version") != tasksVersion {
		return "", errors.New("Expected tasks version " + tasksVersion + " in " + file + ".")
	}
	tasks, isArray := config.Array("tasks")
	if config.Has("tasks") && !isArray {
		return "", errors.New("Expected a tasks array in " + file + ".")
	}
	if root.kind != "object" {
		return "", errors.New("Expected a JSONC object in " + file + ".")
	}
	withVersion := func(text string) string {
		if config.Has("version") {
			return text
		}
		return insertFirst(text, root.start, `  "version": "`+tasksVersion+`"`, "", true)
	}
	properties := propertiesNamed(root, "tasks")
	if len(properties) > 1 {
		return "", errors.New("Expected one tasks array in " + file + ".")
	}
	if len(properties) == 0 {
		fields := jsv.NewObject()
		if !config.Has("version") {
			fields.Set("version", tasksVersion)
		}
		fields.Set("tasks", []any{task})
		text := jsv.MustStringify(fields, 2)
		return insertFirst(source, root.start, text[2:len(text)-2], "", len(root.members) > 0), nil
	}
	array := properties[0]
	if array.kind != "array" {
		return "", errors.New("Expected a tasks array in " + file + ".")
	}
	existing := []int{}
	for index, entry := range tasks {
		if labelled(entry) {
			existing = append(existing, index)
		}
	}
	if len(existing) == 1 {
		oldCli, generated := env.generatedCli(directory, tasks[existing[0]])
		if generated && oldCli == cli {
			return withVersion(source), nil
		}
		original := cliArgument(array.members[existing[0]].value)
		if generated && original != nil && original.value == oldCli && env.canMigrateCli(oldCli) {
			return withVersion(source[:original.start] + jsv.Quote(cli) + source[original.end:]), nil
		}
	}
	if len(existing) > 0 {
		return "", errors.New(`The task "` + taskLabel + `" already exists in ` + file + ". Keep it or rename it before running setup.")
	}
	return withVersion(insertFirst(source, array.start, jsv.MustStringify(task, 2), "    ", len(array.members) > 0)), nil
}

func labelled(entry jsv.Value) bool {
	task, ok := entry.(*jsv.Object)
	return ok && task.Str("label") == taskLabel
}

var stageName = lazyregexp.MustCompile(`^\.tasks\.json\.[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\.tmp$`)

// recoverTaskLink removes the staged name of a task file a killed setup left linked.
func recoverTaskLink(file string) {
	folder := filepath.Dir(file)
	if info, err := observed.Lstat(folder); err != nil || !info.IsDir() {
		return
	}
	task, err := observed.Lstat(file)
	if err != nil || !task.Mode().IsRegular() || fixwrite.HardLinkCount(file, task) < 2 {
		return
	}
	entries, err := observed.ReadDir(folder)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !stageName.MatchString(entry.Name()) {
			continue
		}
		sibling := filepath.Join(folder, entry.Name())
		staged, err := observed.Lstat(sibling)
		if err == nil && staged.Mode().IsRegular() && os.SameFile(staged, task) {
			_ = os.Remove(sibling)
		}
	}
}

func checkTaskFolder(folder string) error {
	if isLink(folder) {
		return errors.New("Refusing to follow a linked workspace task folder: " + folder + ".")
	}
	return nil
}

// readTaskFile is nil when there is no task file.
func readTaskFile(file string) (*string, error) {
	if err := checkTaskFolder(filepath.Dir(file)); err != nil {
		return nil, err
	}
	info, err := observed.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || fixwrite.HardLinkCount(file, info) > 1 {
		return nil, errors.New("Expected a regular workspace task file at " + file + ".")
	}
	text, err := fixwrite.ReadText(file)
	return &text, err
}

type taskFileChanged struct{ file string }

func (changed *taskFileChanged) Error() string {
	return changed.file + " changed during setup. Run setup again."
}

func linkNewTaskFile(file, after string) error {
	temporary := fixwrite.TemporarySibling(file)
	defer func() { _ = os.Remove(temporary) }()
	if err := writeExclusive(temporary, after); err != nil {
		return err
	}
	err := linkFile(temporary, file)
	// A file system without hard links copies instead. A rename could overwrite a task created by the editor while
	// setup was staging ours.
	if err != nil && !errors.Is(err, fs.ErrExist) {
		err = writeExclusive(file, after)
	}
	if errors.Is(err, fs.ErrExist) {
		return &taskFileChanged{file}
	}
	return err
}

func writeExclusive(file, text string) error {
	output, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	_, err = output.WriteString(text)
	return errors.Join(err, output.Close())
}

func (env *Env) keepServer(cli, fallback string) bool {
	installed, ok := env.serverVersionOf(cli)
	if !ok {
		return false
	}
	if fallback == env.cliEntry() {
		return true
	}
	requested, ok := env.serverVersionOf(fallback)
	return ok && semverCompare(installed, requested) >= 0
}

// setupTask writes the workspace task and returns its file. With requireLocal, "" means neither the project nor an
// up-to-date task has a CLI, and the per-user server must be provisioned first.
func (env *Env) setupTask(directory, fallback string, requireLocal bool) (string, error) {
	folder := filepath.Join(directory, ".vscode")
	file := filepath.Join(folder, "tasks.json")
	if err := checkTaskFolder(folder); err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o777); err != nil {
		return "", err
	}
	written := ""
	err := fixwrite.WithReversalLock(folder, ".loadwise-tasks", func() error {
		recoverTaskLink(file)
		before, err := readTaskFile(file)
		if err != nil {
			return err
		}
		local := env.projectCli(directory)
		selected := local
		if selected == "" {
			selected = fallback
		}
		if selected == "" {
			selected = env.serverCli()
		}
		matches := func(cli string) bool { return cli == selected || (local == "" && env.keepServer(cli, selected)) }
		text := ""
		if before != nil {
			text = *before
		}
		if text != "" {
			if _, running := env.workspaceRunner(directory, matches, before); running {
				written = file
				return nil
			}
		}
		// Report conflicts on the first pass, before downloading a server for an unusable task.
		after, err := env.patchTaskFile(directory, file, text, selected)
		if err != nil {
			return err
		}
		if local == "" && requireLocal {
			return nil
		}
		written = file
		if before != nil && after == *before {
			return nil
		}
		if before == nil {
			err = linkNewTaskFile(file, after)
		} else {
			err = fixwrite.WriteResolvedFileAtomic(file, after, func() error {
				beforeReplace(file)
				current, err := readTaskFile(file)
				if err != nil {
					return err
				}
				if current == nil || *current != *before {
					return &taskFileChanged{file}
				}
				return nil
			})
		}
		if _, changed := errors.AsType[*taskFileChanged](err); changed {
			if _, running := env.workspaceRunner(directory, matches, nil); running {
				return nil
			}
		}
		return err
	})
	return written, err
}

// The seams let a test stand in for a competing writer and for a file system without hard links.
var (
	beforeReplace = func(string) {}
	linkFile      = os.Link
)

var retryDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond,
	80 * time.Millisecond, 160 * time.Millisecond, 320 * time.Millisecond}

// retryEditorWrite releases the claim before waiting, so a competing writer may publish meanwhile.
func retryEditorWrite(write func() (string, error)) (string, error) {
	for attempt := 0; ; attempt++ {
		written, err := write()
		if err == nil {
			return written, nil
		}
		_, busy := errors.AsType[*fixwrite.ClaimBusyError](err)
		code := system.ErrorCode(err)
		if !busy && code != "EPERM" && code != "EACCES" && code != "EBUSY" {
			return "", err
		}
		if attempt >= len(retryDelays) {
			if busy {
				return "", errors.New("Retry after the other editor finishes. " + err.Error())
			}
			return "", err
		}
		wait := retryDelays[attempt]
		if jitter, randomErr := rand.Int(rand.Reader, big.NewInt(int64(wait))); randomErr == nil {
			wait += time.Duration(jitter.Int64())
		}
		time.Sleep(wait)
	}
}

func (env *Env) recognizedCli(directory, cli string) bool {
	if _, ok := env.serverVersionOf(cli); ok {
		return true
	}
	return cli == firstNonEmpty(env.projectCli(directory), env.cliEntry())
}

// hasWorkspaceTask is whether the folder has the generated task, running the project's CLI or the per-user server.
func (env *Env) hasWorkspaceTask(directory string) bool {
	_, found := env.workspaceRunner(directory, func(cli string) bool { return env.recognizedCli(directory, cli) }, nil)
	return found
}

func (env *Env) configuredTaskCli(directory, taskVersion string, task jsv.Value) (string, bool) {
	if taskVersion != tasksVersion {
		return "", false
	}
	cli, ok := env.generatedCli(directory, task)
	if !ok || !env.recognizedCli(directory, cli) || !isFile(resolve(directory, cli)) {
		return "", false
	}
	return cli, true
}

func (env *Env) workspaceTaskServer(directory string) (string, bool) {
	return env.workspaceRunner(directory, func(cli string) bool {
		_, ok := env.serverVersionOf(cli)
		return ok
	}, nil)
}

func (env *Env) workspaceRunner(directory string, matches func(string) bool, source *string) (string, bool) {
	if source == nil {
		content, err := readTaskFile(filepath.Join(directory, ".vscode", "tasks.json"))
		if err != nil {
			return "", false
		}
		source = content
	}
	if source == nil || *source == "" {
		return "", false
	}
	root := parseJsonc(*source)
	if len(propertiesNamed(root, "tasks")) != 1 {
		return "", false
	}
	config, ok := root.value.(*jsv.Object)
	if !ok || config.Str("version") != tasksVersion {
		return "", false
	}
	entries, ok := config.Array("tasks")
	if !ok {
		return "", false
	}
	tasks := slices.DeleteFunc(slices.Clone(entries), func(entry any) bool { return !labelled(entry) })
	if len(tasks) != 1 {
		return "", false
	}
	cli, ok := env.generatedCli(directory, tasks[0])
	if !ok || !matches(cli) || !isFile(resolve(directory, cli)) {
		return "", false
	}
	return cli, true
}
