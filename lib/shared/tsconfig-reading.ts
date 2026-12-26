// What a tsconfig.json or jsconfig.json lists, extends and references, as the compiler in the Go engine reads it.
import path from 'node:path';
import { syntaxOperation } from './system/syntax-engine.js';
import type { SyntaxOutput } from './system/syntax-engine.js';

/** `files` is null for a config that cannot be read, and holds the listed files when a base it extends is missing. */
function readTsconfig(config: string): SyntaxOutput<'tsconfig'> {
  return syntaxOperation('tsconfig', { config: path.resolve(config) });
}

export { readTsconfig };
