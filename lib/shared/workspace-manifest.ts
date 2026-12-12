import fs from 'node:fs';
import path from 'node:path';
import { errorCode } from './system/error-code.js';
import { isRecord } from './system/is-record.js';

function readText(filename: string | undefined): string | undefined {
  if (filename === undefined) return undefined;
  try {
    return fs.readFileSync(filename, 'utf8').replace(/^\uFEFF/, '');
  } catch (error) {
    if (errorCode(error) === 'ENOENT') return undefined;
    throw error;
  }
}

// A JSON file that is not an object has none of the manifest fields read here, so it reads as
// absent fields.
function readJson(filename: string | undefined): Record<string, unknown> | undefined {
  if (filename === undefined) return undefined;
  const text = readText(filename);
  if (text === undefined) return undefined;
  try {
    const parsed: unknown = JSON.parse(text);
    return isRecord(parsed) ? parsed : undefined;
  } catch {
    throw new Error('Invalid JSON in ' + filename);
  }
}

function hasWorkspaceDeclaration(root: string): boolean {
  return (
    readJson(path.join(root, 'package.json'))?.workspaces !== undefined ||
    fs.existsSync(path.join(root, 'pnpm-workspace.yaml')) ||
    fs.existsSync(path.join(root, 'lerna.json'))
  );
}

export { hasWorkspaceDeclaration, readJson, readText };
