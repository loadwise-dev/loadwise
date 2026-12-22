package quality

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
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

var projectLoggerKey = rule.NewKey[*sync.Map]("quality.project-logger") // question and directory -> bool

// remembered answers a question about a directory once per scan, where programs may share what they read: many files
// share a folder, and expanding the workspace globs of a root is slow.
func remembered(fileSystem vfs.FS, question string, directory string, answer func(vfs.FS, string) bool) bool {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return answer(fileSystem, directory)
	}
	answers := projectLoggerKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	key := question + "\x00" + directory
	if known, found := answers.Load(key); found {
		return known.(bool)
	}
	fresh := answer(fileSystem, directory)
	answers.Store(key, fresh)
	return fresh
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
func lacksProjectLogger(fileSystem vfs.FS, fileName string) bool {
	directory := tspath.GetDirectoryPath(system.NormalizeSlashes(fileName))
	return remembered(fileSystem, "lacking", directory, searchProjectLogger)
}

// searchProjectLogger walks up to the project's outermost folder: true when dependencies were seen and no logger was.
func searchProjectLogger(fileSystem vfs.FS, directory string) bool {
	sawDependencies := false
	outermost := outermostFolder(fileSystem, directory)
	for {
		if hasLoggerModule(fileSystem, directory) {
			return false
		}
		if fileSystem.FileExists(tspath.CombinePaths(directory, "package.json")) {
			sawDependencies = sawDependencies || frontendlifecycle.ManifestDependencies(fileSystem, directory).Len() > 0
			if remembered(fileSystem, "workspace", directory, workspaceHasLogger) {
				return false
			}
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
