// Looks a program up on PATH ourselves. Given a bare name, Windows looks in the working directory first, so a git.exe
// or tar.exe lying there would run instead of the installed one. Dependency-free and in this folder because workflows
// check out only .github/scripts.
import fs from 'node:fs';
import path from 'node:path';

// The only extensions Windows starts without a shell.
const windowsExtensions = ['.com', '.exe'];

function isProgram(file) {
  try {
    fs.accessSync(file, fs.constants.X_OK);
    return fs.statSync(file).isFile();
  } catch {
    return false;
  }
}

/** The absolute path of `name` in the first absolute PATH entry that holds it, or undefined. */
export function findProgram(name) {
  const windows = process.platform === 'win32';
  const extensions = windows && !path.extname(name) ? windowsExtensions : [''];
  return (process.env.PATH ?? '')
    .split(path.delimiter)
    .map((entry) => (windows ? entry.trim().replace(/^"(.*)"$/, '$1') : entry))
    .filter((entry) => path.isAbsolute(entry))
    .flatMap((entry) => extensions.map((extension) => path.join(entry, name + extension)))
    .find(isProgram);
}

export function requireProgram(name) {
  const program = findProgram(name);
  if (!program) throw new Error(`${name} was not found in any absolute PATH folder.`);
  return program;
}
