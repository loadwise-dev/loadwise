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
// The folders the server's workspace probe skips; test/editor/startup-inputs.test.ts pins both lists to the server.
export const ignoredFolders = '.git node_modules dist build coverage .next .nuxt .venv venv __pycache__ target vendor';
export const ignoredInputGlob = '**/{' + ignoredFolders.split(' ').join(',') + '}/**';
