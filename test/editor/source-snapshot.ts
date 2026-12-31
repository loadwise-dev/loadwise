// The source snapshot a reviewed fix carries, as the Go engine checks it (engine/internal/editorserver), for tests
// that offer such a fix to the real language server.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

/** The most files a snapshot may list. */
export const editorSnapshotFileLimit = 512;

const sourceFile = /\.[cm]?[jt]sx?$/i;
const projectConfiguration = /^(?:package\.json|(?:ts|js)config(?:[.-].*)?\.jsonc?)$/i;
const declarationFile = /\.d\.[cm]?ts$/i;

function sha256(text: string): string {
  return createHash('sha256').update(text).digest('hex');
}

/** SHA-256 over every text as `<length in UTF-16 units>:<text>`, without byte order marks. */
export function sourceHash(texts: readonly string[]): string {
  const framed = texts.map((source) => source.replace(/^\uFEFF/, '')).map((text) => `${text.length}:${text}`);
  return sha256(framed.join(''));
}

/**
 * SHA-256 of the sorted JSON list of the source files under `root`, by relative path with the platform's separators;
 * a configuration or declaration file also carries the hash of its text. `.git` and `node_modules` are left out.
 */
export function projectMembership(root: string): string {
  const entries: string[] = [];
  function visit(directory: string) {
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      if (['.git', 'node_modules'].includes(entry.name.toLowerCase())) continue;
      const filename = path.join(directory, entry.name);
      if (entry.isDirectory()) visit(filename);
      else if (projectConfiguration.test(entry.name) || declarationFile.test(entry.name))
        entries.push(path.relative(root, filename) + ':' + sha256(fs.readFileSync(filename, 'utf8')));
      else if (sourceFile.test(entry.name)) entries.push(path.relative(root, filename));
    }
  }
  visit(root);
  return sha256(JSON.stringify(entries.sort((left, right) => (left < right ? -1 : Number(left > right)))));
}
