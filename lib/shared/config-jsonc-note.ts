// loadwise.config.jsonc is loaded only when it is the folder's sole config, so beside a loadwise.config.json it would
// silently lose its policy. One stderr note says which file was ignored and how to select it.
import fs from 'node:fs';
import path from 'node:path';

const notedDirectories = new Set<string>();

function isFile(filename: string): boolean {
  return fs.statSync(filename, { throwIfNoEntry: false })?.isFile() ?? false;
}

function noteIgnoredJsoncConfig(directory: string, jsonFileName: string, jsoncFileName: string, configFlag: string) {
  if (notedDirectories.has(directory)) return;
  if (!isFile(path.join(directory, jsonFileName)) || !isFile(path.join(directory, jsoncFileName))) return;
  notedDirectories.add(directory);
  console.error(
    `Note: ${jsoncFileName} is ignored because ${jsonFileName} in the same folder takes precedence. ` +
      `Remove one of them, or select ${jsoncFileName} with ${configFlag} ${jsoncFileName}.`,
  );
}

export { noteIgnoredJsoncConfig };
