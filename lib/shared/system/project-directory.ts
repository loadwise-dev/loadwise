import fs from 'node:fs';
import { errorCode } from './error-code.js';

export async function isProjectDirectory(filename: string): Promise<boolean> {
  try {
    return (await fs.promises.stat(filename)).isDirectory();
  } catch (error) {
    const code = errorCode(error);
    if (code === 'ENOENT' || code === 'ENOTDIR') return false;
    throw error;
  }
}
