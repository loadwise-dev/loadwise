import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { maskJsonComments } from '../shared/system/jsonc-config.js';
import { writeFileAtomic } from '../shared/system/atomic-write.js';
import { absoluteSetting } from './setup-server.js';
import { isRecord } from '../shared/system/is-record.js';

const autoUpdateKey = 'auto_update_extensions';

/** Zed's user settings file, matching `paths::settings_file` in the Zed source. */
export function zedSettingsFile(): string {
  const home = os.homedir();
  if (process.platform === 'win32')
    return path.join(
      absoluteSetting(process.env.APPDATA) ?? path.join(home, 'AppData', 'Roaming'),
      'Zed',
      'settings.json',
    );
  if (process.platform === 'darwin') return path.join(home, '.config', 'zed', 'settings.json');
  const config =
    absoluteSetting(process.env.FLATPAK_XDG_CONFIG_HOME) ??
    absoluteSetting(process.env.XDG_CONFIG_HOME) ??
    path.join(home, '.config');
  return path.join(config, 'zed', 'settings.json');
}

function skipWhitespace(text: string, index: number): number {
  while (index < text.length && /\s/.test(text[index])) index++;
  return index;
}

function stringEnd(text: string, start: number): number {
  let index = start + 1;
  while (text[index] !== '"') index += text[index] === '\\' ? 2 : 1;
  return index + 1;
}

/**
 * Offset of the value of a direct member of the object that opens at `objectStart`, in comment-masked JSONC.
 * Like JSON.parse, a repeated key resolves to its last occurrence.
 */
function memberValueOffset(text: string, objectStart: number, key: string): number | undefined {
  let depth = 0;
  let found: number | undefined;
  for (let index = objectStart + 1; index < text.length;) {
    const character = text[index];
    if (character === '"') {
      const end = stringEnd(text, index);
      const colon = skipWhitespace(text, end);
      if (depth === 0 && text[colon] === ':' && JSON.parse(text.slice(index, end)) === key)
        found = skipWhitespace(text, colon + 1);
      index = end;
      continue;
    }
    if (character === '{' || character === '[') depth++;
    if (character === '}' || character === ']') {
      if (depth === 0) return found;
      depth--;
    }
    index++;
  }
  return undefined;
}

/** Inserts `member` as the first member of the object that opens at `objectStart`. */
function insertMember(source: string, masked: string, objectStart: number, member: string, indent: string): string {
  const next = skipWhitespace(masked, objectStart + 1);
  const isEmpty = masked[next] === '}';
  // Follow the object's layout: one member per line, or members on the opening line.
  const multiline = /[\r\n]/.test(masked.slice(objectStart + 1, next));
  // A CRLF file keeps CRLF, so the edit does not leave mixed line endings.
  const lineEnding = source.includes('\r\n') ? '\r\n' : '\n';
  const inserted = (multiline ? `${lineEnding}${indent}` : ' ') + member + (isEmpty ? (multiline ? '' : ' ') : ',');
  return source.slice(0, objectStart + 1) + inserted + source.slice(objectStart + 1);
}

function parseSettings(file: string, source: string): { masked: string; settings: unknown } {
  const masked = maskJsonComments(file, source.replace(/^\uFEFF/, ' '));
  // Zed accepts trailing commas; blank them with the same width so offsets still match the source.
  const strict = masked.replaceAll(/"(?:\\[\s\S]|[^"\\])*"|,(?=\s*[}\]])/g, (token) => (token === ',' ? ' ' : token));
  return { masked, settings: JSON.parse(strict) };
}

type AutoUpdateResult = { status: 'written' | 'unchanged' } | { status: 'manual'; reason: string };

/**
 * Exempts an npm-installed extension from Zed's registry auto-update, so a registry extension that reuses
 * its id can never replace it. Edits the JSONC text in place to keep the user's comments and formatting.
 */
export function disableZedAutoUpdate(file: string, extensionId: string): AutoUpdateResult {
  const source = fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : '';
  if (!source.trim()) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    writeFileAtomic(file, JSON.stringify({ [autoUpdateKey]: { [extensionId]: false } }, null, 2) + '\n');
    return { status: 'written' };
  }
  let parsed: { masked: string; settings: unknown };
  try {
    parsed = parseSettings(file, source);
  } catch {
    return { status: 'manual', reason: 'its JSON could not be parsed' };
  }
  const { masked, settings } = parsed;
  if (!isRecord(settings)) return { status: 'manual', reason: 'it does not contain a settings object' };
  const existing = settings[autoUpdateKey];
  if (isRecord(existing) && existing[extensionId] === false) return { status: 'unchanged' };
  if (existing !== undefined && !isRecord(existing))
    return { status: 'manual', reason: `its "${autoUpdateKey}" value is not an object` };
  if (isRecord(existing) && extensionId in existing)
    return { status: 'manual', reason: `it already sets "${extensionId}" in "${autoUpdateKey}"` };

  const root = skipWhitespace(masked, 0);
  if (existing === undefined) {
    writeFileAtomic(file, insertMember(source, masked, root, `"${autoUpdateKey}": { "${extensionId}": false }`, '  '));
    return { status: 'written' };
  }
  const objectStart = memberValueOffset(masked, root, autoUpdateKey);
  if (objectStart === undefined || masked[objectStart] !== '{')
    return { status: 'manual', reason: `its "${autoUpdateKey}" object could not be located` };
  writeFileAtomic(file, insertMember(source, masked, objectStart, `"${extensionId}": false`, '    '));
  return { status: 'written' };
}

export function autoUpdateSettingLine(extensionId: string): string {
  return `"${autoUpdateKey}": { "${extensionId}": false }`;
}
