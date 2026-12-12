import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import * as ts from 'typescript';
import type { TestContext } from 'node:test';
import { applyFixes } from '../../../lib/performance/cli/fix-cli.js';
import { scanWithFixes, dedent } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { noteOf, fileOf, fixOf } from '../../types/finding-fix.js';

// The fix adds the size constant after the imports and then edits the call, as two hunks.
function callChange(finding: Finding) {
  assert.equal(fixOf(finding).changes.length, 2);
  const [declaration, call] = fixOf(finding).changes;
  assert.ok(declaration.after.includes('const MAX_UPLOAD_FILE_SIZE_BYTES = 10 * 1024 * 1024;'));
  return { before: dedent(call.before), after: dedent(call.after) };
}

const files = {
  'node_modules/@nestjs/platform-express/index.d.ts': `
    export declare function FileInterceptor(field: string, options?: any): any;
    export declare function FilesInterceptor(field: string, max?: number, options?: any): any;
    export declare function AnyFilesInterceptor(options?: any): any;
  `,
  'node_modules/multer/index.d.ts': `declare function multer(options?: any): any;\nexport default multer;`,
  'node_modules/other/index.d.ts': `export declare function FileInterceptor(field: string): any;`,
};

function scan(context: TestContext, source: string) {
  return scanWithFixes(context, { ...files, 'src/app.ts': source }).findings.filter(
    (finding) => finding.ruleId === 'upload-without-size-limit',
  );
}

test('previews the upload size policy and leaves the endpoint unchanged under --fix --yes', async (context) => {
  const source = `import { FileInterceptor } from '@nestjs/platform-express';\nexport const a = FileInterceptor('file');\n`;
  const findings = scan(context, source);
  assert.equal(findings.length, 1);
  assert.equal(
    callChange(findings[0]).after,
    `export const a = FileInterceptor('file', { limits: { fileSize: MAX_UPLOAD_FILE_SIZE_BYTES } });`,
  );
  assert.equal(fixOf(findings[0]).requiresReview, true);
  assert.equal(fixOf(findings[0]).requiresExplicitSelection, true);
  assert.match(noteOf(findings[0]), /starting value.*real upload/);
  await applyFixes(findings, { all: true });
  assert.equal(fs.readFileSync(fileOf(findings[0]), 'utf8'), source);
});

test('adds limits to a literal without them, and fileSize to limits without it', (context) => {
  const findings = scan(
    context,
    `import { FileInterceptor, FilesInterceptor } from '@nestjs/platform-express';
export const a = FileInterceptor('file', { dest: 'x' });
export const b = FilesInterceptor('files', 3, { limits: { files: 3 } });
`,
  );
  assert.equal(findings.length, 2);
  assert.ok(findings.every((finding) => fixOf(finding).requiresReview));
  assert.match(callChange(findings[0]).after, /\{ dest: 'x', limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}/);
  assert.match(callChange(findings[1]).after, /\{ limits: \{ files: 3, fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}/);
});

test('adds the property on its own line in a multi-line literal', (context) => {
  const findings = scan(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
export const a = FileInterceptor('file', {
  dest: 'x',
});
`,
  );
  assert.match(callChange(findings[0]).after, /dest: 'x',\nlimits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \},/);
});

test('reports multer() without limits', (context) => {
  const findings = scan(context, `import multer from 'multer';\nexport const upload = multer();\n`);
  assert.equal(findings.length, 1);
});

test('skips fileSize, spreads, non-literal options and unrelated packages', (context) => {
  const findings = scan(
    context,
    `import { FileInterceptor, AnyFilesInterceptor } from '@nestjs/platform-express';
import { FileInterceptor as Other } from 'other';
const shared = {};
export const a = FileInterceptor('file', { limits: { fileSize: 5 } });
export const b = FileInterceptor('file', { ...shared });
export const c = FileInterceptor('file', shared);
export const d = Other('file');
export const e = AnyFilesInterceptor({ limits: shared });
`,
  );
  assert.equal(findings.length, 0);
});

// Every line marked `// reported`, and only those, has a finding.
function assertMarkedLines(
  context: TestContext,
  source: string,
  { file = 'src/app.ts', overrides = {} }: { file?: string; overrides?: Record<string, string> } = {},
) {
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// reported') ? [index + 1] : []));
  const findings = scanWithFixes(context, { ...files, ...overrides, [file]: source }).findings.filter(
    (finding) => finding.ruleId === 'upload-without-size-limit',
  );
  assert.deepEqual(
    findings.map((finding) => finding.line).sort((a = 0, b = 0) => a - b),
    expected,
  );
}

test('reads quoted keys, shorthand limits and a typed multer member like before', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
declare const lib: { multer: typeof import('multer').default };
const limits = { fileSize: 5 };
export const a = FileInterceptor('file', { 'limits': { 'fileSize': 5 } });
export const b = FileInterceptor('file', { 'limits': { files: 3 } }); // reported
export const c = FileInterceptor('file', { limits });
export const d = lib.multer(); // reported
export const e = lib.multer({ limits: { fileSize: 5 } });
`,
  );
});

test('resolves aliased Nest imports and namespace members', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor as Upload, FilesInterceptor as multer } from '@nestjs/platform-express';
import * as nest from '@nestjs/platform-express';
export const a = Upload('file'); // reported
export const b = Upload('file', { limits: { fileSize: 5 } });
export const c = multer('files', 2); // reported
export const d = multer('files', 2, { limits: { fileSize: 5 } });
export const e = nest.FileInterceptor('file'); // reported
export const f = nest['FilesInterceptor']('files', 2); // reported
export const g = nest.AnyFilesInterceptor({ limits: { fileSize: 5 } });
`,
  );
});

test('resolves a parenthesized callee', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
export const a = (FileInterceptor)('file'); // reported
export const b = (FileInterceptor)('file', { limits: { fileSize: 5 } });
`,
  );
});

test('resolves multer and Nest helpers bound by CommonJS require in a script', (context) => {
  assertMarkedLines(
    context,
    `const upload = require('multer');
const { FileInterceptor: Intercept } = require('@nestjs/platform-express');
exports.a = upload(); // reported
exports.b = upload({ limits: { fileSize: 5 } });
exports.c = Intercept('file'); // reported
exports.d = Intercept('file', { limits: { fileSize: 5 } });
`,
    {
      file: 'src/app.cjs',
      overrides: { 'node_modules/multer/index.d.ts': `declare function multer(options?: any): any;\nexport = multer;` },
    },
  );
});

test('reads static computed keys and stays quiet behind dynamic ones', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
declare const key: string;
export const a = FileInterceptor('file', { ['limits']: { files: 3 } }); // reported
export const b = FileInterceptor('file', { ['limits']: { [\`fileSize\`]: 5 } });
export const c = FileInterceptor('file', { limits: { files: 3 }, [key]: 1 });
export const d = FileInterceptor('file', { limits: { files: 3, [key]: 1 } });
`,
  );
});

test('treats an unset limits or fileSize value as missing, and 0 as a limit', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
export const a = FileInterceptor('file', { limits: { fileSize: undefined } }); // reported
export const b = FileInterceptor('file', { limits: { fileSize: null } }); // reported
export const c = FileInterceptor('file', { limits: { fileSize: void 0 } }); // reported
export const d = FileInterceptor('file', { limits: undefined }); // reported
export const e = FileInterceptor('file', { limits: null }); // reported
export const f = FileInterceptor('file', { limits: { fileSize: 0 } });
export const negativeZero = FileInterceptor('file', { limits: { fileSize: -0 } });
export const positiveZero = FileInterceptor('file', { limits: { fileSize: +0 } });
export function g() {
  const undefined = 5;
  return FileInterceptor('file', { limits: { fileSize: undefined } });
}
`,
  );
});

test('lets the last write of limits and fileSize decide', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor } from '@nestjs/platform-express';
declare const shared: object;
export const a = FileInterceptor('file', { limits: { fileSize: 5 }, ...{ limits: { files: 1 } } }); // reported
export const b = FileInterceptor('file', { limits: { fileSize: 5, ...{ fileSize: undefined } } }); // reported
export const c = FileInterceptor('file', { ...shared, limits: { files: 3 } }); // reported
export const d = FileInterceptor('file', { ...{ limits: {} }, limits: { fileSize: 5 } });
export const e = FileInterceptor('file', { ...shared, limits: { fileSize: 5 } });
export const f = FileInterceptor('file', { limits: { files: 1 }, ...shared });
export const g = FileInterceptor('file', { limits: { fileSize: undefined, ...shared } });
`,
  );
});

test('stays quiet on inherited limits and fileSize', (context) => {
  assertMarkedLines(
    context,
    `import multer from 'multer';
const inheritedLimit = { fileSize: 5 };
const inheritedOptions = { limits: inheritedLimit };
export const outerInherited = multer({ __proto__: inheritedOptions, ...{} });
export const innerInherited = multer({ limits: { __proto__: inheritedLimit, ...{} } });
export const ownLimit = multer({ __proto__: inheritedOptions, limits: { fileSize: 5 } });
export const ownUnset = multer({ __proto__: inheritedOptions, limits: undefined }); // reported
export const nullPrototype = multer({ __proto__: null, ...{} }); // reported
export const computedPrototypeKey = multer({ ['__proto__']: inheritedOptions }); // reported
export const unspreadPrototype = multer({ ...{ __proto__: inheritedOptions } }); // reported
`,
  );
});

test('keeps accessor-backed spread values unknown', (context) => {
  assertMarkedLines(
    context,
    `import multer from 'multer';
export const directGetter = multer({ get limits() { return { fileSize: 5 }; } });
export const nestedGetter = multer({ limits: { get fileSize() { return 5; } } });
export const spreadGetter = multer({ limits: { ...{
  get files() { this.fileSize = 5; return 1; },
  fileSize: undefined,
} } });
export const nestedSpreadGetter = multer({ ...{
  ...{ get storage() { this.limits = { fileSize: 5 }; return undefined; }, limits: undefined },
} });
export const unrelatedGetter = multer({ get storage() { return undefined; } }); // reported
export const rootGetter = multer({ get storage() { this.limits = { fileSize: 5 }; return undefined; } });
export const rootUnsetGetter = multer({
  get storage() { this.limits = { fileSize: 5 }; return undefined; },
  limits: undefined,
});
export const rootLimitsGetter = multer({ limits: { get files() { this.fileSize = 5; return 1; } } });
export const superGetter = multer({ get storage() { super.limits = { fileSize: 5 }; return undefined; } });
`,
  );
});

test('checks namespace helpers and skips ordinary object member names and spread positions', (context) => {
  assertMarkedLines(
    context,
    `import { FileInterceptor, FileInterceptor as Upload } from '@nestjs/platform-express';
import * as nest from '@nestjs/platform-express';
const helpers = { FilesInterceptor: FileInterceptor };
export const renamed = helpers.FilesInterceptor('file', { limits: { fileSize: 5 } });
export const spreadAlias = Upload(...['file', { limits: { fileSize: 5 } }] as const);
export const spreadDirect = FileInterceptor(...['file', { limits: { fileSize: 5 } }] as const);
export const namespace = nest['FileInterceptor']('file'); // reported
export const ordinary = Upload('file'); // reported
`,
  );
});

test('previews effective limits without losing other upload settings', (context) => {
  const findings = scan(
    context,
    `import { FileInterceptor, FileInterceptor as Upload } from '@nestjs/platform-express';
export const unset = FileInterceptor('file', { limits: { fileSize: undefined } });
export const laterSpread = FileInterceptor('file', { limits: { fileSize: 5 }, ...{ limits: { files: 1 } } });
export const computed = FileInterceptor('file', { ['limits']: { files: 3 } });
export const alias = Upload('file');
export const unsetLimits = FileInterceptor('file', { limits: void 0 });
export const unsetSizeNull = FileInterceptor('file', { limits: { fileSize: null } });
export const unsetSizeVoid = FileInterceptor('file', { limits: { fileSize: void 0 } });
declare function recordAttempt(): void;
export const effectfulLimit = FileInterceptor('file', { limits: void recordAttempt() });
`,
  );
  assert.equal(findings.length, 8);
  assert.match(callChange(findings[0]).after, /limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \}/);
  assert.match(
    callChange(findings[1]).after,
    /\.\.\.\{ limits: \{ files: 1, fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}/,
  );
  assert.match(callChange(findings[2]).after, /\['limits'\]: \{ files: 3, fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \}/);
  assert.match(
    callChange(findings[3]).after,
    /Upload\('file', \{ limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}\)/,
  );
  assert.match(callChange(findings[4]).after, /limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \}/);
  assert.match(callChange(findings[5]).after, /limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \}/);
  assert.match(callChange(findings[6]).after, /limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \}/);
  assert.equal(findings[7].fix, undefined);
});

test('places the review constant after executable file headers and before the first upload call', (context) => {
  const commonJsFiles = {
    ...files,
    'node_modules/multer/index.d.ts': 'declare function upload(options?: any): any; export = upload;',
  };
  const commands = "const upload = require('multer');\nexports.upload = upload();\n";
  for (const header of ['#!/usr/bin/env node\n', "'use strict';\n", "#!/usr/bin/env node\n'use strict';\n"]) {
    const [commonJs] = scanWithFixes(context, {
      ...commonJsFiles,
      'src/app.cjs': header + commands,
    }).findings.filter((finding) => finding.ruleId === 'upload-without-size-limit');
    const [declaration] = fixOf(commonJs).changes;
    if (header.startsWith('#!')) assert.ok(declaration.line > 1);
    if (header.includes('use strict')) {
      assert.match(declaration.after, /'use strict';\s+const MAX_UPLOAD_FILE_SIZE_BYTES/);
    } else {
      assert.match(declaration.after, /^const MAX_UPLOAD_FILE_SIZE_BYTES/);
    }
  }

  const [lateImport] = scan(
    context,
    `import multer from 'multer';
export const upload = multer();
import './later.js';
`,
  );
  const [earlyDeclaration] = fixOf(lateImport).changes;
  assert.equal(earlyDeclaration.line, 1);
  assert.match(earlyDeclaration.after, /import multer from 'multer';\s+const MAX_UPLOAD_FILE_SIZE_BYTES/);
});

test('preserves TypeScript file references and leading declaration comments', (context) => {
  const reference = '/// <reference path="./shared.d.ts" />\n';
  const withoutLeadingImport =
    reference + "const label = 'uploads';\nimport multer from 'multer';\nexport const upload = multer();\n";
  const [uncertain] = scan(context, withoutLeadingImport);
  assert.equal(uncertain.fix, undefined);

  const withLeadingImport = reference + "import multer from 'multer';\nexport const upload = multer();\n";
  const [finding] = scan(context, withLeadingImport);
  const [declaration] = fixOf(finding).changes;
  const before = ts.createSourceFile('app.ts', withLeadingImport, ts.ScriptTarget.Latest);
  const after = ts.createSourceFile(
    'app.ts',
    withLeadingImport.replace(declaration.before, declaration.after),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(
    before.referencedFiles.map(({ fileName }) => fileName),
    ['./shared.d.ts'],
  );
  assert.deepEqual(after.referencedFiles, before.referencedFiles);

  const commonJsFiles = {
    ...files,
    'node_modules/multer/index.d.ts': 'declare function upload(options?: any): any; export = upload;',
  };
  for (const comment of ['// @ts-nocheck', '/** @type {typeof import("multer")} */']) {
    const [upload] = scanWithFixes(context, {
      ...commonJsFiles,
      'src/app.cjs': comment + "\nconst upload = require('multer');\nexports.upload = upload();\n",
    }).findings.filter((candidate) => candidate.ruleId === 'upload-without-size-limit');
    assert.equal(upload.fix, undefined);
  }
});

test('uploadLimitFix uses configured maxBytes from ruleOptions including per-file overrides', async () => {
  const { loadSettings } = await import('../../../lib/shared/config.js');
  const { withProgram } = await import('../helpers.js');
  const { analyzeFile } = await import('../../../lib/performance/analyze.js');
  const { attachSiteFixes } = await import('../../../lib/performance/site-fix.js');
  const { findSourceFile } = await import('../../types/source-files.js');
  const fs = await import('node:fs');
  const os = await import('node:os');
  const path = await import('node:path');

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-upload-limit-'));
  try {
    fs.writeFileSync(
      path.join(dir, 'loadwise.config.json'),
      JSON.stringify({
        rules: { 'upload-without-size-limit': { level: 'error', options: { maxBytes: 2048 } } },
        overrides: [
          {
            files: ['src/avatar.ts'],
            rules: { 'upload-without-size-limit': { level: 'error', options: { maxBytes: 1048576 } } },
          },
        ],
      }),
    );
    const settings = loadSettings({ directory: dir });
    const srcDir = path.join(dir, 'src');
    fs.mkdirSync(srcDir, { recursive: true });
    const avatarFile = path.join(srcDir, 'avatar.ts');
    const code = "import multer from 'multer';\nexport const upload = multer();\n";
    fs.writeFileSync(avatarFile, code);
    const findings = withProgram('export {};', { ...files, 'src/avatar.ts': code }, (program) => {
      const sf = findSourceFile(program, (f) => f.fileName.endsWith('src/avatar.ts'));
      return analyzeFile(program, sf, {
        ruleOptions: settings.ruleOptions,
        projectDirectory: path.dirname(sf.fileName).replace(/[/\\]src$/, ''),
      }).filter((f) => f.ruleId === 'upload-without-size-limit');
    });
    assert.equal(findings.length, 1);
    assert.equal(findings[0].uploadMaxBytes, 1048576);
    findings[0].file = avatarFile;
    attachSiteFixes(findings);
    const fixText = findings[0].fix?.changes.map((c) => c.after).join('\n') ?? '';
    assert.match(fixText, /MAX_UPLOAD_FILE_SIZE_BYTES = 1048576;/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
