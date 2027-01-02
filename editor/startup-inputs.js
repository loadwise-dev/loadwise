// The files whose presence starts the language server, found before the server runs.
// These inputs mirror the source, markup, and named infrastructure inputs of the server.
export const sourceSuffixes =
  'js jsx ts tsx mjs mts cjs cts py go java cs rs rb php kt kts c h cc cpp cxx hpp hh hxx html htm vue svelte astro sql';
const webServers = ['nginx', 'apache', 'apache2', 'httpd'];
const webConfigFolders = [...webServers, 'conf.d', 'sites-available', 'sites-enabled'];
const startupInputs = [
  ...sourceSuffixes.split(' ').map((suffix) => '*.' + suffix),
  ...['html', 'htm'].flatMap((suffix) => ['jinja', 'jinja2', 'j2'].map((dialect) => '*.' + suffix + '.' + dialect)),
  'tsconfig*.json',
  'jsconfig*.json',
  'schema.prisma',
  '.env',
  '.env.*',
  'Dockerfile',
  'Dockerfile.*',
  '*.Dockerfile',
  '*.Dockerfile.*',
  '*.tf',
  'Jenkinsfile',
  'Jenkinsfile.*',
  '*.jenkinsfile',
  'vercel.json',
  'netlify.toml',
  '_headers',
  '_redirects',
  '.htaccess',
  ...['conf', 'conf.template'].flatMap((suffix) => [
    ...webServers.flatMap((name) => [`${name}.${suffix}`, `${name}.*.${suffix}`]),
    ...webConfigFolders.map((folder) => `${folder}/**/*.${suffix}`),
  ]),
  // The server reads every YAML file as a Compose file by name or a Kubernetes manifest by content
  // (`yamlFile` and `isKubernetesCandidate` in lib/security/files), so any YAML file is a startup input.
  '*.yml',
  '*.yaml',
];
export const inputGlob =
  '**/{' +
  startupInputs.join(',').replaceAll(/[a-z]/gi, (letter) => `[${letter.toLowerCase()}${letter.toUpperCase()}]`) +
  '}';
// Build output names can also be source folders, such as src/vendor. The server
// checks nested package manifests after startup, which a discovery glob cannot do.
export const ignoredFolders = '.git node_modules dist build coverage .next .nuxt .venv venv __pycache__ target vendor';
const rootOutputs = new Set(['build', 'coverage', 'dist', 'target', 'vendor']);
const ignoredNames = new Set(ignoredFolders.split(' '));
const ignoredPaths = [...ignoredNames].map((name) => (rootOutputs.has(name) ? name : '**/' + name) + '/**');
export const ignoredInputGlob = '{' + ignoredPaths.join(',') + '}';

export function ignoredCreation(segments) {
  return segments.some((name, index) => ignoredNames.has(name) && (index === 0 || !rootOutputs.has(name)));
}
