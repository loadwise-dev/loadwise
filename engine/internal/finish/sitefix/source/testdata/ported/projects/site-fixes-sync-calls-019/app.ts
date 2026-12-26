import { deflateSync } from 'zlib';
export async function pack(buffer: Buffer) {
  return deflateSync(buffer);
}