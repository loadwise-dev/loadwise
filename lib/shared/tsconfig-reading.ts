// What a tsconfig.json or jsconfig.json lists, extends and references, as the compiler reads it. The Go engine answers;
// the TypeScript engine's runs ask the bundled compiler.
import path from 'node:path';
import { goEngineSelected } from './system/go-binary.js';
import { syntaxOperation } from './system/syntax-engine.js';
import { compilerTsconfig } from './js-engine-fallback.js';
import type { SyntaxOutput } from './system/syntax-engine.js';

type TsconfigReading = SyntaxOutput<'tsconfig'>;

/** `files` is null for a config that cannot be read, and holds the listed files when a base it extends is missing. */
function readTsconfig(config: string): TsconfigReading {
  if (!goEngineSelected()) return compilerTsconfig(config);
  return syntaxOperation('tsconfig', { config: path.resolve(config) });
}

export { readTsconfig };
export type { TsconfigReading };
