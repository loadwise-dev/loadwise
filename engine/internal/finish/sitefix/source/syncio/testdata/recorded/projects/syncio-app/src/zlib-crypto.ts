import { gzipSync, gunzipSync } from 'node:zlib';
import * as crypto from 'node:crypto';
import { execSync, execFileSync } from 'node:child_process';

export async function compress(input: Buffer): Promise<Buffer> {
  return gzipSync(input);
}

export async function decompress(input: Buffer): Promise<Buffer> {
  return gunzipSync(input);
}

export async function derive(password: string, salt: Buffer): Promise<Buffer> {
  return crypto.scryptSync(password, salt, 32);
}

export async function runTool(cmd: string): Promise<void> {
  execSync(cmd);
}

export async function runFile(bin: string, args: string[]): Promise<void> {
  execFileSync(bin, args, { cwd: '/tmp' });
}
