import fs from 'node:fs';

export const maxComponentSourceBytes = 1 << 20;

function resolveSourcePath(file: string): string {
  try {
    return fs.realpathSync.native(file);
  } catch {
    // The native implementation depends on procfs on musl systems.
    return fs.realpathSync(file);
  }
}

type OversizedReader = (descriptor: number, size: number, limit: number) => Buffer | undefined;

export function readBoundedSourceBytes(file: string, description: string, readOversized?: OversizedReader): Buffer {
  // Follow a link to its target first, so a link to a device, a FIFO or a folder is rejected before it is opened,
  // while a link to a regular project file reads like the file itself.
  const target = resolveSourcePath(file);
  if (!fs.lstatSync(target).isFile()) throw new Error(`${description} source is not a regular file`);
  const descriptor = fs.openSync(target, fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0));
  try {
    const stat = fs.fstatSync(descriptor);
    if (!stat.isFile()) throw new Error(`${description} source is not a regular file`);
    if (stat.size > maxComponentSourceBytes) {
      const compact = readOversized?.(descriptor, stat.size, maxComponentSourceBytes);
      if (!compact || compact.length > maxComponentSourceBytes)
        throw new RangeError(`${description} source exceeds the 1 MiB size limit`);
      if (fs.fstatSync(descriptor).size !== stat.size)
        throw new Error(`${description} source changed size while being read`);
      return compact;
    }

    // Read at most one byte past the observed size to detect growth without reading an unbounded file.
    const bytes = Buffer.alloc(stat.size + 1);
    let length = 0;
    while (length < bytes.length) {
      const read = fs.readSync(descriptor, bytes, length, bytes.length - length, null);
      if (read === 0) break;
      length += read;
    }
    if (length !== stat.size) throw new Error(`${description} source changed size while being read`);
    return bytes.subarray(0, length);
  } finally {
    fs.closeSync(descriptor);
  }
}

function readBoundedSource(file: string, description: string): string {
  return readBoundedSourceBytes(file, description).toString('utf8');
}

function readComponentSource(file: string, framework: 'Astro' | 'Jinja' | 'Svelte' | 'Vue'): string {
  return readBoundedSource(file, framework);
}

export { readBoundedSource, readComponentSource };
