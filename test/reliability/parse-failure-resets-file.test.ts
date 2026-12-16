import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkParseFailureReset } from '../../lib/reliability/parse-failure-reset.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';

function scan(source: string, files: Record<string, string> = {}, file = 'main.ts'): Finding[] {
  return withProgram(source, files, (program, sourceFile) =>
    checkParseFailureReset(sourceFile, file, program.getTypeChecker()),
  );
}

function assertReported(sources: readonly string[], at?: { line: number; column: number }): void {
  for (const source of sources) {
    const findings = scan(source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].ruleId, 'parse-failure-resets-file', source);
    assert.ok(findings[0].contextualReason, source);
    if (at) assert.deepEqual({ line: findings[0].line, column: findings[0].column }, at, source);
  }
}

function assertDefaultReset(source: string): void {
  const findings = scan(source);
  assert.equal(findings.length, 1, source);
  assert.equal(findings[0].ruleId, 'parse-failure-resets-file', source);
  assert.equal(findings[0].contextualReason, undefined, source);
}

test('returning defaults for a named config path can overwrite persistent preferences', () => {
  const source = `
    import { readFileSync, writeFileSync } from 'node:fs';
    const CONFIG_PATH = '.local.json';
    export function loadConfig() {
      try { return JSON.parse(readFileSync(CONFIG_PATH, 'utf8')); }
      catch { return {}; }
    }
    export function saveConfig(value: unknown) { writeFileSync(CONFIG_PATH, JSON.stringify(value)); }
  `;
  assertDefaultReset(source);
  assertReported([source.replaceAll('CONFIG_PATH', 'file')]);
});

function assertQuiet(sources: readonly string[]): void {
  for (const source of sources) assert.deepEqual(scan(source), [], source);
}

const fsImport = "import fs from 'node:fs';\n";

test('matching config and settings loaders need a fixed path to promote a reset', () => {
  const source = `
    import { readFileSync, writeFileSync } from 'node:fs';
    import { join, dirname } from 'node:path';
    import { fileURLToPath } from 'node:url';
    const root = join(dirname(fileURLToPath(import.meta.url)), '..');
    const CONFIG_FILE = join(root, '.app.local.json');
    export function loadConfig() {
      try { return JSON.parse(readFileSync(CONFIG_FILE, 'utf8')); }
      catch { return {}; }
    }
    export function saveConfig(value: unknown) { writeFileSync(CONFIG_FILE, JSON.stringify(value)); }
  `;
  for (const candidate of [
    source,
    source.replace("join(root, '.app.local.json')", "'config.json'"),
    source.replaceAll('CONFIG_FILE', 'settingsFile').replace('loadConfig', 'readSettings'),
  ])
    assertDefaultReset(candidate);
  assertReported([
    source.replaceAll('CONFIG_FILE', 'configPath').replace("join(root, '.app.local.json')", 'getPath()'),
    source.replace("join(root, '.app.local.json')", 'join(root, name)'),
    `${fsImport}export function loadConfig(configPath: string) {
      try { return JSON.parse(fs.readFileSync(configPath, 'utf8')); }
      catch { fs.writeFileSync(configPath, '{}'); return {}; }
    }`,
  ]);
});

test('parse-failure-resets-file reports a parse failure turned into a default that is then written back', () => {
  assertReported([
    `${fsImport}const file = 'settings.json';\nexport function addSetting(key: string, value: string): void {\n  let settings: Record<string, string> = {};\n  try {\n    settings = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  settings[key] = value;\n  fs.writeFileSync(file, JSON.stringify(settings));\n}`,
    `${fsImport}export function addSetting(file: string, key: string): void {\n  let settings: Record<string, boolean>;\n  try {\n    settings = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch (error) {\n    console.warn('settings unreadable', error);\n    settings = {};\n  }\n  settings[key] = true;\n  fs.writeFileSync(file, JSON.stringify(settings));\n}`,
    `${fsImport}const file = 'state.json';\nfunction load(): string[] {\n  try {\n    return JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {\n    return [];\n  }\n}\nexport function add(entry: string): void {\n  const entries = load();\n  entries.push(entry);\n  fs.writeFileSync(file, JSON.stringify(entries));\n}`,
    `${fsImport}export function add(entry: string): void {\n  let entries = ['seed'];\n  try {\n    const text = fs.readFileSync('state.json', 'utf8');\n    entries = JSON.parse(text);\n  } catch {}\n  entries.push(entry);\n  fs.writeFileSync('state.json', JSON.stringify(entries));\n}`,
    `${fsImport}export function reset(file: string): unknown {\n  try {\n    return JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {\n    fs.writeFileSync(file, '{}');\n    return {};\n  }\n}`,
  ]);
});

test('parse-failure-resets-file resolves fs and the parser through aliases, requires and namespaces', () => {
  const body = (read: string, write: string): string =>
    `export function add(key: string): void {\n  let data: Record<string, boolean> = {};\n  try {\n    data = JSON.parse(${read});\n  } catch {}\n  data[key] = true;\n  ${write};\n}`;
  assertReported([
    `import { readFileSync as read, writeFileSync as write } from 'node:fs';\n${body("read('a.json', 'utf8')", "write('a.json', JSON.stringify(data))")}`,
    `const fs = require('fs');\n${body("fs.readFileSync('a.json').toString()", "fs.writeFileSync('a.json', JSON.stringify(data))")}`,
    `import * as fs from 'fs';\n${body("fs.readFileSync('a.json', 'utf8')", "fs.renameSync('a.json.next', 'a.json')")}`,
    `const { readFileSync, writeFileSync } = require('node:fs');\n${body("readFileSync('a.json', 'utf8')", "writeFileSync('a.json', '')")}`,
    "import { readFile, writeFile } from 'node:fs/promises';\nexport async function add(path: string) {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(await readFile(path, 'utf8'));\n  } catch {}\n  data.push('x');\n  await writeFile(path, JSON.stringify(data));\n}",
    "import fs from 'fs';\nexport async function add(path: string) {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(await fs.promises.readFile(path, 'utf8'));\n  } catch {}\n  await fs.promises.writeFile(path, JSON.stringify(data));\n}",
    "import fs from 'fs';\nimport YAML from 'yaml';\nexport function add(path: string) {\n  let data: Record<string, unknown> = {};\n  try {\n    data = YAML.parse(fs.readFileSync(path, 'utf8'));\n  } catch {}\n  fs.writeFileSync(path, YAML.stringify(data));\n}",
    "import fs from 'fs-extra';\nexport function add(path: string) {\n  let data: Record<string, unknown> = {};\n  try {\n    data = fs.readJsonSync(path);\n  } catch {}\n  fs.writeJsonSync(path, data);\n}",
  ]);
});

test('parse-failure-resets-file follows a const alias of the default filesystem import promises', () => {
  const inventory = (setup: string) => `${setup}
export async function updateInventory(filename: string) {
  let entries: string[] = [];
  try { entries = JSON.parse(await fileIO.readFile(filename, 'utf8')); } catch {}
  await fileIO.writeFile(filename, JSON.stringify(entries));
}`;
  assertReported([inventory(`${fsImport}const fileIO = fs.promises;`)]);
  assertQuiet([
    inventory(`${fsImport}let fileIO = fs.promises;`),
    inventory(`const fs = { promises: {
      readFile: async (filename: string, encoding: string) => '[]',
      writeFile: async (filename: string, entries: string) => {}
    } }; const fileIO = fs.promises;`),
  ]);
});

test('parse-failure-resets-file follows the path through helpers, wrappers, classes and promise chains', () => {
  assertReported([
    `${fsImport}function readEntries(filename: string): string[] {\n  try {\n    return JSON.parse(fs.readFileSync(filename, 'utf8'));\n  } catch {\n    return [];\n  }\n}\nexport function createStore(root: string) {\n  const filename = root + '/dismissed.json';\n  return {\n    add(entry: string) {\n      const entries = readEntries(filename);\n      fs.writeFileSync(filename, JSON.stringify([...entries, entry]));\n    },\n  };\n}`,
    `${fsImport}const file = 'state.json';\nfunction save(path: string, data: unknown): void {\n  fs.writeFileSync(path, JSON.stringify(data));\n}\nexport function add(entry: string): void {\n  let entries: string[] = [];\n  try {\n    entries = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  entries.push(entry);\n  save(file, entries);\n}`,
    `${fsImport}export class Store {\n  constructor(private readonly file: string) {}\n  private load(): Record<string, string> {\n    try {\n      return JSON.parse(fs.readFileSync(this.file, 'utf8'));\n    } catch {\n      return {};\n    }\n  }\n  private save(data: Record<string, string>): void {\n    fs.writeFileSync(this.file, JSON.stringify(data));\n  }\n  set(key: string, value: string): void {\n    const data = this.load();\n    data[key] = value;\n    this.save(data);\n  }\n}`,
    "import { readFile, writeFile } from 'node:fs/promises';\nconst load = (path: string) => readFile(path, 'utf8').then(JSON.parse).catch(() => ({}));\nexport async function add(path: string, key: string) {\n  const data = await load(path);\n  data[key] = true;\n  await writeFile(path, JSON.stringify(data));\n}",
    "import { readFile, writeFile } from 'node:fs/promises';\nexport async function add(path: string, key: string) {\n  const data = await readFile(path, 'utf8').then((text) => JSON.parse(text)).catch(() => ({}));\n  data[key] = true;\n  await writeFile(path, JSON.stringify(data));\n}",
    `${fsImport}const file = 'config.json';\nexport function loadConfig(): Record<string, unknown> {\n  try {\n    return JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {\n    return {};\n  }\n}\nexport function saveConfig(config: Record<string, unknown>): void {\n  fs.writeFileSync(file, JSON.stringify(config));\n}`,
  ]);
});

test('parse-failure-resets-file follows a write helper imported from another file', () => {
  const atomic =
    "import fs from 'node:fs';\nexport function writeFileAtomic(filename: string, text: string): void {\n  const target = fs.existsSync(filename) ? fs.realpathSync(filename) : filename;\n  fs.writeFileSync(target + '.tmp', text);\n  fs.renameSync(target + '.tmp', target);\n}";
  const source = [
    "import fs from 'node:fs';",
    "import { writeFileAtomic } from './atomic.js';",
    'function readEntries(filename: string): string[] {',
    '  try {',
    "    return JSON.parse(fs.readFileSync(filename, 'utf8'));",
    '  } catch {',
    '    return [];',
    '  }',
    '}',
    'export function createDismissals(root: string) {',
    "  const filename = root + '/.loadwise/dismissed.json';",
    '  let pending = Promise.resolve();',
    '  return {',
    '    add(entry: string) {',
    '      pending = pending.then(() => {',
    '        writeFileAtomic(filename, JSON.stringify([...readEntries(filename), entry]));',
    '      });',
    '    },',
    '  };',
    '}',
  ].join('\n');
  const findings = scan(source, { 'atomic.ts': atomic });
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 5);
  assert.match(findings[0].message, /line 16 can write to the same path/);
});

test('parse-failure-resets-file requires the caller to read before it writes', () => {
  const inventory = `${fsImport}
const filename = 'inventory.json';
function readInventory(): string[] {
  try {
    return JSON.parse(fs.readFileSync(filename, 'utf8'));
  } catch {
    return [];
  }
}
function writeInventory(items: string[]): void {
  fs.writeFileSync(filename, JSON.stringify(items));
}
`;
  assertQuiet([
    `${inventory}export function saveAndVerify(items: string[]) {
  writeInventory(items);
  return readInventory();
}`,
    `${inventory}export function updateInventory(replace: boolean, items: string[]) {
  if (replace) writeInventory(items);
  else return readInventory();
}`,
    `${inventory}export function updateInventory() {
  const items = (readInventory(), process.exit(1));
  writeInventory(items);
}`,
    `${inventory}export function updateInventory() {
  readInventory(), process.exit(1);
  writeInventory([]);
}`,
  ]);
  assertReported([
    `${inventory}export function updateInventory(item: string) {
  writeInventory([...readInventory(), item]);
}`,
    `${inventory}export function updateInventory(item: string) {
  const items = readInventory();
  writeInventory([...items, item]);
}`,
  ]);
});

test('parse-failure-resets-file leaves uncertain path bindings and unrelated promise parsers quiet', () => {
  assertQuiet([
    `${fsImport}export function updateInventory(filename: string) {
  let items: string[] = [];
  try {
    items = JSON.parse(fs.readFileSync(filename, 'utf8'));
  } catch {}
  filename = 'inventory-export.json';
  fs.writeFileSync(filename, JSON.stringify(items));
}`,
    `${fsImport}export function updateInventory() {
  let filename = 'inventory.json';
  let items: string[] = [];
  try {
    items = JSON.parse(fs.readFileSync(filename, 'utf8'));
  } catch {}
  filename = 'inventory-export.json';
  fs.writeFileSync(filename, JSON.stringify(items));
}`,
    `${fsImport}export async function updateInventory(filename: string, options: string) {
  const inventory = await fs.promises.readFile(filename, 'utf8')
    .then((text) => ({ text, options: JSON.parse(options) }))
    .catch(() => ({}));
  await fs.promises.writeFile(filename, JSON.stringify(inventory));
}`,
  ]);
});

test('parse-failure-resets-file requires argument evaluation to reach an inline write', () => {
  const inventory = (save: string) => `${fsImport}
const filename = 'inventory.json';
function readInventory() {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { return []; }
}
export function updateInventory() {
  ${save}
}`;
  assertQuiet([
    inventory("fs.writeFileSync(filename, (readInventory(), process.exit(1), '[]'));"),
    inventory('fs.writeFileSync(filename, (process.exit(1), JSON.stringify(readInventory())));'),
    inventory("fs.writeFileSync(filename, (() => { readInventory(); throw new Error('Could not save'); })());"),
  ]);
  assertReported([
    inventory('fs.writeFileSync(filename, JSON.stringify(readInventory()));'),
    inventory('fs.writeFileSync(filename, (() => { return JSON.stringify(readInventory()); })());'),
  ]);
});

test('parse-failure-resets-file keeps caller ordering and path evidence tied to one read', () => {
  assertQuiet([
    `${fsImport}function readInventory(filename: string) {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); }
  catch { return []; }
}
export function updateInventory() {
  const items = readInventory('incoming.json');
  fs.writeFileSync('inventory.json', JSON.stringify(items));
  return readInventory('inventory.json');
}`,
  ]);
});

test('parse-failure-resets-file requires the parser input to preserve the file contents', () => {
  const update = (input: string) => `${fsImport}export function updateInventory(filename: string, options: string) {
  let items: string[] = [];
  try {
    ${input}
  } catch {}
  fs.writeFileSync(filename, JSON.stringify(items));
}`;
  assertQuiet([
    update("let text = fs.readFileSync(filename, 'utf8'); text = options; items = JSON.parse(text);"),
    update("items = JSON.parse((fs.readFileSync(filename, 'utf8'), options));"),
  ]);
  assertReported([update("const text = fs.readFileSync(filename, 'utf8'); items = JSON.parse(text);")]);
});

test('parse-failure-resets-file considers the condition guarding each write', () => {
  const inventory = (after: string) => `${fsImport}
export function updateInventory(filename: string) {
  let items: string[] = [];
  let corrupt = false;
  try { items = JSON.parse(fs.readFileSync(filename, 'utf8')); }
  catch { corrupt = true; }
  ${after}
}`;
  assertReported([
    inventory(
      "if (corrupt) console.warn('Inventory could not be read'); fs.writeFileSync(filename, JSON.stringify(items));",
    ),
    inventory('if (corrupt) fs.writeFileSync(filename, JSON.stringify(items));'),
  ]);
  assertQuiet([
    inventory('if (!corrupt) fs.writeFileSync(filename, JSON.stringify(items));'),
    inventory('function save() { fs.writeFileSync(filename, JSON.stringify(items)); } if (!corrupt) save();'),
    `${fsImport}export function updateInventory(filename: string) {
  let items: string[] = [];
  let parsed = false;
  try {
    items = JSON.parse(fs.readFileSync(filename, 'utf8'));
    parsed = true;
  } catch {}
  if (parsed) fs.writeFileSync(filename, JSON.stringify(items));
}`,
  ]);
});

test('parse-failure-resets-file requires ordered calls for module state', () => {
  const inventory = (update: string) => `${fsImport}
const filename = 'inventory.json';
let items: string[] = [];
function load() {
  try { items = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
}
function save() { fs.writeFileSync(filename, JSON.stringify(items)); }
${update}`;
  assertQuiet([
    inventory('export function update() { save(); load(); }'),
    inventory('export function reload() { load(); } export function persist() { save(); }'),
  ]);
  assertReported([inventory('export function update() { load(); save(); }')]);
});

test('parse-failure-resets-file does not assume shared script write options are local', () => {
  const source = `${fsImport}export function update(filename: string) {
    let settings: unknown = {};
    try { settings = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
    fs.writeFileSync(filename, JSON.stringify(settings), options);
  }`;
  const options = "const options = { flag: 'w' };";
  assertReported([options + source]);
  const findings = withProgram(
    source,
    { 'options.ts': options },
    (program, file) => checkParseFailureReset(file, 'main.ts', program.getTypeChecker()),
    { moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
  assert.deepEqual(findings, []);
});

test('parse-failure-resets-file follows the actual cleared variable and awaited replacement copies', () => {
  const reset = (onFailure: string) => `${fsImport}
    export function update(filename: string) {
      let settings: unknown = {};
      let other: unknown;
      try { settings = JSON.parse(fs.readFileSync(filename, 'utf8')); }
      catch { ${onFailure} }
      fs.writeFileSync(filename, JSON.stringify(settings));
    }`;
  assertReported([
    reset('other = null;'),
    reset('other = false;'),
    `${fsImport}export async function restore(filename: string) {
      try { return JSON.parse(await fs.promises.readFile(filename, 'utf8')); }
      catch { await fs.promises.copyFile('defaults.json', filename); }
    }`,
  ]);
  assertQuiet([reset('settings = null;')]);
});

test('parse-failure-resets-file distinguishes preserving copies from replacing copies', () => {
  const inventory = (onFailure: string, after = '') => `${fsImport}
export function updateInventory(filename: string) {
  let items: string[] = [];
  try { items = JSON.parse(fs.readFileSync(filename, 'utf8')); }
  catch { ${onFailure} }
  ${after}
}`;
  assertQuiet([
    inventory('', "fs.cpSync('inventory-default.json', filename, { force: false });"),
    inventory('', "fs.copyFileSync('inventory-default.json', filename, fs.constants.COPYFILE_EXCL);"),
    inventory(
      '',
      "const copyMode = fs.constants.COPYFILE_EXCL; fs.copyFileSync('inventory-default.json', filename, copyMode);",
    ),
    inventory("fs.renameSync(filename, filename + '.bak');", 'fs.writeFileSync(filename, JSON.stringify(items));'),
  ]);
  assertReported([
    inventory('', "fs.cpSync('inventory-default.json', filename);"),
    inventory('', "fs.cpSync('inventory-default.json', filename, { force: true });"),
    inventory('', "fs.copyFileSync('inventory-default.json', filename);"),
    inventory('', "fs.copyFileSync('inventory-default.json', filename, fs.constants.COPYFILE_FICLONE);"),
    inventory("fs.copyFileSync('inventory-default.json', filename);"),
    `${fsImport}export function updateInventory(filename: string) {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); }
  catch { fs.copyFileSync('inventory-default.json', filename); }
}`,
  ]);
});

test('parse-failure-resets-file honors awaited rejection and backup preservation', () => {
  const inventory = (fallback: string) => `${fsImport}
async function load(filename: string) {
  try { return JSON.parse(await fs.promises.readFile(filename, 'utf8')); }
  catch { ${fallback} }
}
export async function updateInventory(filename: string) {
  const entries = await load(filename);
  await fs.promises.writeFile(filename, JSON.stringify(entries));
}`;
  assertQuiet([
    inventory("return await Promise.reject(new Error('Could not read inventory'));"),
    inventory("await fs.promises.rename(filename, filename + '.bak'); return [];"),
  ]);
  assertReported([
    inventory('return [];'),
    inventory("await fs.promises.rename('inventory-default.json', filename); return [];"),
  ]);
});

test('parse-failure-resets-file leaves writes after an intervening exit quiet', () => {
  const inventory = (before: string, save: string) => `${fsImport}
function writeInventory(filename: string, entries: string[]) {
  ${before}
  fs.writeFileSync(filename, JSON.stringify(entries));
}
export function updateInventory(filename: string) {
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  ${save}
}`;
  assertQuiet([
    inventory('process.exit(1);', 'writeInventory(filename, entries);'),
    inventory('', 'if (!entries.length) return; writeInventory(filename, entries);'),
    inventory('', 'process.exit(1); return fs.writeFileSync(filename, JSON.stringify(entries));'),
  ]);
  assertReported([
    inventory('', 'writeInventory(filename, entries);'),
    inventory('', 'return fs.writeFileSync(filename, JSON.stringify(entries));'),
    inventory('', 'throw new Error(String(fs.writeFileSync(filename, JSON.stringify(entries))));'),
  ]);
});

test('parse-failure-resets-file does not pair a conditional read with a separate write', () => {
  const inventory = (read: string, write: string) => `${fsImport}
async function load(filename: string) {
  try { return JSON.parse(await fs.promises.readFile(filename, 'utf8')); } catch { return []; }
}
export async function updateInventory(filename: string, refresh: boolean) {
  const entries = ${read};
  ${write}
}`;
  const save = 'await fs.promises.writeFile(filename, JSON.stringify(entries));';
  assertQuiet([
    inventory('refresh ? await load(filename) : []', `if (!refresh) { ${save} }`),
    inventory('refresh && await load(filename)', save),
  ]);
  assertReported([inventory('await load(filename)', save)]);
});

test('parse-failure-resets-file recognizes concise promise handlers that preserve input or terminate', () => {
  const inventory = (handler: string) => `${fsImport}
export async function updateInventory(filename: string) {
  const items = await fs.promises.readFile(filename, 'utf8').then(JSON.parse).catch(() => ${handler});
  await fs.promises.writeFile(filename, JSON.stringify(items));
}`;
  assertQuiet([
    inventory('process.exit(1)'),
    inventory("fs.renameSync(filename, filename + '.bak')"),
    inventory("Promise.reject(new Error('Could not read inventory'))"),
  ]);
  assertReported([inventory('([])')]);
});

test('parse-failure-resets-file checks whether a promise catch flag prevents the write', () => {
  const inventory = (write: string) => `${fsImport}
export async function updateInventory(filename: string) {
  let corrupt = false;
  const entries = await fs.promises.readFile(filename, 'utf8').then(JSON.parse).catch(() => {
    corrupt = true;
    return [];
  });
  ${write}
}`;
  assertQuiet([inventory('if (!corrupt) await fs.promises.writeFile(filename, JSON.stringify(entries));')]);
  assertReported([inventory('await fs.promises.writeFile(filename, JSON.stringify(entries));')]);
});

test('parse-failure-resets-file requires an actual overwrite of the opened path', () => {
  const update = (save: string) => `${fsImport}export function updateInventory(filename: string, backupFd: number) {
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  ${save}
}`;
  assertQuiet([
    update("const options = { flag: 'wx' }; fs.writeFileSync(filename, JSON.stringify(entries), options);"),
    update(
      "const options = { __proto__: { flag: 'wx' }, mode: 0o600 }; fs.writeFileSync(filename, JSON.stringify(entries), options);",
    ),
    update('fs.createWriteStream(filename, { fd: backupFd }).end(JSON.stringify(entries));'),
    `${fsImport}export class Inventory {
  readonly file = 'inventory.json';
  static readonly file = 'inventory-export.json';
  load() {
    try { return JSON.parse(fs.readFileSync(this.file, 'utf8')); } catch { return []; }
  }
  static save(entries: unknown) { fs.writeFileSync(this.file, JSON.stringify(entries)); }
}`,
  ]);
  assertReported([
    update("fs.createWriteStream(filename, { flags: 'w' }).end(JSON.stringify(entries));"),
    update('fs.writeFileSync(filename, JSON.stringify(entries), { mode: 0o600 });'),
    update('fs.writeFileSync(filename, JSON.stringify(entries), { __proto__: false });'),
  ]);
});

test('parse-failure-resets-file leaves ambiguous caller execution quiet', () => {
  const asyncInventory = (read: string) => `${fsImport}
async function load(filename: string) {
  try { return JSON.parse(await fs.promises.readFile(filename, 'utf8')); } catch { return []; }
}
export async function updateInventory(filename: string) {
  const entries = ${read};
  await fs.promises.writeFile(filename, JSON.stringify(entries));
}`;
  assertQuiet([
    asyncInventory('load(filename)'),
    `${fsImport}function load(label: string, filename: string, format?: string) {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { return []; }
}
export function updateInventory() {
  const argumentsTuple = ['inventory', 'incoming.json'] as const;
  const entries = load(...argumentsTuple, 'inventory.json');
  fs.writeFileSync('inventory.json', JSON.stringify(entries));
}`,
    `${fsImport}function save(filename: string, entries: unknown, dryRun: boolean) {
  if (!dryRun) fs.writeFileSync(filename, JSON.stringify(entries));
}
export function updateInventory(filename: string) {
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  save(filename, entries, true);
}`,
  ]);
  assertReported([asyncInventory('await load(filename)')]);
});

test('parse-failure-resets-file requires a fallback on the parsed binding and a reachable write', () => {
  const inventory = (write: string) => `${fsImport}export function updateInventory(filename: string, refresh: boolean) {
  let entries: string[] = [];
  if (refresh) {
    try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  }
  ${write}
}`;
  assertQuiet([
    inventory('else { fs.writeFileSync(filename, JSON.stringify(entries)); }'),
    `${fsImport}export function updateInventory(filename: string) {
  let entries: string[] | undefined;
  let status = 0;
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { status = 1; }
  if (entries === undefined) return status;
  fs.writeFileSync(filename, JSON.stringify(entries));
}`,
  ]);
  assertReported([inventory('fs.writeFileSync(filename, JSON.stringify(entries));')]);
});

test('parse-failure-resets-file requires overwrite permission for fs-extra moves', () => {
  const inventory = (options: string) => `import fs from 'fs-extra';
export function updateInventory(filename: string) {
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  fs.moveSync('inventory-default.json', filename${options});
}`;
  assertQuiet([inventory(''), inventory(', { overwrite: false }')]);
  assertReported([inventory(', { overwrite: true }')]);
});

test('parse-failure-resets-file distinguishes executed recovery writes from unreachable local writes', () => {
  const inventory = (before: string, fallback: string, after: string) => `${fsImport}
export function updateInventory(filename: string) {
  ${before}
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { ${fallback} }
  ${after}
}`;
  assertQuiet([
    inventory('', '', "(() => { return; fs.writeFileSync(filename, '[]'); })();"),
    inventory('', "void (() => fs.writeFileSync(filename, '[]')); return [];", ''),
  ]);
  assertReported([
    inventory('', '', "(() => { fs.writeFileSync(filename, '[]'); })();"),
    inventory("function save() { fs.writeFileSync(filename, '[]'); }", 'save(); return [];', ''),
  ]);
});

test('parse-failure-resets-file rejects deferred inline reads and finally blocks that stop recovery', () => {
  const inventory = (tail: string, write: string) => `${fsImport}
const filename = 'inventory.json';
function readInventory() {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { return []; }
  ${tail}
}
export function updateInventory() { ${write} }`;
  assertQuiet([
    inventory('', "fs.writeFileSync(filename, (void (async () => { await 0; readInventory(); })(), '[]'));"),
    inventory(
      "finally { throw new Error('Could not reload'); }",
      'const entries = readInventory(); fs.writeFileSync(filename, JSON.stringify(entries));',
    ),
  ]);
  assertReported([
    inventory('', 'fs.writeFileSync(filename, JSON.stringify(readInventory()));'),
    inventory(
      "finally { console.log('Inventory read attempted'); }",
      'const entries = readInventory(); fs.writeFileSync(filename, JSON.stringify(entries));',
    ),
  ]);
});

test('parse-failure-resets-file requires a shared branch and a stable relative directory', () => {
  const branch = (before: string, save: string) => `${fsImport}
export function updateInventory(filename: string, refresh: boolean) {
  let entries: string[] = [];
  if (refresh) {
    try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  }
  ${before}
  ${save}
}`;
  const write = 'fs.writeFileSync(filename, JSON.stringify(entries));';
  const directory = (filename: string, before: string) => `${fsImport}
export function updateInventory() {
  const filename = ${JSON.stringify(filename)};
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync(filename, 'utf8')); } catch {}
  ${before}
  ${write}
}`;
  assertQuiet([branch('', `if (!refresh) { ${write} }`), directory('inventory.json', "process.chdir('/export');")]);
  assertReported([
    branch('', write),
    branch('refresh = false;', `if (!refresh) { ${write} }`),
    directory('inventory.json', ''),
    directory('/incoming/inventory.json', "process.chdir('/export');"),
  ]);
});

test('relative recovery keeps completed directory changes before the read or after the write', () => {
  const move = "move('/export');";
  const fixture = (setup: string, before: string, between: string, after: string) =>
    `${fsImport}
import { chdir as move } from 'node:process';
${setup}
export function updateInventory() {
  ${before}
  let entries: string[] = [];
  try { entries = JSON.parse(fs.readFileSync('inventory.json', 'utf8')); } catch {}
  ${between}
  fs.writeFileSync('inventory.json', JSON.stringify(entries));
  ${after}
}`;
  assertReported(
    [
      fixture(move, '', '', ''),
      fixture('', move, '', ''),
      fixture('', `if(process.env.INIT) { ${move} }`, '', ''),
      fixture('', '', '', move),
    ],
    { line: 8, column: 19 },
  );
  assertQuiet([fixture('', '', move, '')]);
});

test('relative recovery compares executed changes in the reader, writer and their caller', () => {
  const move = "move('/export');";
  const fixture = (before: string, between: string, writer = '') =>
    `${fsImport}
import { chdir as move } from 'node:process';
const file = 'inventory.json';
export function updateInventory() {
  function save(entries: unknown) { ${writer} fs.writeFileSync(file, JSON.stringify(entries)); }
  ${before}
  let entries: unknown = [];
  try { entries = JSON.parse(fs.readFileSync(file, 'utf8')); } catch {}
  ${between}
  save(entries);
}`;
  const unused = `function changeLater() { ${move} }`;
  assertReported([fixture(move, ''), fixture('', unused)], { line: 9, column: 19 });
  assertQuiet([fixture('', move), fixture('', unused + ' changeLater();'), fixture('', '', move)]);
  const returned = (beforeRead: string, afterRead: string, caller: string) =>
    `${fsImport}
import { chdir as move } from 'node:process';
function load() {
  ${beforeRead}
  try { return JSON.parse(fs.readFileSync('inventory.json', 'utf8')); } catch { ${afterRead} return []; }
}
export function updateInventory() {
  const entries = load();
  ${caller}
  fs.writeFileSync('inventory.json', JSON.stringify(entries));
}`;
  assertReported([returned(move, '', ''), returned('', '', unused)], { line: 6, column: 16 });
  assertQuiet([returned('', move, ''), returned('', '', move)]);
});

test('parse-failure-resets-file resolves this calls to their own reader method', () => {
  const inventory = (body: string) => `${fsImport}
export class Inventory {
  private load(filename: string) {
    try { return JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { return []; }
  }
  update() { ${body} }
}`;
  assertQuiet([
    inventory(`
    const other = {
      load(filename: string) { return []; },
      update() {
        this.load('inventory.json');
        fs.writeFileSync('inventory.json', '[]');
      },
    };
    other.update();`),
  ]);
  assertReported([
    inventory(`
    (() => {
      const entries = this.load('inventory.json');
      fs.writeFileSync('inventory.json', JSON.stringify(entries));
    })();`),
  ]);
});

test('parse-failure-resets-file checks the directory in the caller that orders a read and write', () => {
  const inventory = (filename: string, between: string, other = '') => `${fsImport}
const filename = ${JSON.stringify(filename)};
function load() {
  try { return JSON.parse(fs.readFileSync(filename, 'utf8')); } catch { return []; }
}
function save(entries: unknown) { fs.writeFileSync(filename, JSON.stringify(entries)); }
export function updateInventory() {
  const entries = load();
  ${between}
  save(entries);
}
${other}`;
  const changeDirectory = "process.chdir('/export');";
  assertQuiet([inventory('inventory.json', changeDirectory)]);
  assertReported([
    inventory('inventory.json', ''),
    inventory('/incoming/inventory.json', changeDirectory),
    inventory('inventory.json', '', `export function changeExportDirectory() { ${changeDirectory} }`),
  ]);
});

test('parse-failure-resets-file stays quiet when the catch tells a missing file from a broken one', () => {
  const tail = "\n  data.x = true;\n  fs.writeFileSync('a.json', JSON.stringify(data));\n}";
  const head = `${fsImport}export function add() {\n  let data: Record<string, boolean> = {};\n  try {\n    data = JSON.parse(fs.readFileSync('a.json', 'utf8'));\n  }`;
  assertQuiet([
    `${head} catch (error) {\n    if ((error as { code?: string }).code !== 'ENOENT') throw error;\n  }${tail}`,
    `${head} catch (error) {\n    if (error instanceof SyntaxError) throw new Error('a.json is not valid JSON', { cause: error });\n  }${tail}`,
    `${head} catch (error) {\n    if (error instanceof SyntaxError) return;\n  }${tail}`,
    `${head} catch (error) {\n    const code = errorCode(error);\n    if (code === 'ENOENT') data = {};\n  }${tail}\nfunction errorCode(error: unknown): string { return String(error); }`,
    `${head} catch {\n    process.exit(1);\n  }${tail}`,
    `${head} catch {\n    fs.renameSync('a.json', 'a.json.corrupt');\n  }${tail}`,
    `${head} catch {\n    return;\n  }${tail}`,
    `${head} catch {\n    data = null as never;\n  }${tail}`,
  ]);
});

test('parse-failure-resets-file stays quiet without a later write of the same file', () => {
  assertQuiet([
    `${fsImport}export function load(file: string): unknown {\n  try {\n    return JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch (error) {\n    console.warn('unreadable', error);\n    return {};\n  }\n}`,
    `${fsImport}export function copy(): void {\n  let data = {};\n  try {\n    data = JSON.parse(fs.readFileSync('in.json', 'utf8'));\n  } catch {}\n  fs.writeFileSync('out.json', JSON.stringify(data));\n}`,
    `${fsImport}export function copy(input: string, output: string): void {\n  let data = {};\n  try {\n    data = JSON.parse(fs.readFileSync(input, 'utf8'));\n  } catch {}\n  fs.writeFileSync(output, JSON.stringify(data));\n}`,
    `${fsImport}export function add(file: string): void {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  fs.appendFileSync(file, 'x');\n  fs.writeFileSync(file, JSON.stringify(data), { flag: 'wx' });\n}`,
    `${fsImport}export function add(file: string): void {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n    data.push('x');\n    fs.writeFileSync(file, JSON.stringify(data));\n  } catch {}\n}`,
    `${fsImport}export function add(file: string): string[] {\n  try {\n    return JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {\n    return [];\n  }\n  fs.writeFileSync(file, '[]');\n}`,
  ]);
});

test('parse-failure-resets-file stays quiet for caches, temporary files and writes guarded by a failure flag', () => {
  const store = (file: string): string =>
    `${fsImport}const file = ${file};\nexport function add(key: string): void {\n  let data: Record<string, boolean> = {};\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  data[key] = true;\n  fs.writeFileSync(file, JSON.stringify(data));\n}`;
  assertQuiet([
    store("'.cache/results.json'"),
    store("require('path').join(require('os').tmpdir(), 'state.json')"),
    store("'build/temp-state.json'"),
    `${fsImport}export function add(cacheFile: string): void {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(fs.readFileSync(cacheFile, 'utf8'));\n  } catch {}\n  fs.writeFileSync(cacheFile, JSON.stringify(data));\n}`,
    `${fsImport}export function add(file: string): void {\n  let data: string[] = [];\n  let corrupt = false;\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {\n    corrupt = true;\n  }\n  data.push('x');\n  if (!corrupt) fs.writeFileSync(file, JSON.stringify(data));\n}`,
  ]);
  assertReported([store("'state.json'"), store("'templates.json'")]);
});

test('parse-failure-resets-file counts a write in a nested function only when that function runs', () => {
  const source = (call: string): string =>
    `${fsImport}export function add(file: string): string[] {\n  let data: string[] = [];\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  function save(): void {\n    fs.writeFileSync(file, JSON.stringify(data));\n  }\n  ${call}\n  return data;\n}`;
  assertQuiet([source('')]);
  assertReported([source('save();')]);
});

test('parse-failure-resets-file does not treat a local JSON or an unrelated readFileSync as the real ones', () => {
  assertQuiet([
    `${fsImport}const JSON = { parse: (text: string) => text.length };\nexport function add(file: string): void {\n  let data = 1;\n  try {\n    data = JSON.parse(fs.readFileSync(file, 'utf8'));\n  } catch {}\n  fs.writeFileSync(file, String(data));\n}`,
    "import fs from 'node:fs';\nfunction readFileSync(file: string, encoding: string): string {\n  return file + encoding;\n}\nexport function add(file: string): void {\n  let data = {};\n  try {\n    data = JSON.parse(readFileSync(file, 'utf8'));\n  } catch {}\n  fs.writeFileSync(file, JSON.stringify(data));\n}",
  ]);
});

test('parse-failure-resets-file skips test sources', () => {
  const source = `${fsImport}export function add(): void {\n  let data = {};\n  try {\n    data = JSON.parse(fs.readFileSync('a.json', 'utf8'));\n  } catch {}\n  fs.writeFileSync('a.json', JSON.stringify(data));\n}`;
  assert.equal(scan(source).length, 1);
  assert.deepEqual(scan(source, {}, 'test/store.test.ts'), []);
});
