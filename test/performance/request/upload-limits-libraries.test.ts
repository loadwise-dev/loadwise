import assert from 'node:assert/strict';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { scanWithFixes, dedent } from '../site-fix-helpers.js';
import { fixOf } from '../../types/finding-fix.js';

const files = {
  'node_modules/busboy/index.d.ts': `declare function busboy(config: { headers: unknown; limits?: { fileSize?: number } }): unknown;
export = busboy;`,
  'node_modules/h3/index.d.ts': `export declare function readMultipartFormData(event: unknown): Promise<unknown[] | undefined>;
export declare function getRequestHeader(event: unknown, name: string): string | undefined;
export declare function assertBodySize(event: unknown, limit: number): void;`,
  'node_modules/@types/express-fileupload/index.d.ts': `declare function fileUpload(options?: fileUpload.Options): unknown;
declare namespace fileUpload {
  interface Options { limits?: { fileSize?: number }; useTempFiles?: boolean }
}
export = fileUpload;`,
};

function scan(context: TestContext, source: string) {
  return scanWithFixes(context, { ...files, 'src/app.ts': source }).findings.filter(
    (finding) => finding.ruleId === 'upload-without-size-limit',
  );
}

test('busboy without limits.fileSize is reported and gets the size-limit fix', (context) => {
  const findings = scan(
    context,
    `import busboy from 'busboy';
export const open = (headers: unknown) => busboy({ headers });
export const capped = (headers: unknown) => busboy({ headers, limits: { fileSize: 1024 } });
`,
  );
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /busboy accepts files of any size/);
  const [, call] = fixOf(findings[0]).changes;
  assert.match(dedent(call.after), /busboy\(\{ headers, limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}\)/);
});

test('h3 readMultipartFormData is reported unless the handler checks content-length', (context) => {
  const findings = scan(
    context,
    `import { readMultipartFormData } from 'h3';
export const open = (event: unknown) => readMultipartFormData(event);
export async function checked(event: { headers: { get(name: string): string | null } }) {
  if (Number(event.headers.get('content-length')) > 1024) throw new Error('too large');
  return readMultipartFormData(event);
}
`,
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 2);
  assert.match(findings[0].message, /h3 applies no size limit/);
});

test('a local readMultipartFormData or busboy is not reported', (context) => {
  const findings = scan(
    context,
    `declare function readMultipartFormData(event: unknown): Promise<unknown>;
declare function busboy(options: unknown): unknown;
export const read = (event: unknown) => readMultipartFormData(event);
export const parse = (headers: unknown) => busboy({ headers });
`,
  );
  assert.equal(findings.length, 0);
});

test('express-fileupload without limits.fileSize is reported and gets the size-limit fix', (context) => {
  const findings = scan(
    context,
    `import fileUpload from 'express-fileupload';
export const open = fileUpload();
export const temp = fileUpload({ useTempFiles: true });
export const capped = fileUpload({ limits: { fileSize: 1024 } });
`,
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [2, 3],
  );
  assert.match(findings[0].message, /express-fileupload accepts files of any size/);
  const [, call] = fixOf(findings[0]).changes;
  assert.match(dedent(call.after), /fileUpload\(\{ limits: \{ fileSize: MAX_UPLOAD_FILE_SIZE_BYTES \} \}\)/);
});

test('h3 readMultipartFormData counts only a content-length check that rejects before parsing', (context) => {
  const findings = scan(
    context,
    `import * as h3 from 'h3';
import { readMultipartFormData, getRequestHeader, assertBodySize } from 'h3';
const MAX = 1024;
export const namespaced = (event: unknown) => h3.readMultipartFormData(event);
export async function viaConst(event: unknown) {
  const size = Number(getRequestHeader(event, 'Content-Length'));
  if (size > MAX) throw new Error('too large');
  return readMultipartFormData(event);
}
export async function asserted(event: unknown) {
  assertBodySize(event, MAX);
  return h3.readMultipartFormData(event);
}
export async function warnsOnly(event: unknown) {
  if (Number(getRequestHeader(event, 'content-length')) > MAX) console.warn('large upload');
  return readMultipartFormData(event);
}
export async function checkedAfter(event: unknown) {
  const parts = await readMultipartFormData(event);
  if (Number(getRequestHeader(event, 'content-length')) > MAX) throw new Error('too large');
  return parts;
}
export async function mentionsOnly(event: unknown) {
  // content-length is checked by the proxy
  return readMultipartFormData(event);
}
`,
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 16, 19, 25],
  );
});

test('h3 multipart guards recognize const chains and reject only the oversized branch', (context) => {
  const findings = scan(
    context,
    `import { readMultipartFormData, getRequestHeader } from 'h3';
const MAX = 1024;
export async function aliases(event: unknown) {
  const declaredSize = getRequestHeader(event, 'content-length');
  const size = Number(declaredSize);
  if (size > MAX) throw new Error('too large');
  return readMultipartFormData(event);
}
export async function safeElse(event: unknown) {
  if (MAX < Number(getRequestHeader(event, 'content-length'))) {
    return [];
  } else {
    return readMultipartFormData(event);
  }
}
export async function wrongDirection(event: unknown) {
  if (Number(getRequestHeader(event, 'content-length')) < MAX) {
    return [];
  } else {
    return readMultipartFormData(event);
  }
}
export async function checkedOtherBranch(event: unknown, preview: boolean) {
  if (preview) {
    if (Number(getRequestHeader(event, 'content-length')) > MAX) return [];
  }
  return readMultipartFormData(event);
}
`,
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [20, 27],
  );
});
