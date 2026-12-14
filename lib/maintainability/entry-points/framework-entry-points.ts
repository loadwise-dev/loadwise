// Files a framework loads by folder or file name, so no import names them. Each convention applies
// only to a package that depends on the framework.
const frameworkConventions: Readonly<Record<string, RegExp>> = {
  nuxt: /^(?:app\/)?(?:composables|utils|plugins|layouts|middleware)\/|^server\/(?:api|routes|middleware|plugins)\//,
  '@sveltejs/kit': /^src\/(?:hooks(?:\.(?:server|client))?|params(?:\/[\w-]+)?)\.[cm]?[jt]s$/,
  astro: /^src\/(?:middleware(?:\/index)?|content\/config|content\.config)\.[cm]?[jt]s$/,
};

/** The frameworks with file conventions among a package's dependency names. */
export function conventionFrameworks(dependencyNames: Iterable<string>): Set<string> {
  const frameworks = new Set<string>();
  for (const name of dependencyNames) if (Object.hasOwn(frameworkConventions, name)) frameworks.add(name);
  return frameworks;
}

/** Whether a package-relative file is one its frameworks load by convention. */
export function isFrameworkConventionFile(frameworks: ReadonlySet<string> | undefined, relativeFile: string): boolean {
  if (!frameworks) return false;
  return [...frameworks].some((framework) => frameworkConventions[framework].test(relativeFile));
}
