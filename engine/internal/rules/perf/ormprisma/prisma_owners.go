// Port of lib/performance/schema/prisma-owners.ts.
package ormprisma

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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

func newOwnerInventory(fileSystem vfs.FS, currentDirectory string, schemas *jskit.Map[string, *model.PrismaSchema]) *prismaOwnerInventory {
	return &prismaOwnerInventory{
		FS: fileSystem, currentDirectory: currentDirectory,
		prismaDelegateInventory: newDelegateInventory(),
		packagesByRepository:    make(map[string][]string),
		ownersBySourceDirectory: make(map[string][]string),
		schemas:                 schemas,
	}
}

// Keep reads on the owning program so every job records its own schema dependencies.
func programOwnerInventory(program *rule.Program, currentDirectory string) *prismaOwnerInventory {
	return ownerInventory.InProgram(program, func() *prismaOwnerInventory {
		return newOwnerInventory(program.FS, currentDirectory, schema.SchemaInventory(program).Schemas)
	})
}

func prismaFileSystem(context *rule.Context) vfs.FS {
	if context.Program == nil {
		return ownerInventory.InFile(context, func() *prismaOwnerInventory {
			return newOwnerInventory(context.FS(), context.Scan.CurrentDirectory, jskit.NewMap[string, *model.PrismaSchema]())
		})
	}
	return programOwnerInventory(context.Program, context.Scan.CurrentDirectory)
}

// Other rule packages pass context.FS() directly. Reuse the same inventory for both entry points.
func inventoryOf(fileSystem vfs.FS) *prismaOwnerInventory {
	if inventory, ok := fileSystem.(*prismaOwnerInventory); ok {
		return inventory
	}
	if program := rule.ProgramOfFS(fileSystem); program != nil {
		return programOwnerInventory(program, program.Scan.CurrentDirectory)
	}
	return nil
}

func delegateInventory(fileSystem vfs.FS) prismaDelegateInventory {
	if inventory := inventoryOf(fileSystem); inventory != nil {
		return inventory.prismaDelegateInventory
	}
	return newDelegateInventory()
}

func newDelegateInventory() prismaDelegateInventory {
	return prismaDelegateInventory{make(map[string]*jskit.Map[string, string]), make(map[string]*jskit.Map[string, string])}
}

// The inventory lives with the enclosing program instead of a module variable,
// so nested analyses already share it without affecting other goroutines.
func WithPrismaPackageInventory[Result any](scan func() Result) Result { return scan() }

func prismaResolvedPath(fileSystem vfs.FS, filename string) string {
	if inventory := inventoryOf(fileSystem); inventory != nil {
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

// underInventory is the file system an inventory wraps: the one that knows its program and why a read failed.
func underInventory(fileSystem vfs.FS) vfs.FS {
	if inventory, ok := fileSystem.(*prismaOwnerInventory); ok {
		return inventory.FS
	}
	return fileSystem
}

// noteUnreadable says that Prisma schema models went unread; an empty code is a successful read.
func noteUnreadable(fileSystem vfs.FS, location string, code string) {
	program := rule.ProgramOfFS(underInventory(fileSystem))
	if code != "" && program != nil {
		coveragenotes.NoteUnreadable(program, coveragenotes.UnreadableNote{
			Code: code, Location: filepath.FromSlash(location), Consequence: unreadableConsequence,
		})
	}
}

func childDirectories(fileSystem vfs.FS, directory string) []string {
	noteUnreadable(fileSystem, directory, system.ListingFailure(underInventory(fileSystem), directory))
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
	inventory := inventoryOf(fileSystem)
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
	inventory := inventoryOf(fileSystem)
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
	text, code := rule.ReadFileOrFailure(underInventory(fileSystem), filename)
	noteUnreadable(fileSystem, filename, code)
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
