import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const prelude = `import { writeFile } from 'node:fs/promises';
declare const Buffer: { from(value: unknown): Uint8Array };
`;

function payloadLines(source: string) {
  return lint(prelude + source, {})
    .filter((finding: Finding) => finding.ruleId === 'whole-payload-in-memory')
    .map(({ line }) => (line ?? 0) - 2);
}

test('reports an axios arraybuffer download that is only written out', () => {
  const source = `import axios from 'axios';
export async function save(url: string, path: string) {
  const response = await axios.get(url, { responseType: 'arraybuffer' });
  await writeFile(path, response.data);
}
export async function saveData(url: string, path: string) {
  const { data } = await axios({ url, responseType: 'arraybuffer' });
  await writeFile(path, Buffer.from(data));
}`;
  assert.deepEqual(payloadLines(source), [3, 7]);
});

test('stays quiet when the axios body is used for more than a write or is streamed', () => {
  const source = `import axios from 'axios';
export async function inspect(url: string, path: string) {
  const response = await axios.get(url, { responseType: 'arraybuffer' });
  await writeFile(path, response.data);
  return response.data.byteLength;
}
export async function stream(url: string, path: string) {
  const response = await axios.get(url, { responseType: 'stream' });
  await writeFile(path, response.data);
}
export async function forward(url: string, path: string) {
  const response = await axios.get(url, { responseType: 'arraybuffer' });
  await store(path, response);
}
declare function store(path: string, value: unknown): Promise<void>;
export async function changed(url: string, path: string) {
  const options: { responseType: 'arraybuffer' | 'stream' } = { responseType: 'arraybuffer' };
  options.responseType = 'stream';
  const response = await axios.get(url, options);
  await writeFile(path, response.data);
}`;
  assert.deepEqual(payloadLines(source), []);
});

test('reports got buffer() and responseType buffer downloads that are only written out', () => {
  const source = `import got from 'got';
export async function save(url: string, path: string) {
  await writeFile(path, await got(url).buffer());
  const { body } = await got(url, { responseType: 'buffer' });
  await writeFile(path, body);
}
export async function parse(url: string) {
  const bytes = await got(url).buffer();
  return bytes.length;
}
export async function checked(url: string, path: string) {
  const response = await got(url, { responseType: 'buffer' });
  if (response.statusCode !== 200) return;
  await writeFile(path, response.body);
}
export async function hashed(url: string, path: string) {
  const response = await got(url, { responseType: 'buffer' });
  await writeFile(path, response.body);
  return digest(response.rawBody);
}
export async function destructured(url: string, path: string) {
  const { body, rawBody } = await got(url, { responseType: 'buffer' });
  await writeFile(path, body);
  return digest(rawBody);
}
declare function digest(value: unknown): string;`;
  assert.deepEqual(payloadLines(source), [3, 4, 12]);
});

test('reports undici request bodies read whole only to be written out', () => {
  const source = `import { request } from 'undici';
export async function save(url: string, path: string) {
  const { body } = await request(url);
  await writeFile(path, Buffer.from(await body.arrayBuffer()));
  const response = await request(url);
  await writeFile(path, await response.body.text());
}
export async function parse(url: string) {
  const { body } = await request(url);
  return JSON.parse(await body.text());
}`;
  assert.deepEqual(payloadLines(source), [4, 6]);
});

test('reports ky bodies read whole only to be written out', () => {
  const source = `import ky from 'ky';
export async function save(url: string, path: string) {
  await writeFile(path, Buffer.from(await ky(url).arrayBuffer()));
  const response = await ky.get(url);
  await writeFile(path, Buffer.from(await response.arrayBuffer()));
}
export async function parse(url: string) {
  const text = await ky(url).text();
  return text.length;
}`;
  assert.deepEqual(payloadLines(source), [3, 5]);
});

test('reports ky bodies read through static brackets', () => {
  const source = `import ky from 'ky';
export async function save(url: string, path: string) {
  await writeFile(path, Buffer.from(await ky(url)['arrayBuffer']()));
  await writeFile(path, Buffer.from(await ky['get'](url)['arrayBuffer']()));
}`;
  assert.deepEqual(payloadLines(source), [3, 4]);
});
