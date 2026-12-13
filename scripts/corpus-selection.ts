// Picks the corpus repositories a `--repos a,b` option names. A misspelled name or an empty segment
// is an error: silently dropping it would scan nothing and read as a pass.

function selectCorpusRepos<Repo extends { name: string }>(
  repos: readonly Repo[],
  requested: string | undefined,
): Repo[] {
  if (requested === undefined) return [...repos];
  const names = requested.split(',');
  const known = new Set(repos.map(({ name }) => name));
  const unknown = names.filter((name) => !known.has(name));
  if (unknown.length > 0)
    throw new Error(`Unknown corpus repositories: ${unknown.map((name) => JSON.stringify(name)).join(', ')}`);
  const wanted = new Set(names);
  return repos.filter(({ name }) => wanted.has(name));
}

export { selectCorpusRepos };
