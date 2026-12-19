// Port of lib/reliability/throw-string-plan.ts.
package coreresource2

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	ruleresource "github.com/microsoft/typescript-go/loadwise/internal/rules/rel/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// ThrowStringPlan is the name of the `throwStringPlan` symbol key, as finding.SetPlan takes it.
const ThrowStringPlan = "throwString"

// ThrowStringFinding is a Finding that may carry the throwStringPlan plan
// (finding.SetPlan(ThrowStringPlan, *ThrowStringPlanValue)).
type ThrowStringFinding = rule.Finding

// ThrowStringSource is `Pick<SourceFile, 'text' | 'fileName'>`: only the text and name of the source, which is all the
// fix reads, so the plan can cross to another thread.
type ThrowStringSource struct {
	Text     string
	FileName string
}

// ThrowStringPlanValue is the value stored under the throwStringPlan key.
type ThrowStringPlanValue struct {
	Source   ThrowStringSource
	Snapshot model.FixSourceSnapshot
	Edit     model.TextEdit
}

const errorName = "Error"

var globalNames = map[string]bool{"globalThis": true, "global": true, "window": true, "self": true}

// projectErrorSourcesState is the value of the `projectErrorSources` WeakMap of the TypeScript, which has an entry per
// program even when the snapshot is undefined.
type projectErrorSourcesState struct {
	known    bool
	snapshot *model.FixSourceSnapshot
}

var projectErrorSources = rule.NewKey[*projectErrorSourcesState]("coreresource2.project-error-sources")

func changesGlobalErrorBinding(root *ast.Node) bool {
	current := ruleresource.OutermostWrapper(root)
	for {
		access := parentOf(current)
		if !(access != nil && coresyntaxAccess(access)) || expressionOf(access) != current {
			return true
		}
		member, ok := coresyntaxast.StaticMemberName(access)
		if !ok {
			return true
		}
		current = ruleresource.OutermostWrapper(access)
		writes := ast.IsAssignmentTarget(current) || ast.IsDeleteExpression(parentOf(current))
		if member == errorName || !globalNames[member] {
			return member == errorName && writes
		}
		if writes {
			return true
		}
	}
}

// coresyntaxAccess is `ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)`.
func coresyntaxAccess(node *ast.Node) bool {
	return node.Kind == ast.KindPropertyAccessExpression || node.Kind == ast.KindElementAccessExpression
}

func hasGlobalErrorWrite(sourceFile *ast.SourceFile, checker *checker.Checker, expected *ast.Symbol) bool {
	changed := false
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if node.Kind != ast.KindIdentifier {
			return false
		}
		if node.Text() == errorName && ast.IsAssignmentTarget(ruleresource.OutermostWrapper(node)) && sharedmisc.SymbolOf(node, checker) == expected {
			changed = true
			return true
		}
		if !globalNames[node.Text()] || !coresyntaxast.IsUnshadowedGlobal(node, node.Text(), checker) {
			return false
		}
		changed = changesGlobalErrorBinding(node)
		return changed
	}, nil)
	return changed
}

func isUnderProject(root string, file string) bool {
	relative := rule.RelativePosix(root, file)
	return relative != ".." && !strings.HasPrefix(relative, "../") && !isAbsolutePath(relative)
}

// isAbsolutePath is path.isAbsolute(relative) for the forward-slash text RelativePosix gives: a root, or a drive when
// the file is on another drive than the project.
func isAbsolutePath(text string) bool {
	return strings.HasPrefix(text, "/") || (len(text) > 2 && text[1] == ':' && text[2] == '/' && isASCIILetter(text[0]))
}

func isASCIILetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

func captureProjectSnapshot(fileSystem vfs.FS, program *compiler.Program, sources []*ast.SourceFile) *model.FixSourceSnapshot {
	options := program.Options()
	compilerConfig := options.ConfigFilePath
	files := make([]string, 0, len(sources))
	texts := make([]string, 0, len(sources))
	for _, source := range sources {
		files = append(files, source.FileName())
		texts = append(texts, source.Text())
	}
	root := path.Dir(files[0])
	if compilerConfig != "" {
		root = path.Dir(compilerConfig)
	}
	inventory, ok := projectInventory(fileSystem, root, compilerConfig != "")
	if !ok {
		return nil
	}
	for _, file := range files {
		if !isUnderProject(root, file) {
			return nil
		}
	}
	if compilerConfig != "" {
		expectedSources := jskit.NewSet[string]()
		for _, file := range files {
			expectedSources.Add(resolvePath(file))
		}
		config := perfmisc.ConfigInputs(fileSystem, compilerConfig, inventory.directories, expectedSources)
		if config == nil {
			return nil
		}
		if parsed := program.CommandLine(); parsed != nil && parsed.ConfigFile != nil && parsed.ConfigFile.SourceFile != nil {
			text, known := config.Get(resolvePath(compilerConfig))
			if !known || text != parsed.ConfigFile.SourceFile.Text() {
				return nil
			}
		}
		config.Each(func(filename string, text string) {
			files = append(files, hostPath(filename))
			texts = append(texts, text)
		})
	}
	hash := sourceHash(texts)
	snapshot := &model.FixSourceSnapshot{Files: files, Hash: hash, Membership: &model.FixSourceMembership{Root: root, Hash: inventory.hash}}
	// Align the compiler's source texts, the config read set and the inventory before offering an edit.
	if sourceSnapshotMatches(fileSystem, snapshot) {
		return snapshot
	}
	return nil
}

// Returns nil where the TS returns undefined.
func safeProjectSources(fileSystem vfs.FS, program *compiler.Program, checker *checker.Checker, constructor *ast.Symbol) *model.FixSourceSnapshot {
	state := projectErrorSources.InProgram(rule.ProgramOf(program), func() *projectErrorSourcesState { return &projectErrorSourcesState{} })
	if state.known {
		return state.snapshot
	}
	// The native adapter's getToolingSourceFiles: the source inputs outside node_modules.
	sources := []*ast.SourceFile{}
	for _, source := range program.GetSourceFiles() {
		if coresyntaxast.IsSourceInput(source.FileName()) && !nodeModulesFolder.Test(source.FileName()) && !source.IsDeclarationFile {
			sources = append(sources, source)
		}
	}
	var snapshot *model.FixSourceSnapshot
	if len(sources) > 0 {
		hasWrite := false
		for _, source := range sources {
			if hasGlobalErrorWrite(source, checker, constructor) {
				hasWrite = true
				break
			}
		}
		if !hasWrite {
			snapshot = captureProjectSnapshot(fileSystem, program, sources)
		}
	}
	state.known = true
	state.snapshot = snapshot
	return snapshot
}

var nodeModulesFolder = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")
var identifierCharacter = jsre.MustCompile(`[\w$]`, "")

// fileSystem is added because the project snapshot reads the project's files. Returns nil where the TS returns
// undefined. The edit offsets are UTF-16 code units, as the fix machinery of Node reads them.
func PlanThrownString(fileSystem vfs.FS, literal *ast.Node, checker *checker.Checker, program *compiler.Program) *ThrowStringPlanValue {
	// Replacing a literal inside a type assertion or satisfies expression can make it invalid.
	operand := literal
	for isKind(parentOf(operand), ast.KindParenthesizedExpression) {
		operand = parentOf(operand)
	}
	if !isKind(parentOf(operand), ast.KindThrowStatement) || tsx.FindAncestor(literal, func(node *ast.Node) bool { return node.Kind == ast.KindWithStatement }) != nil {
		return nil
	}
	constructor := checker.ResolveName(errorName, literal, ast.SymbolFlagsValue, false)
	if constructor == nil {
		return nil
	}
	declarations := constructor.Declarations
	inDefaultLibrary := func(declaration *ast.Node) bool { return rule.IsDefaultLibrary(checker, sourceFileOf(declaration)) }
	hasDefaultLibraryDeclaration := false
	hasOtherDeclaration := false
	for _, declaration := range declarations {
		if inDefaultLibrary(declaration) {
			hasDefaultLibraryDeclaration = true
		}
		if declaration.Kind != ast.KindInterfaceDeclaration && !inDefaultLibrary(declaration) {
			hasOtherDeclaration = true
		}
	}
	if !hasDefaultLibraryDeclaration || hasOtherDeclaration {
		return nil
	}
	source := sourceFileOf(literal)
	start := tsx.Start(source, literal)
	prefix := ""
	if start > 0 && identifierCharacter.Test(source.Text()[start-1:start]) {
		prefix = " "
	}
	snapshot := safeProjectSources(fileSystem, program, checker, constructor)
	if snapshot == nil || !containsString(snapshot.Files, source.FileName()) {
		return nil
	}
	return &ThrowStringPlanValue{
		Source:   ThrowStringSource{Text: source.Text(), FileName: source.FileName()},
		Snapshot: *snapshot,
		Edit: model.TextEdit{
			Start: tsx.UTF16Offset(source.Text(), start),
			End:   tsx.UTF16Offset(source.Text(), literal.End()),
			Text:  prefix + "new Error(" + tsx.Text(source, literal) + ")",
		},
	}
}

func containsString(list []string, text string) bool {
	for _, item := range list {
		if item == text {
			return true
		}
	}
	return false
}

// The helpers below are the functions of lib/shared/fix/*.ts that stay in Node, written against the file system the
// engine reports to Node so the plan can be built here.
// TODO(F-scan-program): Node keeps projectInventory (fix-project-membership.ts), sourceHash, sourceSnapshotMatches and
// boundedSnapshotReader (fix-source-snapshot.ts) and readBoundedFixText (read-fix-text.ts); the Go engine receives the
// same facts through the outcome. Until then they run on the file system's bytes, as stored (a byte order mark is
// kept, as Buffer.toString keeps it), and a directory entry that is a link is found through the listing's symlink set.

const (
	inventoryEntryLimit      = 16_384
	inventoryConfigByteLimit = 1024 * 1024
	snapshotByteLimit        = 8 * 1024 * 1024
	byteOrderMark            = "\uFEFF"
	windowsPathSeparator     = "\\"
)

var projectSourceFile = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
var projectConfigFile = jsre.MustCompile(`^(?:package\.json|(?:ts|js)config(?:[.-].*)?\.jsonc?)$`, "i")
var declarationFile = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")
var sha256Hex = jsre.MustCompile(`^[\da-f]{64}$`, "")

func isProjectConfigurationFile(file string) bool {
	return projectConfigFile.Test(path.Base(system.NormalizeSlashes(file))) || declarationFile.Test(file)
}

func isProjectMembershipFile(file string) bool {
	return projectSourceFile.Test(file) || isProjectConfigurationFile(file)
}

// resolvePath is path.resolve(file) for an absolute path, with forward slashes.
func resolvePath(file string) string {
	return path.Clean(system.NormalizeSlashes(file))
}

// hostPath is the form Node's path functions give an absolute path: backslashes on Windows.
func hostPath(posixPath string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(posixPath, "/", windowsPathSeparator)
	}
	return posixPath
}

type inventoryResult struct {
	hash        string
	directories *jskit.Map[string, perfmisc.DirectoryEntries]
}

// projectInventory is projectInventory of fix-project-membership.ts; ok is false where it returns undefined.
func projectInventory(fileSystem vfs.FS, root string, storeDirectories bool) (result inventoryResult, ok bool) {
	directories := jskit.NewMap[string, perfmisc.DirectoryEntries]()
	entries := []string{}
	remaining := inventoryEntryLimit
	configBytes := inventoryConfigByteLimit
	record := func(filename string) bool {
		relative := hostPath(rule.RelativePosix(root, filename))
		if !isProjectConfigurationFile(filename) {
			entries = append(entries, relative)
			return true
		}
		text, readable := readBoundedFixText(fileSystem, filename, configBytes)
		if !readable {
			return false
		}
		configBytes -= len(text)
		digest := sha256.Sum256([]byte(text))
		entries = append(entries, relative+":"+hex.EncodeToString(digest[:]))
		return true
	}
	var visit func(directory string) bool
	visit = func(directory string) bool {
		listing := fileSystem.GetAccessibleEntries(directory)
		var contents *perfmisc.DirectoryEntries
		if storeDirectories {
			contents = &perfmisc.DirectoryEntries{Files: []string{}, Directories: []string{}}
			// Registered before its children, as the TypeScript does; the final lists replace the empty ones.
			directories.Set(resolvePath(directory), *contents)
			defer func() { directories.Set(resolvePath(directory), *contents) }()
		}
		visitEntry := func(name string, isDirectory bool) bool {
			remaining--
			if remaining < 0 {
				return false
			}
			if lowerName := jskit.ToLowerCase(name); lowerName == ".git" || lowerName == "node_modules" {
				return true
			}
			filename := path.Join(directory, name)
			if isDirectory {
				if contents != nil {
					contents.Directories = append(contents.Directories, name)
				}
				if !visit(filename) {
					return false
				}
			} else if contents != nil {
				contents.Files = append(contents.Files, name)
			}
			// A link can admit source from outside the inventory or conceal new entries.
			if _, isLink := listing.Symlinks[name]; isLink {
				return false
			}
			return isDirectory || !isProjectMembershipFile(name) || record(filename)
		}
		for _, name := range listing.Files {
			if !visitEntry(name, false) {
				return false
			}
		}
		for _, name := range listing.Directories {
			if !visitEntry(name, true) {
				return false
			}
		}
		return true
	}
	if !fileSystem.DirectoryExists(root) || !visit(resolvePath(root)) {
		return inventoryResult{}, false
	}
	jskit.SortStrings(entries)
	digest := sha256.Sum256([]byte(jskit.JSONStringify(entries)))
	return inventoryResult{hash: hex.EncodeToString(digest[:]), directories: directories}, true
}

// readBoundedFixText is readBoundedFixText of lib/shared/fix/read-fix-text.ts: the text of a regular file of at most
// maximumBytes that is valid UTF-8.
func readBoundedFixText(fileSystem vfs.FS, file string, maximumBytes int) (string, bool) {
	contents, ok := rule.ReadFileBytes(fileSystem, system.NormalizeSlashes(file))
	if !ok || len(contents) > maximumBytes || !utf8.Valid(contents) {
		return "", false
	}
	return string(contents), true
}

// sourceHash is sourceHash of fix-source-snapshot.ts.
func sourceHash(texts []string) string {
	hash := sha256.New()
	for _, source := range texts {
		text := strings.TrimPrefix(source, byteOrderMark)
		hash.Write([]byte(jskit.NumberToString(float64(tsx.UTF16Len(text))) + ":"))
		hash.Write([]byte(text))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// sourceSnapshotMatches is sourceSnapshotMatches(snapshot, boundedSnapshotReader(readBoundedFixText)) of
// fix-source-snapshot.ts with the default root resolution.
func sourceSnapshotMatches(fileSystem vfs.FS, snapshot *model.FixSourceSnapshot) bool {
	if len(snapshot.Files) == 0 || !sha256Hex.Test(snapshot.Hash) {
		return false
	}
	for _, file := range snapshot.Files {
		if file == "" || strings.Contains(file, "\x00") {
			return false
		}
	}
	if membership := snapshot.Membership; membership != nil {
		if membership.Root == "" || strings.Contains(membership.Root, "\x00") || !sha256Hex.Test(membership.Hash) {
			return false
		}
		inventory, ok := projectInventory(fileSystem, membership.Root, false)
		if !ok || inventory.hash != membership.Hash {
			return false
		}
	}
	// boundedSnapshotReader: one byte budget for every file of the snapshot.
	remaining := snapshotByteLimit
	texts := make([]string, 0, len(snapshot.Files))
	for _, file := range snapshot.Files {
		text, ok := readBoundedFixText(fileSystem, file, remaining)
		remaining -= len(text)
		if !ok || remaining < 0 {
			return false
		}
		texts = append(texts, text)
	}
	return sourceHash(texts) == snapshot.Hash
}
