// Port of lib/performance/schema/prisma-owners.ts.
package ormprisma

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
)

type prismaDelegateInventory struct {
	delegatesByDirectory map[string]*jskit.Map[string, string]
	delegatesByOwner     map[string]*jskit.Map[string, string]
}

type prismaOwnerInventory struct {
	vfs.FS
	prismaDelegateInventory
	packagesByRepository    map[string][]string
	ownersBySourceDirectory map[string][]string
	schemas                 *jskit.Map[string, *model.PrismaSchema]
	currentDirectory        string
}

var schemaModelBlock = jsre.MustCompile(`^[ \t]*(?:model|view)[ \t]+(\w+)[ \t]*\{`, "gm")

const unreadableConsequence = "its Prisma schema models were skipped"

var ownerInventory = rule.NewKey[*prismaOwnerInventory]("R-perf-orm-prisma.owners")

// Keep each program's file dependency tracking intact, including when two programs
// discover the same schema. A raw FS outside analysis has no persistent cache.
func prismaFileSystem(context *rule.Context) vfs.FS {
	create := func() *prismaOwnerInventory {
		schemas := jskit.NewMap[string, *model.PrismaSchema]()
		if inventory := schema.SchemaInventory(context.Program); inventory != nil {
			schemas = inventory.Schemas
		}
		return &prismaOwnerInventory{
			FS: context.FS(), currentDirectory: context.Scan.CurrentDirectory,
			prismaDelegateInventory: delegateInventory(context.FS()),
			packagesByRepository:    make(map[string][]string),
			ownersBySourceDirectory: make(map[string][]string),
			schemas:                 schemas,
		}
	}
	if context.Program == nil {
		return ownerInventory.InFile(context, create)
	}
	return ownerInventory.InProgram(context.Program, create)
}

// Outside a scan nothing is cached: a module-level cache would never see a schema edit in a long-lived process.
func delegateInventory(fileSystem vfs.FS) prismaDelegateInventory {
	if inventory, ok := fileSystem.(*prismaOwnerInventory); ok {
		return inventory.prismaDelegateInventory
	}
	return prismaDelegateInventory{make(map[string]*jskit.Map[string, string]), make(map[string]*jskit.Map[string, string])}
}

// The inventory lives with the enclosing program instead of a module variable,
// so nested analyses already share it without affecting other goroutines.
func WithPrismaPackageInventory[Result any](scan func() Result) Result { return scan() }

func prismaResolvedPath(fileSystem vfs.FS, filename string) string {
	if inventory, ok := fileSystem.(*prismaOwnerInventory); ok {
		return tspath.GetNormalizedAbsolutePath(filename, inventory.currentDirectory)
	}
	return tspath.GetNormalizedAbsolutePath(filename, "")
}

func hasManifest(fileSystem vfs.FS, directory string) bool {
	manifest := tspath.CombinePaths(directory, "package.json")
	return fileSystem.FileExists(manifest) || fileSystem.DirectoryExists(manifest)
}

func isRepositoryRoot(fileSystem vfs.FS, directory string) bool {
	for _, marker := range []string{".git", "pnpm-workspace.yaml"} {
		path := tspath.CombinePaths(directory, marker)
		if fileSystem.FileExists(path) || fileSystem.DirectoryExists(path) {
			return true
		}
	}
	return false
}

func noteUnreadable(fileSystem vfs.FS, location, consequence string) {
	// TODO(F-scan-program): Node needs a failed read's error code, location and
	// consequence for noteUnreadable. The VFS currently reports only success.
}

func childDirectories(fileSystem vfs.FS, directory string) []string {
	entries := fileSystem.GetAccessibleEntries(directory)
	var children []string
	for _, name := range entries.Directories {
		if _, linked := entries.Symlinks[name]; linked || name == "node_modules" || strings.HasPrefix(name, ".") {
			continue
		}
		children = append(children, tspath.CombinePaths(directory, name))
	}
	return children
}

func repositoryPackages(fileSystem vfs.FS, root string) []string {
	inventory, _ := fileSystem.(*prismaOwnerInventory)
	if inventory != nil {
		if cached, ok := inventory.packagesByRepository[root]; ok {
			return cached
		}
	}
	topLevel := childDirectories(fileSystem, root)
	candidates := topLevel
	for _, directory := range topLevel {
		candidates = append(candidates, childDirectories(fileSystem, directory)...)
	}
	var packages []string
	for _, candidate := range candidates {
		if hasManifest(fileSystem, candidate) {
			packages = append(packages, candidate)
		}
	}
	if inventory != nil {
		inventory.packagesByRepository[root] = packages
	}
	return packages
}

// Client wrappers can live in the source's own package, an ancestor, or a nearby workspace
// package. The nearest repository marker bounds the search.
func schemaOwnerDirectories(fileSystem vfs.FS, sourceDirectory string) []string {
	// Native and JS source filenames may use different separators on Windows.
	directory := prismaResolvedPath(fileSystem, sourceDirectory)
	inventory, _ := fileSystem.(*prismaOwnerInventory)
	if inventory != nil {
		if cached, ok := inventory.ownersBySourceDirectory[directory]; ok {
			return cached
		}
	}
	owners := jskit.NewSet[string]()
	for current := directory; ; current = tspath.GetDirectoryPath(current) {
		if hasManifest(fileSystem, current) {
			owners.Add(current)
		}
		if isRepositoryRoot(fileSystem, current) {
			for _, workspacePackage := range repositoryPackages(fileSystem, current) {
				owners.Add(workspacePackage)
			}
			break
		}
		if tspath.GetDirectoryPath(current) == current {
			break
		}
	}
	result := owners.Values()
	if inventory != nil {
		inventory.ownersBySourceDirectory[directory] = result
	}
	return result
}
func readText(fileSystem vfs.FS, filename string) string {
	text, ok := fileSystem.ReadFile(filename)
	if !ok {
		noteUnreadable(fileSystem, filename, unreadableConsequence)
		return ""
	}
	return text
}

func ownerDelegates(fileSystem vfs.FS, owner string) *jskit.Map[string, string] {
	delegatesByOwner := delegateInventory(fileSystem).delegatesByOwner
	delegates := delegatesByOwner[owner]
	if delegates == nil {
		delegates = jskit.NewMap[string, string]()
		for _, schemaFile := range findPrismaSchemaFiles(fileSystem, owner) {
			for _, match := range schemaModelBlock.All(readText(fileSystem, schemaFile)) {
				modelName := match.Groups[1]
				delegates.Set(jskit.ToLowerCase(modelName[:1])+modelName[1:], modelName)
			}
		}
		delegatesByOwner[owner] = delegates
	}
	return delegates
}

// Maps each client delegate property (eventType) to its model name (EventType).
func schemaDelegates(fileSystem vfs.FS, directory string) *jskit.Map[string, string] {
	sourceDirectory := prismaResolvedPath(fileSystem, directory)
	delegatesByDirectory := delegateInventory(fileSystem).delegatesByDirectory
	delegates := delegatesByDirectory[sourceDirectory]
	if delegates == nil {
		delegates = jskit.NewMap[string, string]()
		for _, owner := range schemaOwnerDirectories(fileSystem, sourceDirectory) {
			ownerDelegates(fileSystem, owner).Each(delegates.Set)
		}
		delegatesByDirectory[sourceDirectory] = delegates
	}
	return delegates
}

// Maps each client delegate property (eventType) to its model name (EventType) within the
// owning package of fileName (without pulling in sibling workspace packages).
func PackageSchemaDelegates(fileSystem vfs.FS, fileName string) *jskit.Map[string, string] {
	resolved := prismaResolvedPath(fileSystem, fileName)
	start := tspath.GetDirectoryPath(resolved)
	if markerIndex := strings.Index(resolved, "/node_modules/"); markerIndex >= 0 {
		start = resolved[:markerIndex]
	}
	for current := start; ; current = tspath.GetDirectoryPath(current) {
		if hasManifest(fileSystem, current) {
			return ownerDelegates(fileSystem, current)
		}
		if isRepositoryRoot(fileSystem, current) || tspath.GetDirectoryPath(current) == current {
			return ownerDelegates(fileSystem, start)
		}
	}
}
