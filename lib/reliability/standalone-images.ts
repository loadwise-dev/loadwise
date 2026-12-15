import fs from 'node:fs';

const chunkBytes = 64 * 1024;
const maxImageSourceBytes = 8 * 1024 * 1024;
const imageAttribute =
  /^(?<prefix>[ \t]*[\w:-]+[ \t]*=[ \t]*(?<quote>["'])data:image\/[\w.+-]+;base64,)[A-Za-z0-9+/]*(?<closing>={0,2}\k<quote>[ \t]*\r?)?$/;

// Keep all code and newlines. Only the payload of a quoted, single-line image
// attribute can be removed without shifting any executable source positions.
export function compactInlineImages(descriptor: number, size: number, limit: number): Buffer | undefined {
  if (size > maxImageSourceBytes) return;
  const chunk = Buffer.alloc(chunkBytes);
  let source = '';
  let pending = '';
  let shortened = false;
  let offset = 0;
  while (offset < size) {
    const count = fs.readSync(descriptor, chunk, 0, Math.min(chunkBytes, size - offset), null);
    if (!count) return;
    offset += count;
    // Latin-1 keeps one character per byte, even across a split UTF-8 code point.
    const block = pending + chunk.toString('latin1', 0, count);
    const lineStart = block.lastIndexOf('\n') + 1;
    if (lineStart) {
      if (shortened && !imageAttribute.exec(block.slice(0, block.indexOf('\n')))?.groups?.closing) return;
      source += block.slice(0, lineStart);
      shortened = false;
    }
    pending = block.slice(lineStart);
    const image = imageAttribute.exec(pending)?.groups;
    if (image && !image.closing && pending.length >= chunkBytes / 2) {
      pending = image.prefix;
      shortened = true;
    }
    if (source.length + pending.length > limit) return;
  }
  if (shortened && !imageAttribute.exec(pending)?.groups?.closing) return;
  return Buffer.from(source + pending, 'latin1');
}
