import { gunzipSync } from 'node:zlib';

export async function unpack(body: Uint8Array, other: Uint8Array) {
  const first = gunzipSync(body);
  const second = gunzipSync(other);
  return [first, second];
}
