// loadwise.config.jsonc is loaded only when it is the folder's sole config, so beside a loadwise.config.json it would
// silently lose its policy. One stderr note says which file was ignored and how to select it.
import fs from 'node:fs';
import path from 'node:path';
import { collectFixSignals } from './reporting/automatic-fix-signal.js';

const notedDirectories = new Set<string>();

// `loadwise check` starts one child process per checker and relays their stderr, and the children
// carry this variable; only the parent run speaks so the note appears once.
function isCheckerChild(): boolean {
  return process.env[collectFixSignals] !== undefined;
}

function isFile(filename: string): boolean {
  return fs.statSync(filename, { throwIfNoEntry: false })?.isFile() ?? false;
}

function noteIgnoredJsoncConfig(directory: string, jsonFileName: string, jsoncFileName: string, configFlag: string) {
  if (isCheckerChild() || notedDirectories.has(directory)) return;
  if (!isFile(path.join(directory, jsonFileName)) || !isFile(path.join(directory, jsoncFileName))) return;
  notedDirectories.add(directory);
  console.error(
    `Note: ${jsoncFileName} is ignored because ${jsonFileName} in the same folder takes precedence. ` +
      `Remove one of them, or select ${jsoncFileName} with ${configFlag} ${jsoncFileName}.`,
  );
}

export { noteIgnoredJsoncConfig };
