package quality

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// noLoggerReason keeps an error report out of the default list: "use the project's logger" has nothing to point at.
const noLoggerReason = "No logging library or logger module was found in the project, so console is where its errors and warnings go."

var (
	// Methods that report a problem. Printing data (log, info, debug, dir, table, trace) stays a finding anywhere.
	problemReportMethods = map[string]bool{"warn": true, "error": true}
	// Libraries that log, and frameworks that ship their own logger. `debug` is silent unless switched on,
	// so it cannot carry an error report.
	loggingDependency = jsre.MustCompile(`^(?:bunyan|consola|log4js|loglevel|pino|pino-http|nestjs-pino|signale|winston|tslog|roarr|next-logger|next-axiom|fastify|payload|moleculer|egg|@nestjs\/(?:common|core)|@logtape\/logtape|@(?:medusajs|strapi|adonisjs)\/.+)$|(?:^|[\/-])(?:logger|logging)(?:$|-)`, "")
	// Where a project without a logging library keeps its own wrapper.
	loggerModuleFolders    = []string{"", "src", "src/lib", "src/utils", "src/server", "lib", "utils", "server", "app/services", "app/lib", "app/utils"}
	loggerModuleNames      = []string{"logger", "log", "logging", "logger.server"}
	loggerSubpaths         = []string{"./logger", "./log", "./logging"}
	loggerModuleExtensions = []string{".ts", ".js", "/index.ts", "/index.js"}
)

var (
	loggerFile    = regexp.MustCompile(`(?i)/(?:logger|logging)(?:\.server)?(?:/index)?\.[cm]?[jt]s$`)
	loggerFolder  = regexp.MustCompile(`(?i)/(?:logger|logging)(?:\.server)?$`)
	offeredLogger = regexp.MustCompile(`\bexport\s+(?:default\s+)?(?:const|let|function|class)\s+(?:log|logger|Logger|(?:create|make|get)Logger)\b|\bexport\s+default\s+logger\b|\bmodule\.exports\s*=\s*logger\b|\bexports\.(?:log|logger)\s*=|\bexport\s*\{[^}]*\blogger\b`)
	// requestLogger is a middleware that is itself called logger: `export const logger = async (req, res, next) =>`.
	requestLogger   = regexp.MustCompile(`\blogger\s*(?:=\s*(?:async\s*)?(?:function\s*\w*\s*)?)?\(\s*_?(?:req|request|ctx|context|c)\b`)
	unloadedFolders = jskit.NewSet("node_modules", "dist", "build", "out", "coverage")
)

var projectLoggerKey = rule.NewKey[*sync.Map]("quality.project-logger") // question and directory -> func() bool

// remembered answers a question about a directory once per scan, or once per program where programs may not share what
// they read: many files share a folder, and listing a package or expanding the globs of a workspace is slow.
func remembered(fileSystem vfs.FS, question string, directory string, answer func(vfs.FS, string) bool) bool {
	newAnswers := func() *sync.Map { return &sync.Map{} }
	var answers *sync.Map
	if carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan }); ok && carrier.LoadwiseScan() != nil && carrier.LoadwiseScan().SharesDiskAnswers {
		answers = projectLoggerKey.InScan(carrier.LoadwiseScan(), newAnswers)
	} else if program := rule.ProgramOfFS(fileSystem); program != nil {
		answers = projectLoggerKey.InProgram(program, newAnswers)
	} else {
		return answer(fileSystem, directory)
	}
	key := question + "\x00" + directory
	// Workers that ask together wait for one search instead of each listing the package.
	known, _ := answers.LoadOrStore(key, sync.OnceValue(func() bool { return answer(fileSystem, directory) }))
	return known.(func() bool)()
}

// importsLogger covers a wrapper kept outside the usual folders, which the file at hand already uses.
func importsLogger(sourceFile *ast.SourceFile) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) &&
			loggingDependency.Test(statement.ModuleSpecifier().Text())
	})
}

// lacksProjectLogger is true only for a file whose project lists dependencies and finds no logger in the package, the
// packages above it or their workspace. A project that lists no dependencies tells nothing, so it is false.
func lacksProjectLogger(fileSystem vfs.FS, fileName string, listed *model.LoggerFiles) bool {
	directory := tspath.GetDirectoryPath(system.NormalizeSlashes(fileName))
	return remembered(fileSystem, inventoryQuestion("lacking", listed), directory, func(files vfs.FS, folder string) bool {
		return searchProjectLogger(files, folder, listed)
	})
}

// inventoryQuestion keeps the answers of scans with different roots apart, because each has its own inventory.
func inventoryQuestion(question string, listed *model.LoggerFiles) string {
	if listed == nil {
		return question
	}
	return question + "\x00" + listed.Root
}

// searchProjectLogger walks up to the project's outermost folder: true when dependencies were seen and no logger was.
func searchProjectLogger(fileSystem vfs.FS, directory string, listed *model.LoggerFiles) bool {
	sawDependencies := false
	// Only the package of the file itself is searched in full: a private logger of another package is out of reach.
	searchFiles := func(files vfs.FS, root string) bool { return hasLoggerFile(files, root, listed) }
	leftPackage := false
	outermost := outermostFolder(fileSystem, directory)
	for {
		if hasLoggerModule(fileSystem, directory) {
			return false
		}
		if fileSystem.FileExists(tspath.CombinePaths(directory, "package.json")) {
			sawDependencies = sawDependencies || frontendlifecycle.ManifestDependencies(fileSystem, directory).Len() > 0
			if remembered(fileSystem, "workspace", directory, workspaceHasLogger) || !leftPackage && remembered(fileSystem, inventoryQuestion("logger-file", listed), directory, searchFiles) {
				return false
			}
			leftPackage = true
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory || directory == outermost {
			return sawDependencies
		}
		directory = parent
	}
}

// outermostFolder is the repository root. Without a repository it is the workspace root that declares the nearest
// package, or that package: a package.json further up, such as one in the home folder, is another project's.
func outermostFolder(fileSystem vfs.FS, directory string) string {
	nearestPackage, workspaceRoot := "", ""
	for {
		marker := tspath.CombinePaths(directory, ".git")
		if fileSystem.DirectoryExists(marker) || fileSystem.FileExists(marker) {
			return directory
		}
		if fileSystem.FileExists(tspath.CombinePaths(directory, "package.json")) {
			switch {
			case nearestPackage == "":
				nearestPackage = directory
			case workspaceRoot == "" && sharedcore.IsWorkspaceMember(fileSystem, directory, nearestPackage):
				workspaceRoot = directory
			}
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return cmp.Or(workspaceRoot, nearestPackage)
		}
		directory = parent
	}
}

func hasLoggerModule(fileSystem vfs.FS, directory string) bool {
	return slices.ContainsFunc(loggerModuleFolders, func(folder string) bool {
		base := tspath.CombinePaths(directory, folder)
		return slices.ContainsFunc(loggerModuleNames, func(name string) bool {
			return slices.ContainsFunc(loggerModuleExtensions, func(extension string) bool {
				return fileSystem.FileExists(tspath.CombinePaths(base, name+extension))
			})
		})
	})
}

// hasLoggerFile finds a logger kept in any other folder of a package. A file of that name can also be a middleware that
// logs requests or a set of types, so it has to offer a logger. One in a test or a script is not the project's.
func hasLoggerFile(fileSystem vfs.FS, root string, listed *model.LoggerFiles) bool {
	relative := func(file string) string { return strings.TrimPrefix(file, root+"/") }
	return slices.ContainsFunc(loggerFiles(fileSystem, root, listed), func(file string) bool {
		if !belongsToPackage(fileSystem, root, file) || frontendPath.Test(relative(file)) || nonProductionPath.Test(relative(file)) ||
			sharedmisc.TestPathKindInProject(fileSystem, file, relative) != sharedmisc.TestPathNone {
			return false
		}
		text, _ := fileSystem.ReadFile(file)
		return offeredLogger.MatchString(text) && !requestLogger.MatchString(text)
	})
}

// ListLoggerFiles picks the files named as a logger from the inventory of a scan, once for all its files.
func ListLoggerFiles(root string, inventory []string) *model.LoggerFiles {
	listed := &model.LoggerFiles{Root: strings.TrimSuffix(system.NormalizeSlashes(root), "/")}
	for _, file := range inventory {
		if path := listed.Root + "/" + file; loggerFile.MatchString(path) {
			listed.Files = append(listed.Files, path)
		}
	}
	return listed
}

// loggerFiles takes the inventory's word for the scanned folder: a search of the disk would also enter the folders the
// project ignores, and make a stored scan depend on every log file written there.
func loggerFiles(fileSystem vfs.FS, root string, listed *model.LoggerFiles) []string {
	if listed == nil {
		return usualLoggerFiles(fileSystem, root, func(string) bool { return false })
	}
	isListed := func(folder string) bool { return strings.HasPrefix(folder+"/", listed.Root+"/") }
	if isListed(root) {
		return listed.Files
	}
	return append(usualLoggerFiles(fileSystem, root, isListed), listed.Files...)
}

// usualLoggerFiles looks where a package outside the inventory most likely keeps its logger: the usual folders and the
// folders directly in src. Nothing tells which other folders are ignored, so it does not search them.
func usualLoggerFiles(fileSystem vfs.FS, root string, isListed func(folder string) bool) []string {
	files := []string{}
	subfolders := map[string][]string{}
	list := func(folder string) (folders []string) {
		if cached, known := subfolders[folder]; known {
			return cached
		}
		if isListed(folder) {
			return nil
		}
		entries := fileSystem.GetAccessibleEntries(folder)
		isLink := func(name string) bool { _, linked := entries.Symlinks[name]; return linked }
		for _, name := range entries.Files {
			if file := tspath.CombinePaths(folder, name); !isLink(name) && loggerFile.MatchString(file) {
				files = append(files, file)
			}
		}
		for _, name := range entries.Directories {
			if !isLink(name) && isLoadedFolder(name) {
				folders = append(folders, tspath.CombinePaths(folder, name))
			}
		}
		subfolders[folder] = folders
		return folders
	}
	candidates := list(tspath.CombinePaths(root, "src"))
	for _, folder := range loggerModuleFolders {
		candidates = append(candidates, tspath.CombinePaths(root, folder))
	}
	for _, candidate := range candidates {
		for _, folder := range list(candidate) {
			if loggerFolder.MatchString(folder) {
				list(folder)
			}
		}
	}
	return files
}

func isLoadedFolder(name string) bool {
	return !unloadedFolders.Has(name) && !strings.HasPrefix(name, ".")
}

// belongsToPackage leaves out the files of nested packages, which are projects of their own, and of folders that hold
// no source.
func belongsToPackage(fileSystem vfs.FS, root string, file string) bool {
	if !strings.HasPrefix(file, root+"/") {
		return false
	}
	for folder := tspath.GetDirectoryPath(file); len(folder) > len(root); folder = tspath.GetDirectoryPath(folder) {
		if !isLoadedFolder(tspath.GetBaseFileName(folder)) || fileSystem.FileExists(tspath.CombinePaths(folder, "package.json")) {
			return false
		}
	}
	return true
}

// workspaceHasLogger looks at a package and at every package it declares as a workspace member.
func workspaceHasLogger(fileSystem vfs.FS, root string) bool {
	if packageHasLogger(fileSystem, root) {
		return true
	}
	members := sharedcore.DeclaredWorkspaceDirectories(fileSystem, root, nil)
	return slices.ContainsFunc(members, func(member string) bool {
		return packageHasLogger(fileSystem, member) || publishesLogger(fileSystem, member)
	})
}

func packageHasLogger(fileSystem vfs.FS, root string) bool {
	return slices.ContainsFunc(frontendlifecycle.ManifestDependencies(fileSystem, root).Values(), loggingDependency.Test)
}

// publishesLogger is a workspace member offering its own logger: by its package name or an exported subpath.
func publishesLogger(fileSystem vfs.FS, root string) bool {
	parsed, err := system.ParseJsonFileOrdered(fileSystem, tspath.CombinePaths(root, "package.json"))
	manifest, isObject := parsed.(*jskit.Map[string, any])
	if err != nil || !isObject {
		return false
	}
	value, _ := manifest.Get("name")
	if name, isText := value.(string); isText && loggingDependency.Test(strings.ToLower(name)) {
		return true
	}
	section, _ := manifest.Get("exports")
	exports, hasExports := section.(*jskit.Map[string, any])
	return hasExports && slices.ContainsFunc(exports.Keys(), func(subpath string) bool {
		return slices.Contains(loggerSubpaths, subpath)
	})
}
