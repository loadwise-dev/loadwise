package agentinit

// `agent init --hook block|warn|off`: runs `loadwise check --staged` from the git pre-commit hook. The block is marked
// so other hooks' text survives.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/tomledit"
)

const (
	executableMode = 0o755
	binary         = "node_modules/.bin/" + toolName
	checkCommand   = binary + " check --staged"
)

var (
	hookMarkers = markers{"# >>> " + toolName + " pre-commit (managed by `" + toolName + " agent init --hook`)",
		"# <<< " + toolName + " pre-commit"}
	lefthookFiles = []string{"lefthook.yml", "lefthook.yaml", ".lefthook.yml"}
	// An unindented `exit` or `exec command` ends the script, so nothing after it runs. `exec` with only redirections
	// continues; indented lines are taken to sit inside a branch or function.
	unconditionalExitLine = jsre.MustCompile(`^(?:exit(?:\s+[^\s;#]+)?\s*|exec\s+[^\s<>&\d][^;#]*)(?:;\s*)?(?:#.*)?$`, "")
	blankOrCommentLine    = jsre.MustCompile(`^\s*(?:#.*)?$`, "")
	shebang               = jsre.MustCompile(`^#!.*\n?`, "")
	// A shell named directly, with a Windows path, or through env with its options and variables.
	shellShebang = regexp.MustCompile(`^#![ \t]*(?:(?:[A-Za-z]:[^\r\n]*|\S*)[/\\])?` +
		`(?:env(?:\.exe)?[ \t]+(?:(?:-\S+|\w+=\S*)[ \t]+)*(?:\S*/)?)?(?:sh|bash|dash|ash|zsh|m?ksh(?:93)?)(?:\.exe)?(?:\s|$)`)
)

func gitOutput(directory string, args ...string) (string, error) {
	result := system.RunGit(directory, args)
	if result.NotFound {
		return "", refusal("git is required for --hook.")
	}
	if result.Status == nil || *result.Status != 0 {
		return "", refusal("--hook needs a git repository: " + jskit.Trim(result.Stderr))
	}
	return jskit.Trim(result.Stdout), nil
}

func shellDoubleQuote(text string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	for _, character := range text {
		if strings.ContainsRune("\\\"$`", character) {
			quoted.WriteByte('\\')
		}
		quoted.WriteRune(character)
	}
	quoted.WriteByte('"')
	return quoted.String()
}

// shellDirectoryTarget keeps cd inside this checkout even when CDPATH includes other worktrees.
func shellDirectoryTarget(projectPath string) string {
	if projectPath == "." {
		return projectPath
	}
	return "./" + projectPath
}

// hookBlock never calls `exit 0`: other tools' blocks may follow it in the same hook.
func hookBlock(mode, projectPath string) string {
	onFindings := "|| true"
	if mode == "block" {
		onFindings = "|| exit 1"
	}
	lines := []string{
		hookMarkers.start,
		"( cd " + shellDoubleQuote(shellDirectoryTarget(projectPath)) + " && if [ -x " + binary + " ]; then",
		"    " + checkCommand + " " + onFindings,
	}
	if projectPath != "." {
		up := strings.Split(projectPath, "/")
		for index := range up {
			up[index] = ".."
		}
		rootBinary := strings.Join(up, "/") + "/" + binary
		lines = append(lines, "  elif [ -x "+rootBinary+" ]; then", "    "+rootBinary+" check --staged "+onFindings)
	}
	lines = append(lines, `  else echo "`+toolName+`: not installed here, skipped"; fi ) `+onFindings, hookMarkers.end)
	return strings.Join(lines, "\n")
}

func lineStarts(text string) []int {
	starts := []int{}
	for start := 0; start < len(text); {
		starts = append(starts, start)
		next := strings.IndexByte(text[start:], '\n')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return starts
}

func lineAt(text string, start int) string {
	line, _, _ := strings.Cut(text[start:], "\n")
	return strings.TrimSuffix(line, "\r")
}

func hasExitBefore(text string, offset int) bool {
	before := text[:offset]
	return slices.ContainsFunc(lineStarts(before), func(start int) bool {
		return unconditionalExitLine.Test(lineAt(before, start))
	})
}

// trailingExitOffset is the offset of a final `exit 0` (or other unconditional exit), so the block can run before it;
// -1 when there is none.
func trailingExitOffset(text string) int {
	for _, start := range slices.Backward(lineStarts(text)) {
		if blankOrCommentLine.Test(lineAt(text, start)) {
			continue
		}
		if unconditionalExitLine.Test(lineAt(text, start)) {
			return start
		}
		break
	}
	return -1
}

func insertHookBlock(existing, block string) string {
	offset := trailingExitOffset(existing)
	if offset < 0 {
		return tomledit.WithoutTrailingLineFeeds(existing) + "\n\n" + block + "\n"
	}
	before := existing[:offset]
	if before != "" {
		before = tomledit.WithoutTrailingLineFeeds(before) + "\n\n"
	}
	return before + block + "\n\n" + existing[offset:]
}

// withHookBlock puts the block in the hook text. unreachable: an exit the block cannot be placed before still precedes
// it. A block that sits after an exit is moved before a trailing exit.
func withHookBlock(existing string, block string) (text string, unreachable bool) {
	if jskit.Trim(existing) == "" {
		return "#!/bin/sh\n\n" + block + "\n", false
	}
	inPlace, found := replaceBlocks(existing, hookMarkers, &block)
	if found && !hasExitBefore(inPlace, strings.Index(inPlace, hookMarkers.start)) {
		return inPlace, false
	}
	base := existing
	if found {
		base, _ = replaceBlocks(existing, hookMarkers, nil)
	}
	text = insertHookBlock(base, block)
	return text, hasExitBefore(text, strings.Index(text, hookMarkers.start))
}

// stagedCheckCommand is the shell command for a hook the user edits.
func stagedCheckCommand(mode, projectPath string) string {
	command := "cd " + shellDoubleQuote(shellDirectoryTarget(projectPath)) + " && " + checkCommand
	if mode != "block" {
		command += " || true"
	}
	return command
}

// otherLanguageInstructions is for a hook whose first line names something other than a shell; the block would break it.
func otherLanguageInstructions(filename, existing, mode, projectPath string) string {
	return strings.Join([]string{
		filename + " is not a shell script (" + lineAt(existing, 0) + "), so it was not edited. " +
			"Have it run this shell command from the repository root, and fail when the command fails:",
		"  " + stagedCheckCommand(mode, projectPath),
	}, "\n")
}

func lefthookInstructions(configName, mode, projectPath string) string {
	command := stagedCheckCommand(mode, projectPath)
	return strings.Join([]string{
		configName + " found, so it was not edited. Add this under pre-commit.commands:",
		"  " + toolName + ":",
		"    run: '" + strings.ReplaceAll(command, "'", "''") + "'",
	}, "\n")
}

// resolveFrom is path.resolve(base, target).
func resolveFrom(base, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	if isAbsolute(target) {
		return filepath.Clean(filepath.VolumeName(base) + target)
	}
	return filepath.Join(base, target)
}

// usesHusky: a temporary hooksPath may be staging a worktree hook before it becomes active. Husky's managed hook is
// kept when the persistent setting still points to its shim.
func usesHusky(gitRoot, husky, hooksDirectory string) bool {
	if info, err := observed.Stat(husky); err != nil || !info.IsDir() {
		return false
	}
	shim := filepath.Join(husky, "_")
	if hooksDirectory == shim {
		return true
	}
	config := system.RunGit(gitRoot, []string{"config", "--show-scope", "--get-all", "core.hooksPath"})
	if config.Status != nil && *config.Status == 1 {
		return true
	}
	if config.Status == nil || *config.Status != 0 {
		return false
	}
	scopes := strings.Split(strings.ReplaceAll(jskit.TrimEnd(config.Stdout), "\r\n", "\n"), "\n")
	// RunGit disables hooks on config reads with its own command-line override, naming this executable. Only that final
	// override is ignored when detecting an otherwise unconfigured checkout.
	if own, err := os.Executable(); err == nil && scopes[len(scopes)-1] == "command\t"+own {
		scopes = scopes[:len(scopes)-1]
	}
	if len(scopes) == 0 {
		return true
	}
	if !strings.HasPrefix(scopes[len(scopes)-1], "command\t") {
		return false
	}
	for _, entry := range slices.Backward(scopes) {
		if strings.HasPrefix(entry, "command\t") {
			continue
		}
		_, value, _ := strings.Cut(entry, "\t")
		return resolveFrom(gitRoot, value) == shim
	}
	return false
}

func hookFilename(gitRoot string) (string, error) {
	hooks, err := gitOutput(gitRoot, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	husky := filepath.Join(gitRoot, ".husky")
	hooksDirectory := resolveFrom(gitRoot, hooks)
	if usesHusky(gitRoot, husky, hooksDirectory) {
		return filepath.Join(husky, "pre-commit"), nil
	}
	return filepath.Join(hooksDirectory, "pre-commit"), nil
}

// removeHook deletes the hook when nothing but a shebang remains, since init created it.
func removeHook(filename, existing string) (string, error) {
	remaining, found := replaceBlocks(existing, hookMarkers, nil)
	if !found {
		return "No " + toolName + " pre-commit block to remove.", nil
	}
	afterShebang := remaining
	if match := shebang.Exec(remaining); match != nil {
		line, _ := match.Group(0)
		afterShebang = remaining[len(line):]
	}
	if jskit.Trim(afterShebang) == "" {
		if err := os.Remove(filename); err != nil {
			return "", err
		}
		return "Removed " + filename + ", which held only the " + toolName + " block.", nil
	}
	if err := fixwrite.WriteFileAtomic(filename, remaining, nil); err != nil {
		return "", err
	}
	return "Removed the " + toolName + " block from " + filename + ".", nil
}

func resolvedGitPath(gitRoot, option string) (string, error) {
	output, err := gitOutput(gitRoot, "rev-parse", option)
	if err != nil {
		return "", err
	}
	return fixwrite.RealTarget(resolveFrom(gitRoot, output))
}

func isSharedWorktreeHook(gitRoot, resolvedHook string) (bool, error) {
	commonDir, err := resolvedGitPath(gitRoot, "--git-common-dir")
	if err != nil {
		return false, err
	}
	if !samePath(filepath.Join(commonDir, "hooks", "pre-commit"), resolvedHook) {
		return false, nil
	}
	gitDir, err := resolvedGitPath(gitRoot, "--git-dir")
	if err != nil {
		return false, err
	}
	return !samePath(commonDir, gitDir), nil
}

func sharedHookInstructions(mode string) string {
	changeScope := "If the shared hooks directory is inside the primary checkout, rerun this command in the corresponding project there to update the hook for all worktrees that inherit it."
	verifyBlock := "confirm the Loadwise block is present in .loadwise-hooks/pre-commit"
	if mode == off {
		changeScope = "To remove Loadwise only here, prepare a local copy before changing this checkout’s routing."
		verifyBlock = "confirm the Loadwise block is absent from .loadwise-hooks/pre-commit"
	}
	return strings.Join([]string{
		"This Git hook is shared with other worktrees.",
		changeScope,
		"Keep existing hook-manager routing. For unmanaged hooks, prepare operator-owned, ignored and untracked .loadwise-hooks with every existing check and its trusted helper files.",
		"Run this command with a temporary core.hooksPath override, " + verifyBlock + ", and test the replacement hooks before switching Git to them.",
		"See the linked Git worktrees guide for keeping copied checks current and restoring inherited routing.",
		"Only after verification, with worktree-specific configuration enabled (see \"git help worktree\"), run:\n" +
			"  git config --worktree core.hooksPath .loadwise-hooks",
	}, " ")
}

// InstallHook writes, updates or removes the pre-commit block of the repository around projectRoot and says what it
// did. mode is block, warn or off.
func InstallHook(projectRoot, mode string) (string, error) {
	defer scanservice.EnableGit()()
	if mode != "block" && mode != "warn" && mode != off {
		return "", mistake("--hook must be block, warn or off.")
	}
	absolute, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", err
	}
	resolvedProject, err := fixwrite.RealTarget(absolute)
	if err != nil {
		return "", err
	}
	topLevel, err := gitOutput(resolvedProject, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	gitRoot, err := fixwrite.RealTarget(topLevel)
	if err != nil {
		return "", err
	}
	// The hook runs under sh, which needs forward slashes even on Windows.
	projectPath := system.RelativePosix(gitRoot, resolvedProject)
	if projectPath == "" {
		projectPath = "."
	}
	if mode != off {
		for _, name := range lefthookFiles {
			if PathExists(filepath.Join(gitRoot, name)) {
				return lefthookInstructions(name, mode, projectPath), nil
			}
		}
	}
	filename, err := hookFilename(gitRoot)
	if err != nil {
		return "", err
	}
	resolvedHook, err := fixwrite.RealTarget(filename)
	if err != nil {
		return "", err
	}
	if leavesRoot(relativePath(gitRoot, resolvedHook)) {
		shared, err := isSharedWorktreeHook(gitRoot, resolvedHook)
		if err != nil {
			return "", err
		}
		if shared {
			return "", refusal(sharedHookInstructions(mode))
		}
		return "", refusal("Refusing to write git hook outside repository root: " + filename)
	}
	return writeHook(filename, mode, projectPath)
}

func writeHook(filename, mode, projectPath string) (string, error) {
	existing, exists, err := readUserText(filename)
	if errors.Is(err, errNotUTF8) {
		return "", mistake(filename + ": " + notUTF8Reason)
	}
	if err != nil {
		return "", err
	}
	if mode == off {
		return removeHook(filename, existing)
	}
	if strings.HasPrefix(existing, "#!") && !shellShebang.MatchString(existing) {
		return "", refusal(otherLanguageInstructions(filename, existing, mode, projectPath))
	}
	next, unreachable := withHookBlock(existing, hookBlock(mode, projectPath))
	warning := ""
	if unreachable {
		warning = "\nWarning: " + filename + " runs `exit` or `exec` before the " + toolName + " block, so the block may not run."
	}
	if exists && next == existing {
		return filename + " is already up to date." + warning, nil
	}
	if err := makeDirectories(filepath.Dir(filename)); err != nil {
		return "", err
	}
	mode755 := executableMode
	if err := fixwrite.WriteFileAtomic(filename, next, &mode755); err != nil {
		return "", err
	}
	return "Wrote " + filename + " (" + mode + " mode)." + warning, nil
}
