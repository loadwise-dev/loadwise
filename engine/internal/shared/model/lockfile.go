// Lockfile and dependency types of the security checker.
package model

// Lockfile is the lockfile parts a finding reports: where it is and which package manager owns it.
type Lockfile struct {
	Filename string
	// Manager is npm, pnpm, Yarn, Deno, Bun or Cargo.
	Manager string
}

type DependencyCoverage struct {
	Lockfile          string
	Manager           string
	SkippedIdentities int
}

type ManifestDeclaration struct {
	Directory string
	Name      string
}

// DependencyPathTrace is one installed occurrence reached through a lockfile's resolved dependency edges.
type DependencyPathTrace struct {
	Project  string
	Location string
	Identity string
	Previous *DependencyPathTrace
}

// LockfilePackage is one package identity a lockfile pins.
type LockfilePackage struct {
	PackageVersion
	// Direct: declared by a project manifest rather than reached through another package.
	Direct bool
	// Dev: development-only in every occurrence.
	Dev bool
	// ProductionReachabilityUnknown: the lock adapter could not establish whether this package is production-reachable
	// (`productionReachability: 'unknown'`).
	ProductionReachabilityUnknown bool
	// Patched: every occurrence in the lockfile is wrapped by a Yarn `patch:` protocol locator.
	Patched              bool
	DependencyPathTraces []DependencyPathTrace
	Line                 int
	// Declarations pairs each manifest key with the directory that declared it.
	Declarations []ManifestDeclaration
}
