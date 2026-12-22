import zlib from 'zlib';
import { promisify } from './local';
export async function pack(buffer: Buffer) {
  return zlib.gzipSync(buffer);
}