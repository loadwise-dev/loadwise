package compiler

// Loadwise addition. scripts/go-engine/pin.mjs copies this file into the pinned typescript-go checkout.

// LoadwiseFork returns a program over the same processed files, module resolution and program diagnostics, with
// the given host and its own checker pool, as UpdateProgram builds one when no file changed. Loadwise analyses
// disjoint shards of one program's files on parallel forks: each fork is a distinct program to the rules' caches and
// owns its checkers. The files must be bound before forks check them concurrently.
func (p *Program) LoadwiseFork(host CompilerHost) *Program {
	opts := p.opts
	opts.Host = host
	fork := &Program{
		opts:                        opts,
		comparePathsOptions:         p.comparePathsOptions,
		processedFiles:              p.processedFiles,
		usesUriStyleNodeCoreModules: p.usesUriStyleNodeCoreModules,
		programDiagnostics:          p.programDiagnostics,
		hasEmitBlockingDiagnostics:  p.hasEmitBlockingDiagnostics,
	}
	fork.unresolvedImports.tryReuse(&p.unresolvedImports)
	fork.knownSymlinks.tryReuse(&p.knownSymlinks)
	fork.packageNames.tryReuse(&p.packageNames)
	fork.initCheckerPool()
	return fork
}
