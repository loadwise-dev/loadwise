import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintWithoutTypes } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const ruleId = 'upload-client-filename';

const stubs = {
  'node_modules/busboy/index.d.ts': `declare namespace busboy {
  interface FileInfo { filename: string; encoding: string; mimeType: string }
  interface Busboy { on(event: string, listener: (...args: any[]) => void): this }
}
declare function busboy(config: { headers: unknown }): busboy.Busboy;
export = busboy;`,
  'node_modules/formidable/index.d.ts': `export interface Part { originalFilename: string | null }
export default function formidable(options?: unknown): unknown;`,
  'node_modules/@fastify/multipart/index.d.ts': `export interface MultipartFile { filename: string; fieldname: string; file: unknown }`,
  'node_modules/h3/index.d.ts': `export declare function readMultipartFormData(event: unknown): Promise<Array<{
  data: Uint8Array;
  name?: string;
  filename?: string;
  type?: string;
}>>;`,
  'node_modules/@types/express-fileupload/index.d.ts': `declare function fileUpload(options?: fileUpload.Options): unknown;
declare namespace fileUpload {
  interface UploadedFile { name: string; data: unknown; mv(path: string): Promise<void>; mv(path: string, callback: (err: any) => void): void }
  interface Options { limits?: { fileSize?: number }; useTempFiles?: boolean }
}
export = fileUpload;`,
};

const header = `import fs from 'node:fs';
import path from 'node:path';
declare const dir: string;
declare function randomUUID(): string;
`;

function findings(body: string, typed = true): Finding[] {
  const source = header + body;
  const all = typed ? lint(source, stubs) : lintWithoutTypes(source, stubs);
  return all.filter((finding: Finding) => finding.ruleId === ruleId);
}

const busboyListener = (save: string) => `import busboy from 'busboy';
export function upload(headers: unknown) {
  const bb = busboy({ headers });
  bb.on('file', (name, stream, info) => { ${save} });
  return bb;
}`;

test('express-fileupload files moved or written under the client name are reported', () => {
  const move = (target: string) => `import type { UploadedFile } from 'express-fileupload';
export async function save(file: UploadedFile) { await file.mv(${target}); }`;
  assert.equal(findings(move('path.join(dir, file.name)')).length, 1);
  assert.equal(findings(move('`${dir}/${file.name}`')).length, 1);
  assert.equal(findings(move('path.join(dir, randomUUID())')).length, 0);
  const write = `import type { UploadedFile } from 'express-fileupload';
export function save(file: UploadedFile) { fs.writeFileSync(path.join(dir, file.name), file.data as any); }`;
  assert.equal(findings(write).length, 1);
  const lookAlike = `export async function save(file: { name: string; mv(path: string): Promise<void> }) {
  await file.mv(path.join(dir, file.name));
}`;
  assert.equal(findings(lookAlike).length, 0, 'an upload object of unknown origin stays quiet');
});

test('h3 2.x multipart parts, typed as an anonymous object, are recognised', () => {
  const part = (target: string) => `import { readMultipartFormData } from 'h3';
type Part = Awaited<ReturnType<typeof readMultipartFormData>>[number];
export function store(part: Part) { fs.writeFileSync(path.join(dir, ${target}), part.data); }`;
  assert.equal(findings(part('part.filename!')).length, 1);
  assert.equal(findings(part('part.name!')).length, 0);
});

test('a write path-traversal clears by a containment check keeps the overwrite finding', () => {
  const contained = `import { readMultipartFormData } from 'h3';
export async function save(event: unknown) {
  for (const part of await readMultipartFormData(event)) {
    const target = path.resolve('/srv/uploads', part.filename!);
    if (!target.startsWith('/srv/uploads' + path.sep)) throw new Error('outside');
    fs.writeFileSync(target, part.data);
  }
}`;
  const rules = lint(header + contained, stubs).map((finding: Finding) => finding.ruleId);
  assert.ok(!rules.includes('path-traversal'));
  assert.ok(rules.includes(ruleId));
});

test('destructured typed parameters, let aliases and base names keep the client name', () => {
  const fastify = (pattern: string, target: string) => `import type { MultipartFile } from '@fastify/multipart';
export function save(${pattern}: MultipartFile) { return fs.createWriteStream(path.join(dir, ${target})); }`;
  assert.equal(findings(fastify('{ filename }', 'filename')).length, 1);
  assert.equal(findings(fastify('{ filename: original }', 'original')).length, 1);
  assert.equal(findings(fastify('{ fieldname }', 'fieldname')).length, 0);
  assert.equal(
    findings(busboyListener('let target = info.filename; fs.createWriteStream(path.join(dir, target));')).length,
    1,
  );
  assert.equal(
    findings(
      busboyListener(
        'let target = info.filename; target = randomUUID(); fs.createWriteStream(path.join(dir, target));',
      ),
    ).length,
    0,
    'a reassigned let no longer holds the client name',
  );
  assert.equal(
    findings(busboyListener('fs.createWriteStream(path.join(dir, path.basename(info.filename)));')).length,
    1,
    'basename strips directories, not the name the client chose',
  );
  const multer = `import { diskStorage } from 'multer';
export const storage = diskStorage({ filename: (req: any, file: any, cb: any) => cb(null, path.basename(file.originalname)) });`;
  assert.equal(findings(multer, false).length, 1);
});

test('client names followed by a constant suffix are reported', () => {
  assert.equal(findings(busboyListener('fs.createWriteStream(`${dir}/${info.filename}.txt`);')).length, 1);
  assert.equal(findings(busboyListener("fs.createWriteStream(path.join(dir, info.filename + '.txt'));")).length, 1);
  assert.equal(findings(busboyListener("fs.createWriteStream(dir + '/' + info.filename + '.txt');")).length, 1);
  const multer = `import { diskStorage } from 'multer';
export const storage = diskStorage({ filename: (req: any, file: any, cb: any) => cb(null, \`\${file.originalname}.bin\`) });`;
  assert.equal(findings(multer, false).length, 1);
  assert.equal(findings(busboyListener('fs.createWriteStream(`${dir}/${info.filename}/data.txt`);')).length, 0);
  assert.equal(findings(busboyListener('fs.createWriteStream(`${dir}/${info.filename}-${randomUUID()}`);')).length, 0);
});

test('busboy listeners and formidable rename callbacks passed by name are followed', () => {
  const declared = (listener: string, receiver = 'busboy({ headers })') => `import busboy from 'busboy';
${listener}
export function upload(headers: unknown) {
  const bb = ${receiver};
  bb.on('file', onFile);
  return bb;
}`;
  const save = 'fs.createWriteStream(path.join(dir, info.filename));';
  assert.equal(findings(declared(`function onFile(name: string, stream: any, info: any) { ${save} }`)).length, 1);
  assert.equal(findings(declared(`const onFile = (name: string, stream: any, info: any) => { ${save} };`)).length, 1);
  assert.equal(
    findings(declared(`function onFile(name: string, stream: any, info: any) { ${save} }`, 'emitter')).length,
    0,
    'a listener on another emitter stays quiet',
  );
  const rename = (declaration: string, option: string) =>
    `import formidable from 'formidable';\n${declaration}\nexport const form = formidable({ uploadDir: dir, ${option} });`;
  assert.equal(
    findings(
      rename(
        'function rename(name: string, ext: string, part: any) { return part.originalFilename; }',
        'filename: rename',
      ),
    ).length,
    1,
  );
  assert.equal(
    findings(rename('const filename = (name: string, ext: string) => `${name}${ext}`;', 'filename')).length,
    1,
  );
  assert.equal(
    findings(rename('const rename = (name: string, ext: string) => randomUUID() + ext;', 'filename: rename')).length,
    0,
  );
});

test('fs writes imported under another name are checked', () => {
  const aliased = (imports: string, call: string) => `${imports}
import busboy from 'busboy';
export function upload(headers: unknown) {
  busboy({ headers }).on('file', (name, stream, info) => { ${call}(path.join(dir, info.filename), ''); });
}`;
  assert.equal(findings(aliased("import { writeFileSync as save } from 'node:fs';", 'save')).length, 1);
  assert.equal(findings(aliased("const { writeFile: put } = require('fs/promises');", 'put')).length, 1);
  assert.equal(findings(aliased("import { readFileSync as save } from 'node:fs';", 'save')).length, 0);
});
