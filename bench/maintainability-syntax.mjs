import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import module, { createRequire } from 'node:module';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import url from 'node:url';

const fileLimit = 48;
const maximumFileBytes = 48 * 1024;
const repetitions = 5;
const jsExtensions = new Set(['.js', '.cjs', '.mjs', '.jsx']);
const tsExtensions = new Set(['.ts', '.cts', '.mts', '.tsx']);

function readSamples(extensions, paths, limit) {
  return paths
    .filter((file) => extensions.has(path.extname(file)) && fs.statSync(file).size <= maximumFileBytes)
    .slice(0, limit)
    .map((file) => ({ file, text: fs.readFileSync(file, 'utf8') }));
}

function createParser(engine) {
  if (engine === 'js') {
    const require = createRequire(new URL('../package.json', import.meta.url));
    const ts = require('typescript');
    return {
      parse: ({ file, text }) => ({
        source: ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true),
        close() {},
      }),
      walk: ts.forEachChild,
      version: ts.version,
      close() {},
    };
  }

  const requireNative = createRequire(new URL('../lib/performance/vendor/typescript/package.json', import.meta.url));
  const { API } = requireNative('typescript/sync');
  const executable = requireNative('./lib/getExePath.js').default({ fs, module, path, url });
  const api = new API({ tsserverPath: executable });
  return {
    parse: ({ file, text }) => {
      const retained = api.createSourceFile(path.resolve(file), text);
      return { source: retained.sourceFile, close: () => retained.dispose() };
    },
    walk: (node, visitor) => node.forEachChild(visitor),
    version: requireNative('./package.json').version,
    close: () => api.close(),
  };
}

function inspect(parser, samples, collectRanges = false) {
  const ranges = collectRanges ? createHash('sha256') : undefined;
  let nodes = 0;
  let diagnostics = 0;
  let diagnosticsAvailable = true;
  for (const sample of samples) {
    const { source, close } = parser.parse(sample);
    try {
      diagnosticsAvailable &&= Array.isArray(source.parseDiagnostics);
      diagnostics += source.parseDiagnostics?.length ?? 0;
      function visit(node) {
        nodes++;
        if (ranges) {
          const start = node.getStart(source);
          const location = source.getLineAndCharacterOfPosition(start);
          ranges.update(JSON.stringify([node.pos, start, node.end, location.line, location.character]));
        }
        parser.walk(node, visit);
      }
      visit(source);
    } finally {
      close();
    }
  }
  return { nodes, diagnostics: diagnosticsAvailable ? diagnostics : null, rangeHash: ranges?.digest('hex') };
}

const [engine, workload] = process.argv.slice(2);
if (!['js', 'native'].includes(engine) || !['js', 'ts', 'mixed'].includes(workload)) {
  throw new Error('Usage: node bench/maintainability-syntax.mjs js|native js|ts|mixed');
}

const paths = execFileSync(
  'git',
  ['ls-files', '.github/scripts', 'lib', 'bin', 'agent', 'editor', 'hooks', 'scripts'],
  { encoding: 'utf8', windowsHide: true },
)
  .trim()
  .split(/\r?\n/)
  .filter((file) => !file.includes('/vendor/') && !file.endsWith('.d.ts'));
const limit = workload === 'mixed' ? fileLimit / 2 : fileLimit;
const samples = [
  ...(workload === 'ts' ? [] : readSamples(jsExtensions, paths, limit)),
  ...(workload === 'js' ? [] : readSamples(tsExtensions, paths, limit)),
];
if (samples.length === 0) throw new Error('No tracked sources found. Run from the Loadwise checkout root.');

const started = performance.now();
const parser = createParser(engine);
try {
  inspect(parser, samples.slice(0, 1));
  const firstFileMs = performance.now() - started;
  const warmMs = Array.from({ length: repetitions }, () => {
    const begin = performance.now();
    inspect(parser, samples);
    return performance.now() - begin;
  });
  const unicode = { file: 'synthetic.ts', text: '// description\r\nconst value = "🧪";\r\n' };
  const incomplete = { file: 'incomplete.ts', text: 'let = ; function unfinished( {' };
  console.log(
    JSON.stringify({
      engine,
      version: parser.version,
      node: process.version,
      platform: process.platform,
      arch: process.arch,
      workload,
      files: samples.length,
      firstFileMs,
      warmMs,
      tracked: inspect(parser, samples, true),
      unicode: inspect(parser, [unicode], true),
      incomplete: inspect(parser, [incomplete], true),
    }),
  );
} finally {
  parser.close();
}
