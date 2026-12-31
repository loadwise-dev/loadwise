import fs from 'node:fs';
import { errorCode } from './error-code.js';
import { noteUnreadable, recordSkippedFile } from '../reporting/coverage-notes.js';
import type { SkippedFile } from '../types.js';

// A child can vanish after its parent was listed. Unreadable subtrees must not hide readable siblings.
export function readChildDirectory(directory: string, skippedFiles?: SkippedFile[]): fs.Dirent[] {
  try {
    return fs.readdirSync(directory, { withFileTypes: true });
  } catch (error) {
    const code = errorCode(error);
    if (code !== 'ENOENT' && code !== 'ENOTDIR' && code !== 'EACCES' && code !== 'EPERM') throw error;
    const location = JSON.stringify(directory);
    if (skippedFiles) {
      const reason = `Could not list directory (${code})`;
      recordSkippedFile(skippedFiles, { file: directory, reason }, `${reason}: ${location}`);
    } else {
      noteUnreadable({ error, location, consequence: 'skipped this directory' });
    }
    return [];
  }
}
