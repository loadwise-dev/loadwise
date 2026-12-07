import fs from 'node:fs';

const maxComponentSourceBytes = 1 << 20;

function readComponentSource(file: string, framework: 'Astro' | 'Jinja' | 'Svelte' | 'Vue'): string {
  const descriptor = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0));
  try {
    const stat = fs.fstatSync(descriptor);
    if (!stat.isFile()) throw new Error(`${framework} source is not a regular file`);
    if (stat.size > maxComponentSourceBytes) throw new RangeError(`${framework} source exceeds the 1 MiB size limit`);

    // Read at most one byte past the observed size to detect growth without reading an unbounded file.
    const bytes = Buffer.alloc(stat.size + 1);
    let length = 0;
    while (length < bytes.length) {
      const read = fs.readSync(descriptor, bytes, length, bytes.length - length, null);
      if (read === 0) break;
      length += read;
    }
    if (length !== stat.size) throw new Error(`${framework} source changed size while being read`);
    return bytes.toString('utf8', 0, length);
  } finally {
    fs.closeSync(descriptor);
  }
}

export { readComponentSource };
