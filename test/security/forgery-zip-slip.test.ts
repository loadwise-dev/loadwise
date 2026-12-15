import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintWithoutTypes } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'zip-slip-extraction';

function findings(lines: string[]) {
  return lintWithoutTypes(lines.join('\n')).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

test('entry names of adm-zip, yauzl and unzipper written without a check are reported', () => {
  const admZip = findings([
    "import AdmZip from 'adm-zip';",
    "import fs from 'fs';",
    "import path from 'path';",
    'export function unpack(archive: string, destination: string) {',
    '  for (const entry of new AdmZip(archive).getEntries())',
    '    fs.writeFileSync(path.join(destination, entry.entryName), entry.getData());',
    '}',
  ]);
  assert.equal(admZip.length, 1);
  assert.match(admZip[0].message, /containment check/);
  const yauzl = findings([
    "import * as yauzl from 'yauzl';",
    "import { createWriteStream } from 'fs';",
    'declare const zipfile: yauzl.ZipFile;',
    'export function unpack(destination: string) {',
    "  zipfile.on('entry', (entry: any) => {",
    '    const target = `${destination}/${entry.fileName}`;',
    '    zipfile.openReadStream(entry, (error: unknown, stream: any) => stream.pipe(createWriteStream(target)));',
    '  });',
    '}',
  ]);
  assert.equal(yauzl.length, 1);
  const unzipper = findings([
    "const unzipper = require('unzipper');",
    "const fs = require('fs');",
    'declare const input: any;',
    "input.pipe(unzipper.Parse()).on('entry', (entry: any) => entry.pipe(fs.createWriteStream('/out/' + entry.path)));",
  ]);
  assert.equal(unzipper.length, 1);
});

test('a containment check, basename, directory checks and non-archive files behave as expected', () => {
  const header = ["import AdmZip from 'adm-zip';", "import fs from 'fs';", "import path from 'path';"];
  const contained = findings([
    ...header,
    'export function unpack(archive: string, destination: string) {',
    '  for (const entry of new AdmZip(archive).getEntries()) {',
    '    const target = path.resolve(destination, entry.entryName);',
    '    if (!target.startsWith(destination + path.sep)) continue;',
    '    fs.writeFileSync(target, entry.getData());',
    '  }',
    '}',
  ]);
  assert.equal(contained.length, 0);
  const flattened = findings([
    ...header,
    'export function unpack(archive: string, destination: string) {',
    '  for (const entry of new AdmZip(archive).getEntries())',
    '    fs.writeFileSync(path.join(destination, path.basename(entry.entryName)), entry.getData());',
    '}',
  ]);
  assert.equal(flattened.length, 0);
  const directoryCheckOnly = findings([
    "import * as yauzl from 'yauzl';",
    "import fs from 'fs';",
    'declare const zipfile: yauzl.ZipFile;',
    "zipfile.on('entry', (entry: any) => {",
    "  if (entry.fileName.endsWith('/')) fs.mkdirSync('/out/' + entry.fileName);",
    '});',
  ]);
  assert.equal(directoryCheckOnly.length, 1);
  const notArchive = findings([
    "import fs from 'fs';",
    'declare const items: { name: string }[];',
    "for (const item of items) fs.writeFileSync('/out/' + item.name, '');",
  ]);
  assert.equal(notArchive.length, 0);
  const extractAll = findings([...header, "new AdmZip('a.zip').extractAllTo('/out', true);"]);
  assert.equal(extractAll.length, 0);
});

test('archive entries reach a local write helper without classifying an unrelated collection', () => {
  const header = [
    "import Archive from 'adm-zip';",
    "import { writeFileSync } from 'node:fs';",
    "import { join as combine } from 'node:path';",
    'declare const input: string, destination: string;',
    'function save(name: string) { writeFileSync(combine(destination, name), "sample"); }',
  ];
  const fromArchive = findings([
    ...header,
    'const entries = new Archive(input).getEntries();',
    'for (const { entryName } of entries) save(entryName);',
  ]);
  assert.equal(fromArchive.length, 1);
  assert.ok(fromArchive[0].trace && fromArchive[0].trace.length > 1);
  const unrelated = findings([
    ...header,
    'declare const library: { getEntries(): { name: string }[] };',
    'for (const entry of library.getEntries()) writeFileSync(combine(destination, entry.name), "sample");',
  ]);
  assert.equal(unrelated.length, 0);
});

test('JSZip filename callbacks and tar entry headers feed the same archive trace', () => {
  const jszip = findings([
    "import JSZip from 'jszip';",
    "import { writeFileSync } from 'node:fs';",
    "import { join } from 'node:path';",
    'declare const destination: string;',
    'new JSZip().forEach((name: string) => writeFileSync(join(destination, name), "sample"));',
  ]);
  assert.equal(jszip.length, 1);
  const tar = findings([
    "import { extract } from 'tar-stream';",
    "import { writeFileSync } from 'node:fs';",
    "import { join } from 'node:path';",
    'declare const destination: string;',
    "extract().on('entry', ({ name }: { name: string }) => writeFileSync(join(destination, name), 'sample'));",
  ]);
  assert.equal(tar.length, 1);
});

test('node-tar extraction with preservePaths is reported, a fixed archive path only in context', () => {
  const reported = findings([
    "import * as tar from 'tar';",
    "import tarDefault from 'tar';",
    "import { x } from 'tar';",
    'declare const upload: string, destination: string, input: NodeJS.ReadableStream;',
    'tar.x({ file: upload, cwd: destination, preservePaths: true });',
    "tarDefault.extract({ f: upload, C: destination, P: true }, ['data']);",
    'input.pipe(x({ cwd: destination, preservePaths: true }));',
    'new tar.Unpack({ cwd: destination, preservePaths: true });',
    "tar.x({ file: upload, ['preservePaths']: true });",
  ]);
  assert.deepEqual(
    reported.map((finding) => [finding.line, Boolean(finding.contextualReason)]),
    [
      [5, false],
      [6, false],
      [7, false],
      [8, false],
      [9, false],
    ],
  );
  assert.match(reported[0].message, /preservePaths: true/);
  const literalArchive = findings([
    "import * as tar from 'tar';",
    "tar.x({ file: 'vendor/assets.tgz', cwd: 'public', preservePaths: true });",
  ]);
  assert.equal(literalArchive.length, 1);
  assert.match(literalArchive[0].contextualReason ?? '', /fixed path/);
  const silent = findings([
    "import * as tar from 'tar';",
    'declare const upload: string, destination: string, options: object;',
    'declare const other: { x(options: object): void };',
    'tar.x({ file: upload, cwd: destination });',
    'tar.x({ file: upload, cwd: destination, preservePaths: false });',
    'tar.x({ ...options, file: upload });',
    'tar.c({ file: upload, preservePaths: true }, ["dist"]);',
    'other.x({ file: upload, preservePaths: true });',
    'new tar.Unpack({ cwd: destination, P: true });',
    'tar.x({ file: upload, preservePaths: true, preservePaths: false });',
    'tar.x({ file: upload, preservePaths: true, ...options });',
  ]);
  assert.equal(silent.length, 0);
});

test('node-tar with both `P` and `preservePaths` is reported only when tar 7 and tar 8.1 both keep paths', () => {
  const reported = findings([
    "import * as tar from 'tar';",
    'declare const upload: string, options: object, key: string;',
    'tar.x({ file: upload, P: true, preservePaths: true });',
    'tar.x({ file: upload, P: false, preservePaths: true });',
    'tar.x({ file: upload, preservePaths: false, P: true });',
    'tar.x({ file: upload, preservePaths: true, P: false });',
    'tar.x({ file: upload, P: true, preservePaths: false });',
    'tar.x({ ...options, P: false, preservePaths: true });',
    'tar.x({ file: upload, preservePaths: true, [key]: false });',
    'tar.x({ file: upload, P: true, [key]: false });',
    'tar.x({ [key]: false, P: true, ["preservePaths"]: true });',
  ]);
  assert.deepEqual(
    reported.map((finding) => finding.line),
    [3, 4, 11],
  );
});
test('archive write sinks distinguish read-only opens and destination positions', () => {
  const scan = (operation: string) =>
    findings([
      "import AdmZip from 'adm-zip';",
      "import fs from 'fs';",
      'export function unpack(archive:string) {',
      'for(const entry of new AdmZip(archive).getEntries())',
      operation,
      '}',
    ]).length;
  for (const method of ['copyFileSync', 'renameSync', 'symlinkSync', 'linkSync']) {
    assert.equal(scan('fs.' + method + '("fixed",entry.entryName);'), 1);
    assert.equal(scan('fs.' + method + '(entry.entryName,"fixed");'), 0);
  }
  assert.equal(scan('fs.openSync(entry.entryName,"w");'), 1);
  assert.equal(scan('fs.openSync(entry.entryName,"r");'), 0);
});
