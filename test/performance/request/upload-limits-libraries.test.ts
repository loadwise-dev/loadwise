import assert from 'node:assert/strict';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { scanWithFixes, dedent } from '../site-fix-helpers.js';
import { fixOf } from '../../types/finding-fix.js';

const files = {
  'node_modules/busboy/index.d.ts': `declare function busboy(config: { headers: unknown; limits?: { fileSize?: number } }): unknown;
export = busboy;`,
  'node_modules/h3/index.d.ts': `export declare function readMultipartFormData(event: unknown): Promise<unknown[] | undefined>;`,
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
