import zlib from 'zlib';
export async function pack(buffer: Buffer) {
  const packed = zlib.gzipSync(buffer, { level: 9 });
  return packed;
}