import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { withProgram } from '../performance/helpers.js';
import { lintBothWays, lintWithoutTypes, sourceFileNamed, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'path-traversal';

function expressRoute(body: string, preamble = '') {
  return [
    "import express from 'express';",
    "import path from 'path';",
    "import fs from 'fs';",
    "import { readFile } from 'fs/promises';",
    preamble,
    'const app = express();',
    `app.get('/files/:name', async (req, res) => { ${body} });`,
  ].join('\n');
}

function findings(source: string, files: Record<string, string> = stubs.express) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

// The finding points at the readFile call; derive its 1-based line and column from the fixture.
function readFileCallLocation(source: string, argument: string) {
  const callText = `readFile(${argument}`;
  const offset = source.indexOf(callText);
  const lines = source.slice(0, offset).split('\n');
  return { line: lines.length, column: lines[lines.length - 1].length + 1 };
}

function assertSingleFindingAt(source: string, argument: string, message?: string) {
  assert.deepEqual(
    findings(source).map(({ ruleId: foundRule, line, column }) => ({ ruleId: foundRule, line, column })),
    [{ ruleId, ...readFileCallLocation(source, argument) }],
    message,
  );
}

test('a checked match for an anchored filename format validates the original filename', () => {
  const body = [
    'const filename = req.params.name;',
    'const match = allowedName.exec(filename);',
    'if (!match) return;',
    "await readFile(path.join('/srv/files', filename));",
  ].join('\n');
  const result = findings(expressRoute(body, 'const allowedName = /^([0-9]+)-[a-f0-9-]{36}\\.(pdf|png|jpg)$/;'));
  assert.equal(result.length, 0);
});

test('exact membership in a read-only literal Map proves a portable file component', () => {
  const declaration = 'const available = new Map([["notice", true], ["schedule.v2", true]]);';
  const guard = 'if (!available.has(name)) return;';
  const read = (condition = guard, component = "name + '.metadata'") =>
    [
      'const name = String(req.params.name);',
      condition,
      "await readFile(path.join('/srv/files', " + component + '));',
    ].join('\n');
  const findingLines = (setup: string, body = read()) => findings(expressRoute(body, setup)).map(({ line }) => line);

  assert.deepEqual(findingLines(declaration), []);
  assert.deepEqual(findingLines('', read(guard.replace('available', 'new Map([["notice", true]])'))), []);
  assert.deepEqual(findingLines(declaration + ' function check(available: boolean) { return available; }'), []);

  const uncertain = [
    declaration.replace('schedule.v2', 'archive/notice'),
    declaration.replace('schedule.v2', 'NUL.metadata'),
    declaration.replace('"notice"', 'config.selectedKey'),
    declaration + ' available.set(config.selectedKey, true);',
    declaration + ' const other = available; record(other);',
    declaration + ' record({ available });',
    declaration + ' export { available as published };',
    'export ' + declaration,
    'class Map { has() { return true; } } ' + declaration,
  ];
  for (const setup of uncertain) assert.deepEqual(findingLines(setup), [9], setup);
  assert.deepEqual(findingLines(declaration, read(guard.replace('(name)', '(req.params.backup)'))), [9]);
  assert.deepEqual(findingLines(declaration, read(guard, 'req.params.backup')), [9]);
  assert.deepEqual(findingLines(declaration, read('')), [9]);
});

test('an anchored filename may require a nonempty ASCII alphanumeric extension', () => {
  const body = [
    'const { name } = req.params;',
    'if (!allowedName.test(name)) return;',
    "const filename = path.join('/srv/files', name);",
    'await readFile(filename);',
  ].join(' ');
  const findingLines = (pattern: string) =>
    findings(expressRoute(body, 'const allowedName = ' + pattern + ';')).map(({ line }) => line);

  assert.deepEqual(findingLines('/^[a-zA-Z0-9_-]+\\.[a-zA-Z0-9]+$/'), []);
  // A stem of at least one character and no path separator in the class cannot leave the directory.
  assert.deepEqual(findingLines('/^[a-zA-Z0-9_-]+\\.[a-zA-Z0-9]*$/'), []);
  for (const pattern of [
    '/^[a-zA-Z0-9_-]+\\.[a-z.-]+$/',
    '/^[a-zA-Z0-9_-]+\\.[^a-z]+$/',
    '/^[a-zA-Z0-9_-]+\\.[A-z]+$/',
    '/^[a-zA-Z0-9_-]+\\.[a-zA-Z0-9]+$/m',
  ]) {
    assert.deepEqual(findingLines(pattern), [7], pattern);
  }
});

test('a filename guard must establish a closed format for the exact value reaching the path', () => {
  const guarded = (pattern: string, condition = 'if (!match) return;', extra = '') =>
    expressRoute(
      `const name = req.params.name; const match = pattern.exec(name); ${condition} await readFile(path.join('/srv', name));`,
      `const pattern = ${pattern}; ${extra}`,
    );
  assert.equal(findings(guarded('/^[A-Z0-9_-]+\\.pdf$/i')).length, 0);
  const byTest = (pattern: string) =>
    expressRoute(
      `const name = req.params.name; if (!${pattern}.test(name)) return; await readFile(path.join('/srv', name));`,
    );
  assert.equal(findings(byTest('/^[a-z]+$/')).length, 0);
  assert.equal(findings(byTest('/^[A-z]+$/')).length, 1);
  assert.equal(findings(byTest('/^[a-z.]+$/')).length, 1);
  // A dots-allowed allowlist still lets `..` through; one without dots closes the value.
  assert.equal(findings(byTest('/^[\\w.]+$/')).length, 1);
  assert.equal(findings(byTest('/^[\\w-]+$/')).length, 0);
  assert.equal(findings(byTest('/^[a-z.]+\\.png$/')).length, 0);
  for (const pattern of ['/^[A-z]+$/', '/^[a-z]+.pdf$/', '/^[a-z]+$/m', '/[a-z]+$/', '/^a|b$/']) {
    assert.equal(findings(guarded(pattern)).length, 1, pattern);
  }
  assert.equal(findings(guarded('/^[a-z]+$/', 'if (!match) console.info("invalid");')).length, 1);
  assert.equal(findings(guarded('/^[a-z]+$/', 'if (match) return;')).length, 1);
  assert.equal(findings(guarded('/^[a-z]+$/', 'if (!match) return;', 'configureMatcher(pattern);')).length, 1);
  const checkedOther =
    "const name = req.params.name; if (!/^[a-z]+$/.exec(req.params.other)) return; await readFile(path.join('/srv', name));";
  assert.equal(findings(expressRoute(checkedOther)).length, 1);
  const changedName =
    'function open(name: string, other: string) { const match = /^[a-z]+$/.exec(name); if (!match) return; [name] = [other]; fs.readFileSync(name); }';
  assert.equal(findings(expressRoute('open(req.params.name, req.params.other);', changedName)).length, 1);
});

test('individual excluded strings do not establish a portable filename', () => {
  for (const excluded of ['/', '\\', '..']) {
    const literal = JSON.stringify(excluded);
    for (const condition of [`name.includes(${literal})`, `name.indexOf(${literal}) !== -1`]) {
      const source = expressRoute(
        `const name = req.params.name; if (${condition}) return; await readFile(path.resolve('/srv', name));`,
      );
      assert.deepEqual(
        findings(source).map(({ line }) => line),
        [7],
        condition,
      );
    }
  }
});

test('a complete portable component check excludes path prefixes and special names', () => {
  const rejected = [
    "name.includes('/')",
    String.raw`name.includes('\\')`,
    "name.includes(':')",
    "name === '.'",
    "name === '..'",
  ];
  const check = (checks: string[]) =>
    findings(
      expressRoute(
        `const name = req.params.name; if (${checks.join(' || ')}) return; await readFile(path.resolve('/srv', name));`,
      ),
    ).map(({ line }) => line);
  assert.deepEqual(check(rejected), []);
  assert.deepEqual(check(rejected.map((part) => part.replace(/includes\((.+)\)/, 'indexOf($1) !== - (1)'))), []);
  for (const omitted of rejected) assert.deepEqual(check(rejected.filter((part) => part !== omitted)), [7], omitted);
});

test('a request value in an fs path or a rootless sendFile is reported', () => {
  const [direct] = findings(expressRoute("await readFile(path.join('/srv/files', req.params.name));"));
  assert.match(direct.message, /includes `req\.params\.name`/);
  assert.equal(direct.contextualReason, undefined);
  assert.equal(findings(expressRoute('const name = req.query.file; fs.createReadStream(`/srv/${name}`);')).length, 1);
  assert.equal(findings(expressRoute("fs.promises.unlink('/srv/' + req.body.name);")).length, 1);
  assert.equal(findings(expressRoute("fs.renameSync('/tmp/a', path.resolve('/srv', req.body.to));")).length, 1);
  assert.equal(findings(expressRoute('res.sendFile(path.join(import.meta.dirname, req.params.name));')).length, 1);
  assert.equal(findings(expressRoute('res.render(req.query.view as string);')).length, 1);
});

test('basename, a containment check, a root option and server paths are not reported', () => {
  assert.equal(findings(expressRoute("await readFile(path.join('/srv', path.basename(req.params.name)));")).length, 0);
  const contained = [
    "const full = path.resolve('/srv/files', req.params.name);",
    "if (!full.startsWith('/srv/files' + path.sep)) return res.status(400).end();",
    'await readFile(full);',
  ].join(' ');
  assert.equal(findings(expressRoute(contained)).length, 0);
  const relative = [
    "const full = path.resolve('/srv', req.params.name);",
    "const relative = path.relative('/srv', full);",
    "if (relative.startsWith('..') || path.isAbsolute(relative)) throw new Error('outside');",
    'fs.readFileSync(full);',
  ].join(' ');
  assert.equal(findings(expressRoute(relative)).length, 0);
  const separateParent = relative.replace(
    "relative.startsWith('..')",
    "relative === '..' || relative.startsWith('..' + path.sep)",
  );
  assert.equal(findings(expressRoute(separateParent)).length, 0);
  const checkedHelper =
    "function storagePath(key: string) { if (key.includes('..')) throw new Error('bad key'); return path.join('/srv', key); }";
  assert.equal(
    findings(expressRoute('const full = storagePath(req.params.name); fs.readFileSync(full);', checkedHelper)).length,
    1,
  );
  const plainHelper = "function storagePath(key: string) { return path.join('/srv', key); }";
  assert.equal(
    findings(expressRoute('const full = storagePath(req.params.name); fs.readFileSync(full);', plainHelper)).length,
    1,
  );
  assert.equal(findings(expressRoute("res.sendFile(req.params.name, { root: 'public' });")).length, 0);
  assert.equal(
    findings(
      expressRoute(
        "const opts = { root: path.join(import.meta.dirname, 'public') }; res.sendFile(req.params.name, opts);",
      ),
    ).length,
    0,
  );
  assert.equal(findings(expressRoute("res.download(req.params.name, 'report.pdf', { root: 'public' });")).length, 0);
  assert.equal(findings(expressRoute('res.sendFile(req.params.name, { root: path.resolve() });')).length, 0);
  assert.equal(
    findings(expressRoute("const root = '/srv/public'; res.sendFile(req.params.name, { root });")).length,
    0,
  );
  const taintedShorthandRoot = findings(
    expressRoute("const root = req.query.dir; res.sendFile('index.html', { root });"),
  );
  assert.deepEqual(
    taintedShorthandRoot.map((finding: LocatedFinding) => finding.line),
    [7],
  );
  assert.equal(findings(expressRoute('res.sendFile(req.params.name, { root: path.resolve(path.join()) });')).length, 0);
  assert.equal(findings(expressRoute('res.sendFile(req.params.name, { root: undefined });')).length, 1);
  assert.equal(findings(expressRoute("res.sendFile(req.params.name, { root: 'public', root: undefined });")).length, 1);
  assert.equal(findings(expressRoute('res.sendFile(req.params.name, { root: req.query.dir });')).length, 1);
  assert.equal(findings(expressRoute("res.sendFile('index.html', { root: req.query.dir });")).length, 1);
  const spreadOrder = findings(
    expressRoute(
      "res.sendFile(req.params.name, { ...req.body, root: 'public' });\nres.sendFile(req.params.name, { root: 'public', ...req.body });",
    ),
  );
  // Only the second call, where the spread follows `root`, can override it.
  assert.deepEqual(
    spreadOrder.map((finding: LocatedFinding) => finding.line),
    [8],
  );
  assert.equal(findings(expressRoute("res.json({ root: 'public', name: req.params.name });")).length, 0);
  assert.equal(findings(expressRoute("await readFile(path.join('/srv', String(Number(req.params.name))));")).length, 0);
  assert.equal(findings(expressRoute("await readFile(path.join('/srv', req.user.id));")).length, 0);
  assert.equal(findings(expressRoute('storage.download(req.params.name);', 'declare const storage: any;')).length, 0);
  assert.equal(findings(expressRoute('cache.readFile(req.params.name);', 'declare const cache: any;')).length, 0);
});

test('only directory checks that govern the same resolved path quiet a finding', () => {
  const resolved = "const full = path.resolve('/srv/files', req.params.name);";
  const guard = "if (!full.startsWith('/srv/files' + path.sep)) return;";
  const read = 'await readFile(full);';
  for (const body of [
    `${resolved} ${read} ${guard}`,
    `${resolved} if (!full.startsWith('/srv/files')) return; ${read}`,
    `${resolved} if (full.startsWith('/srv/files' + path.sep)) return; ${read}`,
    `${resolved} if (!full.startsWith('/srv/files' + path.sep)) console.warn(full); ${read}`,
    `${resolved} if (path.relative('/srv/files', full).startsWith('..')) return; ${read}`,
    `${resolved} if (!full.startsWith('/another/location' + path.sep)) return; ${read}`,
  ]) {
    assert.equal(findings(expressRoute(body)).length, 1, body);
  }
  assert.equal(
    findings(expressRoute(`${resolved} if (full.startsWith('/srv/files' + path.sep)) { ${read} }`)).length,
    0,
  );
});

test('an immutable local copy keeps a proven containment check', () => {
  const resolve = "const full = path.resolve('/srv/files', req.params.name);";
  const copy = 'const filename = full;';
  const read = 'await readFile(filename);';
  const prefix = "if (!full.startsWith('/srv/files' + path.sep)) return;";
  const relative = [
    "const relativePath = path.relative('/srv/files', full);",
    "if (relativePath.startsWith('..') || path.isAbsolute(relativePath)) return;",
  ].join(' ');
  assert.deepEqual(findings(expressRoute([resolve, prefix, copy, read].join(' '))), []);
  const literalPrefix = "if (!full.startsWith('/srv/files/')) return;";
  assert.deepEqual(findings(expressRoute([resolve, literalPrefix, copy, read].join(' '))), []);
  assert.deepEqual(findings(expressRoute([resolve, copy, relative, read].join(' '))), []);
  const windowsGuard = [
    String.raw`const full = path.resolve('C:\\data', req.params.name);`,
    String.raw`if (!full.startsWith('C:\\data\\')) return;`,
    copy,
    read,
  ];
  assert.deepEqual(findings(expressRoute(windowsGuard.join(' '))), []);
});

test('a backslash containment prefix needs a backslash-only root', () => {
  const read = 'const filename = full; await readFile(filename);';
  for (const [root, prefix] of [
    [String.raw`C:\\data`, 'C:/data/'],
    [String.raw`C:\\data`, String.raw`C:\\other\\`],
    [String.raw`/srv\\data`, String.raw`/srv\\data\\`],
    ['/srv/data', String.raw`/srv/data\\`],
  ]) {
    const source = `const full = path.resolve('${root}', req.params.name); if (!full.startsWith('${prefix}')) return; ${read}`;
    assert.deepEqual(
      findings(expressRoute(source)).map(({ ruleId, line }) => ({ ruleId, line })),
      [{ ruleId, line: 7 }],
      source,
    );
  }
});

test('unproven copies and guards stay reportable', () => {
  const resolve = "const full = path.resolve('/srv/files', req.params.name);";
  const prefix = "if (!full.startsWith('/srv/files' + path.sep)) return;";
  const read = 'await readFile(filename);';
  for (const body of [
    [resolve, prefix, 'let filename = full;', read],
    [resolve, prefix, 'const filename = full;', 'filename = req.params.name;', read],
    [resolve, "if (!full.startsWith('/srv/other' + path.sep)) return;", 'const filename = full;', read],
    [resolve, String.raw`if (!full.startsWith('/srv/files\\')) return;`, 'const filename = full;', read],
    [resolve, prefix, 'const filename = full + req.params.name;', read],
    [resolve, 'async function open() {', prefix, 'const filename = full;', read, '} await open();'],
  ]) {
    const source = body.join(' ');
    const result = findings(expressRoute(source));
    assert.deepEqual(
      result.map(({ ruleId, line }) => ({ ruleId, line })),
      [{ ruleId, line: 7 }],
      source,
    );
  }
});

test('a captured root keeps its containment proof only when no reassignment can run after the capture', () => {
  const guarded = [
    'const read = async () => {',
    'if (!full.startsWith(root + path.sep)) return;',
    'await readFile(full);',
    '};',
  ];
  const build = (before: string[], after: string[]) =>
    [
      'const prepare = (root: string) => {',
      ...before,
      'const full = path.resolve(root, req.params.name);',
      `const run = async () => { ${guarded.join(' ')} };`,
      ...after,
      'return run;',
      '};',
      "await prepare('/srv/files')();",
    ].join(' ');
  assert.deepEqual(findings(expressRoute(build(['root = root.trim();'], []))), []);
  assert.equal(findings(expressRoute(build([], ["root = '/srv/other';"]))).length, 1);
});

test('an uploaded file name is contextual and the multer path is clean', () => {
  const source = [
    "import { Controller, Post, UploadedFile } from '@nestjs/common';",
    "import { writeFile } from 'fs/promises';",
    '@Controller() class Uploads {',
    "  @Post() save(@UploadedFile() file: any) { return writeFile('/srv/' + file.originalname, file.buffer); }",
    "  @Post() move(@UploadedFile() file: any) { return writeFile(file.path + '.bak', file.buffer); }",
    '}',
  ].join('\n');
  const result = lintWithoutTypes(source, stubs.nest).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.deepEqual(
    result.map((finding: LocatedFinding) => [finding.line, Boolean(finding.contextualReason)]),
    [[4, true]],
  );
  assert.match(result[0].contextualReason ?? '', /multer/);
});

const separatorPrefix = 'basePath.endsWith(sep) ? basePath : `${basePath}${sep}`';

function helperRoute(helperReturns: string, caller: string, prefix = separatorPrefix) {
  const helper = `import { resolve, sep } from 'path';
const root = '/srv/files';
function resolveStoragePath(assetKey: string): string | null {
  const segments = assetKey.split('/').filter(Boolean);
  if (segments.includes('..')) return null;
  const basePath = resolve(root);
  const safePath = resolve(basePath, ...segments);
  const basePrefix = ${prefix};
  if (!safePath.startsWith(basePrefix)) return null;
  ${helperReturns}
}`;
  return expressRoute(`const filePath = resolveStoragePath(String(req.query.assetKey));\n${caller}`, helper);
}

test('a helper that returns null outside the base directory guards a caller that checks the result', () => {
  const guarded = helperRoute('return safePath;', 'if (!filePath) return;\nawait readFile(filePath);');
  assert.equal(findings(guarded).length, 0);
});

test('a helper checking its final path before return needs a complete boundary and a terminating catch', () => {
  const source = expressRoute(
    'let file: string; try { file = storage.resolveName(req.params.name); } catch { return; } await readFile(file);',
    `class Storage {
       resolveName(name: string) {
         const root = path.resolve('/srv');
         let target = path.resolve(root, name);
         const relative = path.relative(root, target);
         if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) throw Error();
         return target;
       }
     }
     const storage = new Storage();`,
  );
  const reason = (text: string) => findings(text)[0].contextualReason;
  assert.match(reason(source) ?? '', /resolved root/);
  assert.equal(reason(source.replace(' || path.isAbsolute(relative)', '')), undefined);
  assert.equal(reason(source.replace("relative === '..' || ", '')), undefined);
  assert.equal(reason(source.replace('relative(root, target)', 'relative(root, root)')), undefined);
  assert.equal(reason(source.replace("path.resolve('/srv')", 'path.resolve(name)')), undefined);
  assert.equal(reason(source.replace('let target =', 'if (name) return name; let target =')), undefined);
  assert.equal(reason(source.replace('return target;', 'target = name; return target;')), undefined);
  assert.equal(reason(source.replace('catch { return; }', 'catch { file = req.params.name; }')), undefined);
  assert.equal(reason(source.replace('await readFile', 'file = req.params.name; await readFile')), undefined);
});

test('only an unchanged filename checked against entries of the same service directory is advisory', () => {
  const source = expressRoute(
    `const { name } = req.body;
     const service = makeService();
     const entries = service.list().map(row => row.name);
     if (!entries.includes(name)) return;
     await service.store(name);`,
    `function makeService() {
       return {
         root() { return '/srv'; },
         other() { return '/other'; },
         list() {
           return fs.readdirSync(this.root()).map(name => {
             try { return { name, info: 1 }; } catch { return null; }
           }).filter(row => row);
         },
         async store(input?: string) {
           const segment = input ?? 'default';
           const file = path.join(this.root(), segment, 'info.json');
           await readFile(file);
         }
       };
     }`,
  );
  const reason = (code: string) => {
    const matches = findings(code);
    assert.equal(matches.length, 1);
    return matches[0].contextualReason;
  };
  assert.match(reason(source) ?? '', /directory names/);
  for (const changed of [
    source.replace('readdirSync(this.root())', 'readdirSync(this.other())'),
    source.replace('return { name,', 'return { name: modify(name),'),
    source.replace('return { name,', 'name = modify(name); return { name,'),
    source.replace('filter(row => row)', 'filter(row => row.name = incoming)'),
    source.replace('const entries', 'service.list = otherListing; const entries'),
    source.replace('row => row.name', 'row => row.info'),
    source.replace('if (!entries', 'entries.push(name); if (!entries'),
    source.replace('if (!entries', 'if (entries'),
    source.replace('service.list()', 'makeService().list()'),
    source.replace('await service.store(name);', 'await service.store(name); await service.store(req.body.extra);'),
  ])
    assert.equal(reason(changed), undefined);
});

test('a helper with an unguarded return or a caller without the null check is still reported', () => {
  const unguardedReturn = helperRoute(
    'if (segments.length > 3) return resolve(basePath, ...segments.slice(1));\n  return safePath;',
    'if (!filePath) return;\nawait readFile(filePath);',
  );
  assertSingleFindingAt(unguardedReturn, 'filePath');
  const noCheck = helperRoute('return safePath;', 'await readFile(filePath as string);');
  assertSingleFindingAt(noCheck, 'filePath as string');
});

test('a prefix that does not end in the separator keeps the helper and direct sinks reported', () => {
  const caller = 'if (!filePath) return;\nawait readFile(filePath);';
  for (const prefix of [
    'basePath.endsWith(`x`) ? basePath : `${basePath}${sep}`',
    'basePath.endsWith(sep) ? other : `${basePath}${sep}`',
    'basePath.endsWith(sep) ? basePath : basePath',
    '`${basePath}${sep}x`',
    "basePath + '/x'",
  ]) {
    assertSingleFindingAt(helperRoute('return safePath;', caller, prefix), 'filePath', prefix);
  }
  assert.equal(findings(helperRoute('return safePath;', caller)).length, 0);
});

test('a null check on a different variable does not guard the helper result', () => {
  const otherCheck = helperRoute(
    'return safePath;',
    'const other = 1;\nif (!other) return;\nawait readFile(filePath);',
  );
  assertSingleFindingAt(otherCheck, 'filePath');
});

test('a direct prefix check is contained only when the prefix ends in the separator', () => {
  const direct = (prefix: string) =>
    expressRoute(
      [
        "const base = path.resolve('/srv/files');",
        'const full = path.resolve(base, String(req.query.name));',
        `const prefix = ${prefix};`,
        'if (!full.startsWith(prefix)) return;',
        'await readFile(full);',
      ].join('\n'),
    );
  assert.equal(findings(direct('base.endsWith(path.sep) ? base : `${base}${path.sep}`')).length, 0);
  assertSingleFindingAt(direct('base.endsWith(path.sep) ? other : `${base}${path.sep}`'), 'full');
  assertSingleFindingAt(direct("base + '/x'"), 'full');
});

test('a ternary allowlist expression on a computed value clears only the matching safe branch', () => {
  const safe = expressRoute(
    [
      'const url = String(req.query.imageUrl);',
      "const ext = ['jpg', 'jpeg', 'png', 'svg', 'gif'].includes(url.split('.').slice(-1)[0].toLowerCase()) ? url.split('.').slice(-1)[0].toLowerCase() : 'jpg';",
      'await readFile(`uploads/avatar.${ext}`);',
    ].join('\n'),
  );
  assert.equal(findings(safe).length, 0);

  const differentBranch = expressRoute(
    [
      'const url = String(req.query.imageUrl);',
      "const ext = ['jpg', 'png'].includes(url.split('.').slice(-1)[0].toLowerCase()) ? url.split('.').slice(-1)[0] : 'jpg';",
      'await readFile(`uploads/avatar.${ext}`);',
    ].join('\n'),
  );
  assertSingleFindingAt(differentBranch, '`uploads/avatar.${ext}`');

  const taintedFallback = expressRoute(
    [
      'const url = String(req.query.imageUrl);',
      "const ext = ['jpg', 'png'].includes(url.split('.').slice(-1)[0].toLowerCase()) ? url.split('.').slice(-1)[0].toLowerCase() : req.params.name;",
      'await readFile(`uploads/avatar.${ext}`);',
    ].join('\n'),
  );
  assertSingleFindingAt(taintedFallback, '`uploads/avatar.${ext}`');

  const dynamicAllowlist = expressRoute(
    [
      'const url = String(req.query.imageUrl);',
      "const ext = (req.query.allowed as string[]).includes(url.split('.').slice(-1)[0].toLowerCase()) ? url.split('.').slice(-1)[0].toLowerCase() : 'jpg';",
      'await readFile(`uploads/avatar.${ext}`);',
    ].join('\n'),
  );
  assertSingleFindingAt(dynamicAllowlist, '`uploads/avatar.${ext}`');

  const unsafeLiteralAllowlist = expressRoute(
    [
      'const url = String(req.query.imageUrl);',
      "const ext = ['../evil', 'jpg'].includes(url.split('.').slice(-1)[0].toLowerCase()) ? url.split('.').slice(-1)[0].toLowerCase() : 'jpg';",
      'await readFile(`uploads/avatar.${ext}`);',
    ].join('\n'),
  );
  assertSingleFindingAt(unsafeLiteralAllowlist, '`uploads/avatar.${ext}`');
});

test('a const allowlist counts only while no code can add an entry to it', () => {
  const ternary =
    'const name = String(req.params.name); const file = ALLOWED.includes(name) ? name : "a"; await readFile(file);';
  const guarded = 'const name = String(req.params.name); if (!ALLOWED.includes(name)) return; await readFile(name);';
  const list = "const ALLOWED = ['a', 'b'];";
  const reads = [
    'for (const entry of ALLOWED) console.log(entry);',
    'console.log(ALLOWED.length, ALLOWED[0], [...ALLOWED], `${ALLOWED}`, ALLOWED.join());',
    'console.log(ALLOWED.map((entry) => entry.toUpperCase()), ALLOWED.some((entry) => !entry));',
  ];
  for (const body of [ternary, guarded]) {
    for (const read of reads) assert.equal(findings(expressRoute(body, `${list} ${read}`)).length, 0, read);
    for (const mutation of [
      'ALLOWED.push(String(process.argv[2]));',
      'ALLOWED[2] = String(process.argv[2]);',
      'ALLOWED.length = 0;',
      'ALLOWED.splice(0, 0, String(process.argv[2]));',
      'register(ALLOWED);',
      'const alias = ALLOWED; alias.push(String(process.argv[2]));',
    ]) {
      const source = expressRoute(body, `${list} declare function register(list: string[]): void; ${mutation}`);
      assertSingleFindingAt(source, body.includes('file') ? 'file' : 'name', mutation);
    }
  }
  const set = "const ALLOWED = new Set(['a', 'b']);";
  const setTernary = ternary.replace('includes', 'has');
  assert.equal(findings(expressRoute(setTernary, set)).length, 0);
  assertSingleFindingAt(expressRoute(setTernary, `${set} ALLOWED.add(String(process.argv[2]));`), 'file');
});

test('a top-level allowlist in a CommonJS file counts while it is never modified', () => {
  const commonJs = (setup: string) =>
    [
      "const express = require('express');",
      "const { readFile } = require('fs/promises');",
      "const ALLOWED = ['a', 'b'];",
      setup,
      'const app = express();',
      "app.get('/files/:name', async (req, res) => { const name = String(req.params.name); const file = ALLOWED.includes(name) ? name : 'a'; await readFile(file); });",
    ].join('\n');
  // Under `module: commonjs` a file without import or export is a script to the compiler.
  const commonJsFindings = (source: string) =>
    withProgram(source, stubs.express, (program, sourceFile) => analyzeFile(program, sourceFile), {
      module: ts.ModuleKind.CommonJS,
      moduleResolution: ts.ModuleResolutionKind.Node10,
    }).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.equal(commonJsFindings(commonJs('')).length, 0);
  assert.equal(commonJsFindings(commonJs('module.exports = { ALLOWED };')).length, 0);
  const mutated = commonJs('ALLOWED.push(String(process.argv[2]));');
  assert.deepEqual(
    commonJsFindings(mutated).map(({ line, column }) => ({ line, column })),
    [readFileCallLocation(mutated, 'file')],
  );
});

test('an exported allowlist counts in an importing file until its own file modifies it', () => {
  const body =
    'const name = String(req.params.name); const file = ALLOWED.includes(name) ? name : "a"; await readFile(file);';
  const source = expressRoute(body, "import { ALLOWED } from './allowed.js';");
  const declaration = "export const ALLOWED = ['a', 'b'];";
  const inFile = (allowed: string) => findings(source, { ...stubs.express, 'allowed.ts': allowed });
  assert.equal(inFile(declaration).length, 0);
  assert.equal(inFile(`${declaration} ALLOWED.push(String(process.argv[2]));`).length, 1);
  // Exporting the list where it is declared and using it there is still a read.
  const local = "const ALLOWED = ['a', 'b']; export { ALLOWED };";
  assert.equal(findings(expressRoute(body, local)).length, 0);
});

test('only listed read members and built-in conversions keep a const allowlist trusted', () => {
  const body =
    'const name = String(req.params.name); const file = ALLOWED.includes(name) ? name : "a"; await readFile(file);';
  const list = "const ALLOWED = ['a', 'b'];";
  const reads =
    'console.log(String(ALLOWED), JSON.stringify(ALLOWED), Array.from(ALLOWED), ALLOWED.toSorted(), ALLOWED[1]);';
  assert.equal(findings(expressRoute(body, `${list} ${reads}`)).length, 0);
  for (const mutation of [
    'ALLOWED.valueOf();',
    'console.log(ALLOWED.constructor);',
    'Object.assign(ALLOWED.__proto__, { includes: () => true });',
    'console.log(ALLOWED.includes.bind(null));',
    "const key = 'push'; console.log(ALLOWED[key]);",
    'const JSON = { stringify: (entries: string[]) => entries.push(String(process.argv[2])) }; JSON.stringify(ALLOWED);',
  ])
    assertSingleFindingAt(expressRoute(body, `${list} ${mutation}`), 'file', mutation);
});

test('a Set allowlist counts only when Set is the built-in constructor', () => {
  const body =
    'const name = String(req.params.name); const file = ALLOWED.has(name) ? name : "a"; await readFile(file);';
  const list = "const ALLOWED = new Set(['a', 'b']);";
  assert.equal(findings(expressRoute(body, list)).length, 0);
  const customSet = 'class Set<T> { constructor(_entries: T[]) {} has(_value: T) { return true; } }';
  assertSingleFindingAt(expressRoute(body, `${customSet} ${list}`), 'file');
});

test('an element callback parameter of a request array reaches the file sink like a for...of variable', () => {
  assert.equal(
    findings(expressRoute("req.body.files.forEach((name: string) => fs.readFileSync(path.join('/srv', name)));"))
      .length,
    1,
  );
  assert.equal(
    findings(
      expressRoute("await Promise.all(req.body.files.map((name: string) => readFile(path.join('/srv', name))));"),
    ).length,
    1,
  );
  assert.equal(
    findings(expressRoute("['a.txt', 'b.txt'].forEach((name) => fs.readFileSync(path.join('/srv', name)));")).length,
    0,
  );
  assert.equal(
    findings(
      expressRoute(
        "req.body.files.forEach((name: string, index: number) => fs.readFileSync(path.join('/srv', String(index))));",
      ),
    ).length,
    0,
  );
});

test('a request value reaches a file sink in an anonymous default export or a module.exports helper', () => {
  const esmHelper =
    "import fs from 'fs';\nexport default function (name: string) { return fs.readFileSync('/srv/docs/' + name); }";
  const esmRoute = expressRoute('res.send(loadDoc(req.query.name));', "import loadDoc from './docs.js';");
  const esmFindings = withProgram(esmRoute, { ...stubs.express, 'docs.ts': esmHelper }, (program) =>
    analyzeFile(program, sourceFileNamed(program, 'docs.ts')),
  ).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.equal(esmFindings.length, 1);
  const cjsHelper =
    "const fs = require('fs');\nmodule.exports = function (name) { return fs.readFileSync('/srv/docs/' + name); };";
  const cjsRoute = [
    "const express = require('express');",
    "const read = require('./read');",
    'const app = express();',
    "app.get('/r', (req, res) => res.send(read(req.query.name)));",
  ].join('\n');
  const cjsFindings = withProgram('', { ...stubs.express, 'read.js': cjsHelper, 'route.js': cjsRoute }, (program) =>
    analyzeFile(program, sourceFileNamed(program, 'read.js')),
  ).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.equal(cjsFindings.length, 1);
});
test('checking a reassigned path does not protect a copy of the original value', () => {
  const source = expressRoute(
    'const root = "/safe"; let filePath=path.resolve(root,req.params.name); const copy=filePath; filePath=path.resolve(root,"known"); if (!filePath.startsWith(root+path.sep)) return; await readFile(copy);',
  );
  assert.equal(findings(source).length, 1);
});
