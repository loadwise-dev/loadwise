import fs from 'node:fs';

const maxComponentSourceBytes = 1 << 20;

function readBoundedSource(file: string, description: string, noSymlinks = false): string {
  // Reject known non-regular Windows inputs before opening, and verify the open descriptor as well.
  if (noSymlinks && !fs.lstatSync(file).isFile()) throw new Error(`${description} source is not a regular file`);
  const noFollow = noSymlinks ? (fs.constants.O_NOFOLLOW ?? 0) : 0;
  const descriptor = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0) | noFollow);
  try {
    const stat = fs.fstatSync(descriptor);
    if (!stat.isFile()) throw new Error(`${description} source is not a regular file`);
    if (stat.size > maxComponentSourceBytes) throw new RangeError(`${description} source exceeds the 1 MiB size limit`);

    // Read at most one byte past the observed size to detect growth without reading an unbounded file.
    const bytes = Buffer.alloc(stat.size + 1);
    let length = 0;
    while (length < bytes.length) {
      const read = fs.readSync(descriptor, bytes, length, bytes.length - length, null);
      if (read === 0) break;
      length += read;
    }
    if (length !== stat.size) throw new Error(`${description} source changed size while being read`);
    return bytes.toString('utf8', 0, length);
  } finally {
    fs.closeSync(descriptor);
  }
}

function readComponentSource(file: string, framework: 'Astro' | 'Jinja' | 'Svelte' | 'Vue'): string {
  return readBoundedSource(file, framework);
}

export { readBoundedSource, readComponentSource };
