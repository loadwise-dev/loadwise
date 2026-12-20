// Writes engine/internal/finish/data/finish-data.json, the static tables the Go finisher embeds: fix examples and the
// rule registry's derived properties. The tables come from the built CLI (`dist/lib`), so they never drift from the
// JavaScript they replace; each section lives in scripts/go-engine/finish-data/<name>.mjs.
//
//   node scripts/go-engine/finish-data.mjs [--dist <dir>] [--check]
//
// --check fails when the committed file differs from what the current build produces.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { registerHooks } from 'node:module';
import { parseArgs } from 'node:util';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..');
const output = path.join(repositoryRoot, 'engine', 'internal', 'finish', 'data', 'finish-data.json');
const sectionDirectory = path.join(import.meta.dirname, 'finish-data');

const { values } = parseArgs({ options: { dist: { type: 'string' }, check: { type: 'boolean' } } });
const distLib = path.resolve(values.dist ?? path.join(repositoryRoot, 'dist'), 'lib');
if (!fs.existsSync(distLib)) throw new Error(`No built CLI at ${distLib}; run the TypeScript build first.`);

// Module-private tables a section asks for are exported from the evaluated module text only; the build is untouched.
const exposed = new Map();
registerHooks({
  load(url, context, nextLoad) {
    const result = nextLoad(url, context);
    const names = exposed.get(url);
    if (!names || result.format !== 'module') return result;
    const source = typeof result.source === 'string' ? result.source : Buffer.from(result.source).toString('utf8');
    const exports = names.map((name) => `${name} as __finishData_${name}`).join(', ');
    return { ...result, source: `${source}\nexport { ${exports} };\n`, shortCircuit: true };
  },
});

const context = {
  /** Imports dist/lib/<relative>; `expose` names module-private bindings to read as well. */
  async importLib(relative, expose = []) {
    const url = pathToFileURL(path.join(distLib, relative)).href;
    if (expose.length) exposed.set(url, expose);
    const module = await import(url);
    const privates = Object.fromEntries(
      expose.map((name) => {
        const key = `__finishData_${name}`;
        if (!(key in module)) throw new Error(`${relative} has no binding ${name}`);
        return [name, module[key]];
      }),
    );
    return { ...module, ...privates };
  },
};

/** Sets become arrays and Maps become objects, in iteration order; functions are refused. */
function plain(value, where) {
  if (value instanceof Set) return [...value].map((item, index) => plain(item, `${where}[${index}]`));
  if (value instanceof Map)
    return Object.fromEntries([...value].map(([key, item]) => [key, plain(item, `${where}.${key}`)]));
  if (Array.isArray(value)) return value.map((item, index) => plain(item, `${where}[${index}]`));
  if (typeof value === 'function') throw new Error(`${where} is a function; a section must emit data`);
  if (value && typeof value === 'object')
    return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, plain(item, `${where}.${key}`)]));
  return value;
}

const sections = {};
for (const file of fs
  .readdirSync(sectionDirectory)
  .filter((name) => name.endsWith('.mjs'))
  .sort()) {
  const name = path.basename(file, '.mjs');
  const { default: build } = await import(pathToFileURL(path.join(sectionDirectory, file)).href);
  sections[name] = plain(await build(context), name);
}
const text = JSON.stringify(sections, null, 1) + '\n';

if (values.check) {
  const committed = fs.existsSync(output) ? fs.readFileSync(output, 'utf8') : '';
  if (committed !== text) {
    console.error(
      `${path.relative(repositoryRoot, output)} is out of date; run node scripts/go-engine/finish-data.mjs.`,
    );
    process.exit(1);
  }
} else {
  fs.mkdirSync(path.dirname(output), { recursive: true });
  fs.writeFileSync(output, text);
  console.log(`Wrote ${path.relative(repositoryRoot, output)} (${Object.keys(sections).join(', ')}).`);
}
