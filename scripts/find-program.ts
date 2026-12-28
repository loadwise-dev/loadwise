import { pathToFileURL } from 'node:url';
import { packagePath } from '../lib/shared/package-root.js';

// The lookup is a plain .mjs that unbuilt scripts and hooks also use; a compiled script reaches it from the package root.
const helper: { requireProgram: (name: string) => string } = await import(
  pathToFileURL(packagePath('.github/scripts/find-program.mjs')).href
);

export const { requireProgram } = helper;
