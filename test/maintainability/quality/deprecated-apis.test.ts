import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkDeprecatedApis } from '../../../lib/maintainability/quality/deprecated-apis.js';
import { buildFix } from '../../../lib/maintainability/cli/site-fix.js';
import { applyFix } from '../../../lib/maintainability/cli/apply-fix.js';
import type { Finding } from '../../../lib/shared/types.js';

function scan(text: string, file = 'sample.ts') {
  const sourceFile = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  return { sourceFile, findings: checkDeprecatedApis(sourceFile, file) };
}

function fixedAt(text: string, finding: Finding, sourceFile = scan(text).sourceFile) {
  const entry = {
    text,
    sourceFile,
    absolute: 'sample.ts',
    filename: 'sample.ts',
    lineStarts: [...sourceFile.getLineStarts()],
    scriptKind: sourceFile.scriptKind,
  };
  const fix = buildFix(finding, () => entry, { comments: false });
  if (!fix) return undefined;
  let after = text;
  applyFix(fix, { readFile: () => text, writeFile: (_file, value) => (after = value) });
  return { after, requiresReview: Boolean(fix.requiresReview) };
}

function fixed(text: string) {
  const { sourceFile, findings } = scan(text);
  return findings.map((finding) => fixedAt(text, finding, sourceFile));
}

function assertDeprecationLines(findings: Finding[], lines: readonly number[]): void {
  assert.deepEqual(
    findings.map(({ ruleId, line }) => ({ ruleId, line })),
    lines.map((line) => ({ ruleId: 'deprecated-node-api', line })),
  );
}

test('flags new Buffer and Buffer calls', () => {
  assert.equal(scan('const a = new Buffer(10);\nconst b = Buffer(x);\n').findings.length, 2);
  assert.equal(scan('const a = Buffer.alloc(10);\n').findings.length, 0);
});

test('does not flag a Buffer the file declares itself or one imported from node:buffer', () => {
  assert.equal(scan('function f(Buffer) { return new Buffer(1); }\n').findings.length, 0);
  assert.equal(scan("import { Buffer } from 'node:buffer';\nconst a = new Buffer(1);\n").findings.length, 1);
});

test('flags url.parse in each way the module can be bound', () => {
  const sources = [
    "import url from 'url';\nurl.parse(x);\n",
    "import * as u from 'node:url';\nu.parse(x);\n",
    "import { parse as p } from 'url';\np(x);\n",
    "const { parse } = require('url');\nparse(x);\n",
    "const u = require('node:url');\nu.parse(x);\n",
    "require('url').parse(x);\n",
  ];
  for (const source of sources) assert.equal(scan(source).findings.length, 1, source);
});

test('flags fs.exists but not existsSync, fs/promises or unrelated parse calls', () => {
  assert.equal(scan("import fs from 'node:fs';\nfs.exists(p, cb);\n").findings.length, 1);
  assert.equal(scan("import { exists } from 'fs';\nexists(p, cb);\n").findings.length, 1);
  assert.equal(scan("import fs from 'fs';\nfs.existsSync(p);\n").findings.length, 0);
  assert.equal(scan("import fs from 'fs/promises';\nfs.exists(p);\n").findings.length, 0);
  assert.equal(scan("import fs from 'fs-extra';\nfs.exists(p);\n").findings.length, 0);
  assert.equal(scan('JSON.parse(text);\nconst parse = (v) => v;\nparse(1);\n').findings.length, 0);
});

test('reports removed crypto APIs, only recursive rmdir, and proven deprecated Node modules', () => {
  const source = [
    "import { createCipher as cipher } from 'node:crypto';",
    "const crypto = require('crypto');",
    "import fs from 'node:fs';",
    "import { rmdir as remove } from 'node:fs/promises';",
    "import punycode from 'node:punycode';",
    "const domain = require('node:domain');",
    "import userland from 'punycode/';",
    "cipher('algorithm', password);",
    "crypto.createDecipher('algorithm', password);",
    'fs.rmdir(path, callback);',
    'fs.rmdir(path, { recursive: false }, callback);',
    'fs.rmdir(path, { recursive: true, ...unknown }, callback);',
    'fs.rmdirSync(path, { recursive: true });',
    'fs.promises.rmdir(path, { recursive: true });',
    'remove(path, { ...unknown, recursive: true });',
    'function local(createDecipher) { createDecipher(password); }',
    "userland.encode('sample');",
  ].join('\n');
  const { findings } = scan(source);
  assertDeprecationLines(findings, [5, 6, 8, 9, 13, 14, 15]);
  assert.match(findings[2].message, /Node.js 22/);
  assert.match(findings[4].message, /Node.js 25/);
  assert.ok(fixed(source).every((fix) => fix === undefined));
  assert.deepEqual(
    scan("function local(require) { require('node:domain'); require('crypto').createCipher('algorithm', password); }")
      .findings,
    [],
  );
});

test('keeps reassigned, shadowed and userland Node API lookalikes quiet', () => {
  for (const source of [
    "let crypto = require('crypto'); crypto = alternate; crypto.createCipher('algorithm', password);",
    "let { createCipher: cipher } = require('node:crypto'); cipher = replacement; cipher('algorithm', password);",
    "require = replacement; require('node:domain'); require('node:crypto').createCipher('algorithm', password);",
    "const fs = require('node:fs'); fs.promises.rmdir = replacement; fs.promises.rmdir(name, { recursive: true });",
    "import { createCipher as cipher } from 'node:crypto'; function local(cipher) { cipher('algorithm', password); }",
    "import domain from 'userland-domain'; import punycode from 'punycode/'; domain.create(); punycode.toASCII('example');",
  ]) {
    assert.deepEqual(scan(source).findings, [], source);
  }
});

test('distinguishes proven fs and fs/promises namespaces and aliases', () => {
  const source = [
    "import { promises as fs } from 'node:fs';",
    "const { promises: callbacks } = require('fs');",
    "const asyncFs = require('node:fs').promises;",
    "import standalone from 'node:fs/promises';",
    'fs.rmdir(target, { recursive: true });',
    'callbacks.rmdir(target, { recursive: true });',
    'asyncFs.rmdir(target, { recursive: true });',
    'standalone.rmdir(target, { recursive: true });',
    'standalone.promises.rmdir(target, { recursive: true });',
    'fs.promises.rmdir(target, { recursive: true });',
    "require('fs').promises.rmdir(target, { recursive: true });",
    "require('fs/promises').promises.rmdir(target, { recursive: true });",
  ].join('\n');
  assertDeprecationLines(scan(source).findings, [5, 6, 7, 8, 11]);
  assert.ok(fixed(source).every((fix) => fix === undefined));
});

test('detects proven deprecated modules in runtime re-exports and literal loads', () => {
  const source = [
    "export * from 'node:domain';",
    "export { default as codec } from 'node:punycode';",
    "export type * from 'node:domain';",
    "export { type Domain } from 'node:domain';",
    "void import('node:punycode');",
    "void import('node:domain', {});",
    "const legacy = require('domain');",
    "const encoder = require('punycode');",
    "const userland = require('punycode/');",
    "void import('punycode/');",
    "export * from './domain';",
    "import type { Domain as Type } from 'node:domain';",
    "import codec from 'punycode';",
    "export * from 'domain';",
    "void import('punycode');",
    "import type { Domain } from 'domain';",
    "export { type Encoder } from 'punycode';",
  ].join('\n');
  assertDeprecationLines(scan(source).findings, [1, 2, 5, 6, 7, 8, 13, 14, 15]);
  assert.ok(fixed(source).every((fix) => fix === undefined));
  assert.equal(scan("require('domain'); require('punycode');").findings.length, 2);
  assert.deepEqual(scan("function use(require) { require('domain'); require('punycode'); }").findings, []);
  assert.deepEqual(scan('const name = getModule(); void import(name); require(name);').findings, []);
});

test('names the replacement in the message', () => {
  const [buffer] = scan('new Buffer(1);\n').findings;
  assert.match(buffer.message, /Buffer\.alloc/);
  const [exists] = scan("import fs from 'fs';\nfs.exists(p, cb);\n").findings;
  assert.match(exists.message, /existsSync/);
  assert.equal(buffer.line, 1);
  assert.equal(buffer.column, 1);
});

test('rewrites new Buffer only when a literal shows alloc or from', () => {
  assert.equal(fixed('const a = new Buffer(16);\n')[0]?.after, 'const a = Buffer.alloc(16);\n');
  assert.equal(fixed("const a = new Buffer('hi', 'utf8');\n")[0]?.after, "const a = Buffer.from('hi', 'utf8');\n");
  assert.equal(fixed('const a = Buffer([1, 2]);\n')[0]?.after, 'const a = Buffer.from([1, 2]);\n');
  assert.equal(fixed('const a = new Buffer(size);\n')[0], undefined);
});

test('picks the rewrite from the flagged code, whatever the finding message says', () => {
  for (const [text, after] of [
    ['const a = new Buffer(16);\n', 'const a = Buffer.alloc(16);\n'],
    [
      "import url from 'url';\nconst a = url.parse('https://x/y').pathname;\n",
      "import url from 'url';\nconst a = new URL('https://x/y').pathname;\n",
    ],
  ]) {
    const [finding] = scan(text).findings;
    assert.equal(fixedAt(text, { ...finding, message: 'Reworded message.' })?.after, after);
  }
});

test('rewrites url.parse of an absolute literal to new URL for review, and leaves fs.exists alone', () => {
  assert.deepEqual(fixed("import url from 'url';\nconst a = url.parse('https://x/y').pathname;\n")[0], {
    after: "import url from 'url';\nconst a = new URL('https://x/y').pathname;\n",
    requiresReview: true,
  });
  assert.deepEqual(fixed("const u = require('url');\nconst a = (u.parse(`http://x/`)).host;\n")[0], {
    after: "const u = require('url');\nconst a = (new URL(`http://x/`)).host;\n",
    requiresReview: true,
  });
  assert.equal(fixed("import url from 'url';\nurl.parse('https://x/?a=1', true).query;\n")[0], undefined);
  assert.equal(fixed("import fs from 'fs';\nfs.exists(p, cb);\n")[0], undefined);
});

test('url.parse through an alias, a destructured require or an inline require replaces the whole callee', () => {
  const cases = [
    ["import { parse as p } from 'node:url';\np('https://x/y').hostname;\n", "\nnew URL('https://x/y').hostname;\n"],
    ["const { parse } = require('url');\nparse('https://x/y').protocol;\n", "\nnew URL('https://x/y').protocol;\n"],
    ["require('node:url').parse('https://x/y').pathname;\n", "new URL('https://x/y').pathname;\n"],
  ];
  for (const [source, expected] of cases) {
    const [result] = fixed(source);
    assert.ok(result?.after.endsWith(expected), `${source} -> ${result?.after}`);
  }
});

test('url.parse stays a manual finding when new URL would throw or read a missing field', () => {
  const sources = [
    "exports.a = (s) => require('node:url').parse(s).query;\n",
    "const url = require('url');\nexports.b = (s) => url.parse(s).query;\n",
    "const url = require('url');\nexports.e = (req) => url.parse(req.url).pathname;\n",
    "const url = require('url');\nexports.d = (s) => url.parse(s).pathname;\n",
    "const url = require('url');\nurl.parse('/relative/path').pathname;\n",
    "const url = require('url');\nurl.parse('https://u:p@x/').auth;\n",
    "const url = require('url');\nurl.parse('https://x/y?z').path;\n",
    "const url = require('url');\nurl.parse('https://x/').search;\n",
    "const url = require('url');\nconst parsed = url.parse('https://x/');\n",
    "require('url').parse(`https://${host}/`).host;\n",
    "require('url').parse('https://x:443/').host;\n",
    "require('url').parse('https://x:00444/').href;\n",
    "require('url').parse('https://x/a/../b').pathname;\n",
    "require('url').parse('https://[::1]/').hostname;\n",
    "require('url').parse('https:///path').protocol;\n",
    "require('url').parse('https://x:99999/').hostname;\n",
    "require('url').parse?.('https://x/').host;\n",
    "import url from 'url';\nurl?.parse('https://x/').host;\n",
    "import * as URL from 'node:url';\nURL.parse('https://x/').host;\n",
    "import { parse as URL } from 'node:url';\nURL('https://x/').host;\n",
    "require('url').parse('https://x/').pathname = value;\n",
    "delete (require('url').parse('https://x/').host);\n",
    "function use(require) { return require('url').parse('https://x/').host; }\n",
    "let { parse } = require('url');\nparse = replacement;\nparse('https://x/').host;\n",
    "const url = require('url');\nurl.parse = replacement;\nurl.parse('https://x/').host;\n",
    "const url = require('url');\n(url).parse = replacement;\nurl.parse('https://x/').host;\n",
    "const first = require('url');\nconst second = require('node:url');\nfirst.parse = replacement;\nsecond.parse('https://x/').host;\n",
    "const url = require('url');\nurl['parse'] = replacement;\nrequire('node:url').parse('https://x/').host;\n",
    "const url = require('url');\n(require('node:url')).parse = replacement;\nurl.parse('https://x/').host;\n",
    `require('url').parse('https://${'a'.repeat(256)}/').host;\n`,
  ];
  for (const source of sources) {
    assert.equal(scan(source).findings.length, 1, source);
    assert.deepEqual(fixed(source), [undefined], source);
  }
});

test('normalization is allowed when it preserves the particular field being read', () => {
  const sources = [
    "require('url').parse('https://x:443/a/../b').hostname;\n",
    "require('url').parse('https://x/a/../b').host;\n",
    "require('url').parse('https://x:443/y').pathname;\n",
  ];
  for (const source of sources) assert.ok(fixed(source)[0]?.after.startsWith('new URL('), source);
});

test('a local parse function unrelated to url gets no fix', () => {
  const source =
    "require('url').parse('https://x/').host;\nfunction parse(s) { return s; }\nparse('https://x/').host;\n";
  assert.deepEqual(
    fixed(source).map((result) => result?.after),
    ["new URL('https://x/').host;\nfunction parse(s) { return s; }\nparse('https://x/').host;\n"],
  );
  const [finding] = scan("import url from 'url';\nurl.parse('https://x/');\n").findings;
  const local = "import url from 'url';\nfunction parse(s) { return s; }\nparse('https://x/').host;\n";
  assert.equal(fixedAt(local, { ...finding, line: 3, column: 1 }), undefined);
});

test('a parameter or local that shadows the imported name is not the deprecated API', () => {
  const urlShadowed =
    "import url from 'node:url';\nfunction a(url: { parse(input: string): number }) { return url.parse('x'); }\n";
  const existsShadowed =
    "import { exists } from 'node:fs';\nfunction b(exists: (path: string) => boolean) { return exists('p'); }\n";
  assert.deepEqual(scan(urlShadowed).findings, []);
  assert.deepEqual(scan(existsShadowed).findings, []);
  assert.deepEqual(fixed(urlShadowed), []);
});

test('an unshadowed import is still reported next to code that never names it', () => {
  assert.equal(scan("import url from 'node:url';\nurl.parse(input);\n").findings.length, 1);
  assert.deepEqual(scan("const text = 'nothing deprecated here';\n").findings, []);
});

test('only ordinary destructuring proves a removed Node member', () => {
  assert.deepEqual(
    scan(
      ["const { createCipher: cipher = localCipher } = require('node:crypto');", "cipher('algorithm', password);"].join(
        '\n',
      ),
    ).findings,
    [],
  );
  assertDeprecationLines(
    scan(["const { createCipher: cipher } = require('node:crypto');", "cipher('algorithm', password);"].join('\n'))
      .findings,
    [2],
  );
});

test('a named function expression can shadow the Node loader', () => {
  assert.deepEqual(
    scan("const load = function require(name) { return name === 'entry' ? require('node:domain') : {}; };").findings,
    [],
  );
  assertDeprecationLines(scan("require('node:domain');").findings, [1]);
});

test('shared builtin export writes also invalidate direct require calls', () => {
  for (const source of [
    "const fs = require('node:fs'); fs.rmdir = replacement; require('fs').rmdir(name, { recursive: true }, cb);",
    "const fs = require('node:fs'); fs.promises.rmdir = replacement; require('fs/promises').rmdir(name, { recursive: true });",
    "require('crypto').createCipher = replacement; require('node:crypto').createCipher('algorithm', password);",
  ])
    assert.deepEqual(scan(source).findings, [], source);
  assertDeprecationLines(
    scan(
      [
        "const fs = require('node:fs');",
        'fs.rmdir = replacement;',
        "require('node:fs/promises').rmdir(name, { recursive: true });",
        "require('crypto').createCipher('algorithm', password);",
      ].join('\n'),
    ).findings,
    [3, 4],
  );
});

test('captured removed functions retain their built-in module provenance', () => {
  const capture = "const { rmdir } = require('node:fs'); rmdir(name, { recursive: true }, callback);";
  assertDeprecationLines(scan(capture).findings, [1]);
  assert.deepEqual(scan("require('fs').rmdir = localRmdir;\n" + capture).findings, []);
  assertDeprecationLines(scan("require('node:crypto').createCipher = localCipher;\n" + capture).findings, [2]);
});

test('a named class expression can shadow a built-in module import', () => {
  const source = [
    "import fs from 'node:fs';",
    'const Local = class fs {',
    '  static rmdir(path, options, callback) { callback(); }',
    '  static run() { fs.rmdir(name, { recursive: true }, callback); }',
    '};',
  ].join('\n');
  assert.deepEqual(scan(source).findings, []);
  assertDeprecationLines(
    scan("import fs from 'node:fs'; fs.rmdir(name, { recursive: true }, callback);").findings,
    [1],
  );
});
