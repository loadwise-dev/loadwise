package engine

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Port of collectUnresolvedPackages (lib/performance/analysis/missing-packages.ts). The notes built from the
// packages stay in Node (missingPackageNotes).

// Packages whose rules identify clients through resolved types; unresolved, those rules cannot
// fire.
var typeResolvedPackages = map[string]bool{
	"@prisma/client":       true,
	"typeorm":              true,
	"@n8n/typeorm":         true,
	"drizzle-orm":          true,
	"pg":                   true,
	"mysql2":               true,
	"ioredis":              true,
	"redis":                true,
	"knex":                 true,
	"kysely":               true,
	"mongoose":             true,
	"sequelize":            true,
	"sequelize-typescript": true,
}

func isTypeResolvedPackage(packageName string) bool {
	return typeResolvedPackages[packageName] || strings.HasPrefix(packageName, "@mikro-orm/")
}

// importedPackageName is packageNameOf of lib/shared/system/text-helpers.ts as JavaScript evaluates it: a scope
// without a package name gives `@scope/undefined`. The workspace fallback uses packageNameOf, which stops at the
// scope, because resolveWorkspaceSources never sees such a specifier.
func importedPackageName(specifier string) string {
	parts := strings.Split(specifier, "/")
	if !strings.HasPrefix(parts[0], "@") {
		return parts[0]
	}
	if len(parts) < 2 {
		return parts[0] + "/undefined"
	}
	return parts[0] + "/" + parts[1]
}

// unresolvedPackagesOf is collectUnresolvedPackages for one file: the supported packages that `file` imports but the
// program could not resolve, in import order. Adding each file's list to one set in input order gives the set of the
// program.
func unresolvedPackagesOf(program *rule.Program, file *ast.SourceFile) []string {
	unresolved := jskit.NewSet[string]()
	for _, importNode := range file.Imports() {
		packageName := importedPackageName(importNode.Text())
		if !isTypeResolvedPackage(packageName) || unresolved.Has(packageName) {
			continue
		}
		if !program.TS.GetResolvedModuleFromModuleSpecifier(file, importNode).IsResolved() {
			unresolved.Add(packageName)
		}
	}
	return unresolved.Values()
}
