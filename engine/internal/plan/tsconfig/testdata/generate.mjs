// Regenerates expected.json from parseProjectConfig in a built Loadwise checkout.
// Usage: node generate.mjs <dist directory of a Loadwise build>
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';

const dist = path.resolve(process.argv[2]);
const load = (file) => import(pathToFileURL(path.join(dist, file)).href);
const { parseProjectConfig, analysisOptions, uninstalledBaseConfigs } = await load('lib/performance/project-host.js');
const { withoutEmitOptions } = await load('lib/performance/cli/emit-options.js');
const { optionsWithFallbackJsx } = await load('lib/performance/analysis/missing-packages.js');
const ts = createRequire(path.join(dist, 'lib/performance/project-host.js'))('typescript');

const here = path.dirname(new URL(import.meta.url).pathname.replace(/^\/(\w:)/, '$1'));
const root = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'tsconfig-fixtures-')));
const configs = materialize(fs.readFileSync(path.join(here, 'fixtures.txtar'), 'utf8'), root);
const slashRoot = root.split(path.sep).join('/');
const relative = (value) => value.split(slashRoot).join('<root>').split(root).join('<root>');

const probes = { fileExists: ts.sys.fileExists, directoryExists: ts.sys.directoryExists, readFile: ts.sys.readFile };
const results = [];
for (const config of configs) {
  const record = { config };
  try {
    const parsed = parseProjectConfig(path.join(root, config), probes);
    const settings = { ...withoutEmitOptions(optionsWithFallbackJsx(parsed, uninstalledBaseConfigs(parsed).length > 0)), ...analysisOptions };
    record.options = relative(JSON.stringify(parsed.options));
    record.settings = relative(JSON.stringify(settings));
    record.fileNames = parsed.fileNames.map(relative);
    record.projectReferences = parsed.projectReferences ? JSON.parse(relative(JSON.stringify(parsed.projectReferences))) : null;
    record.errors = parsed.errors.map((d) => ({
      code: d.code,
      category: d.category,
      text: relative(ts.flattenDiagnosticMessageText(d.messageText, '\n')),
      file: d.file ? relative(d.file.fileName) : null,
      start: d.start ?? null,
      length: d.length ?? null,
    }));
  } catch (error) {
    record.throws = relative(error.message);
  }
  results.push(record);
}
fs.rmSync(root, { recursive: true, force: true });
fs.writeFileSync(path.join(here, 'expected.json'), JSON.stringify(results, null, 1) + '\n');
console.log(results.length, 'configs');

// Writes the fixture tree and returns its tsconfig and jsconfig paths in file order.
function materialize(text, directory) {
  const configs = [];
  const links = [];
  let file;
  let lines = [];
  const flush = () => {
    if (file !== undefined) {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, lines.map((line) => line + '\n').join(''));
    }
    lines = [];
  };
  for (const line of text.replace(/\r\n/g, '\n').replace(/\n$/, '').split('\n')) {
    const header = /^-- (.+?) --$/.exec(line);
    if (!header) {
      lines.push(line);
      continue;
    }
    flush();
    file = undefined;
    const [name, target] = header[1].split(' -> ');
    if (target !== undefined) {
      links.push([name, target]);
      continue;
    }
    file = path.join(directory, name);
    if (/(^|\/)(tsconfig[^/]*|jsconfig)\.json$/.test(name)) configs.push(name);
  }
  flush();
  for (const [name, target] of links) {
    const link = path.join(directory, name);
    fs.symlinkSync(path.resolve(path.dirname(link), target), link, 'junction');
  }
  return configs;
}
