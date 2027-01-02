// loadwise.config.jsonc is loaded only when it is the folder's sole config, so beside a loadwise.config.json it would
// silently lose its policy. One stderr note says which file was ignored and how to select it.
import fs from 'node:fs';
import path from 'node:path';
import { relativePosix } from './system/posix-path.js';
import { quoteArgument } from './system/shell-argument.js';
import { terminalSafe } from './system/terminal-safe.js';

const notedDirectories = new Set<string>();

function isFile(filename: string): boolean {
  return fs.statSync(filename, { throwIfNoEntry: false })?.isFile() ?? false;
}

function noteIgnoredJsoncConfig(directory: string, jsonFileName: string, jsoncFileName: string, configFlag: string) {
  const project = path.resolve(directory);
  if (notedDirectories.has(project)) return;
  const filename = path.join(project, jsoncFileName);
  if (!isFile(path.join(project, jsonFileName)) || !isFile(filename)) return;
  notedDirectories.add(project);
  const relative = relativePosix(process.cwd(), filename);
  const argument = quoteArgument(relative.startsWith('-') ? './' + relative : relative);
  console.error(
    `Note: ${jsoncFileName} is ignored because ${jsonFileName} in the same folder takes precedence. ` +
      `Remove one of them, or select ${jsoncFileName} with ${configFlag} ${terminalSafe(argument)}.`,
  );
}

export { noteIgnoredJsoncConfig };
