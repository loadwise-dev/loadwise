import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintWithoutTypes } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const ruleId = 'upload-client-filename';

const stubs = {
  'node_modules/busboy/index.d.ts': `declare namespace busboy {
  interface FileInfo { filename: string; encoding: string; mimeType: string }
  interface Busboy { on(event: 'file', listener: (name: string, stream: any, info: FileInfo) => void): this }
}
declare function busboy(config: { headers: unknown; limits?: { fileSize?: number } }): busboy.Busboy;
export = busboy;`,
  'node_modules/formidable/index.d.ts': `export interface File { filepath: string; originalFilename: string | null; newFilename: string }
export interface Part { originalFilename: string | null }
export default function formidable(options?: unknown): unknown;`,
  'node_modules/@fastify/multipart/index.d.ts': `export interface MultipartFile { filename: string; file: unknown; toBuffer(): Promise<unknown> }`,
  'node_modules/h3/index.d.ts': `export interface MultiPartData { data: unknown; name?: string; filename?: string }
export declare function readMultipartFormData(event: unknown): Promise<MultiPartData[] | undefined>;`,
  'node_modules/@adonisjs/bodyparser/index.d.ts': `export declare class MultipartFile {
  clientName: string;
  extname?: string;
  move(location: string, options?: { name?: string; overwrite?: boolean }): Promise<void>;
}`,
  'node_modules/@types/node/index.d.ts': 'declare class File { name: string; arrayBuffer(): Promise<ArrayBuffer> }',
};

// The Web `File` stub is global, so the fixture loads it as a project with @types/node would.
const header = `/// <reference types="node" />
import fs from 'node:fs';
import path from 'node:path';
declare const dir: string;
declare function randomUUID(): string;
`;

function findings(body: string, typed = true): Finding[] {
  const source = header + body;
  const all = typed ? lint(source, stubs) : lintWithoutTypes(source, stubs);
  return all.filter((finding: Finding) => finding.ruleId === ruleId);
}

test('busboy file listeners that write under the client file name are reported', () => {
  const listener = (save: string) => `import busboy from 'busboy';
export function upload(headers: unknown) {
  const bb = busboy({ headers });
  bb.on('file', (name, stream, info) => { ${save} });
  return bb;
}`;
  assert.equal(findings(listener('stream.pipe(fs.createWriteStream(path.join(dir, info.filename)));')).length, 1);
  assert.equal(findings(listener('const { filename } = info; fs.createWriteStream(`${dir}/${filename}`);')).length, 1);
  assert.equal(
    findings(listener('fs.createWriteStream(path.join(dir, info.filename));'), false).length,
    1,
    'the listener shape is enough without types',
  );
  const legacy = `import Busboy from 'busboy';
const bb = new Busboy({ headers: {} });
bb.on('file', (field: string, stream: any, filename: string) => fs.createWriteStream(path.join(dir, filename)));`;
  assert.equal(findings(legacy, false).length, 1, 'busboy 0.x passes the name itself');
  assert.equal(findings(listener('fs.createWriteStream(path.join(dir, randomUUID()));')).length, 0);
  assert.equal(findings(listener('fs.createWriteStream(`${dir}/${Date.now()}-${info.filename}`);')).length, 0);
});

test('formidable rename options and moves that keep the client file name are reported', () => {
  const rename = (callback: string) =>
    `import formidable from 'formidable';\nexport const form = formidable({ uploadDir: dir, filename: ${callback} });`;
  assert.equal(findings(rename('(name: string, ext: string, part: any) => part.originalFilename')).length, 1);
  assert.equal(findings(rename('(name: string, ext: string) => `${name}${ext}`')).length, 1);
  assert.equal(findings(rename('(name: string, ext: string) => randomUUID() + ext')).length, 0);
  const moved = (target: string) => `import type { File } from 'formidable';
export function keep(file: File) { fs.renameSync(file.filepath, path.join(dir, ${target})); }`;
  assert.equal(findings(moved('file.originalFilename!')).length, 1);
  assert.equal(findings(moved('file.newFilename')).length, 0);
  assert.equal(findings(moved('file.originalFilename!'), false).length, 0, 'untyped files stay quiet');
});

test('@fastify/multipart, h3 and Web File names written to disk are reported', () => {
  const fastify = (target: string) => `import type { MultipartFile } from '@fastify/multipart';
export function save(data: MultipartFile) { return fs.createWriteStream(${target}); }`;
  assert.equal(findings(fastify('`./uploads/${data.filename}`')).length, 1);
  assert.equal(findings(fastify('`./uploads/${randomUUID()}`')).length, 0);
  const h3 = (target: string) => `import type { MultiPartData } from 'h3';
export function store(part: MultiPartData) { fs.writeFileSync(path.join(dir, ${target}), part.data as any); }`;
  assert.equal(findings(h3('part.filename!')).length, 1);
  assert.equal(findings(h3('part.name!')).length, 0);
  const traced = `import { readMultipartFormData } from 'h3';
export async function save(event: unknown) {
  for (const part of (await readMultipartFormData(event)) ?? []) fs.writeFileSync(path.join(dir, part.filename!), part.data as any);
}`;
  const tracedRules = lint(header + traced, stubs).map((finding: Finding) => finding.ruleId);
  assert.ok(tracedRules.includes('path-traversal'));
  assert.ok(!tracedRules.includes(ruleId), 'a write path-traversal already reports gets no second finding');
  const web = (target: string) => `export async function save(form: { get(key: string): unknown }) {
  const file = form.get('file') as File;
  fs.writeFileSync(path.join(dir, ${target}), Buffer.from(await file.arrayBuffer()) as any);
}
declare const Buffer: { from(value: ArrayBuffer): unknown };`;
  assert.equal(findings(web('file.name')).length, 1);
  assert.equal(findings(web("String(form.get('title'))")).length, 0);
});

test('Adonis moves named after the client file name are reported', () => {
  const move = (options: string) => `import type { MultipartFile } from '@adonisjs/bodyparser';
export async function save(file: MultipartFile) { await file.move(dir${options}); }`;
  assert.equal(findings(move(', { name: file.clientName }')).length, 1);
  assert.equal(findings(move(', { name: `${randomUUID()}.${file.extname}` }')).length, 0);
  assert.equal(findings(move('')).length, 0, 'Adonis generates a name when none is given');
});
