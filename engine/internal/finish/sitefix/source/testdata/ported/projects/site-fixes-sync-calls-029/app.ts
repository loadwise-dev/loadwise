import { promisify } from 'util';
import * as zlib from 'node:zlib';
export async function unpack(buffer: Buffer) {
  return zlib.gunzipSync(buffer).toString();
}