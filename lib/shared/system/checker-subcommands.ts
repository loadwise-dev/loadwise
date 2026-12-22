// The other commands of each standalone checker, which are not a scan of a project or files. Dependency free, so
// the launcher can read it before loading any checker code.
const checkerSubcommands: ReadonlyMap<string, ReadonlySet<string>> = new Map([
  ['perf', new Set(['db', 'traces', 'plan', 'polyglot', 'agent', 'editor', 'migrations', 'contracts'])],
  ['rel', new Set(['migrations', 'contracts', 'polyglot'])],
  ['maint', new Set(['agent'])],
  ['sec', new Set(['deps', 'dockerfile', 'polyglot'])],
  ['a11y', new Set<string>()],
]);

export { checkerSubcommands };
