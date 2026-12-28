
declare module 'node:fs' {
  export function copyFileSync(from: string, to: string): void;
  export function readdirSync(folder: string): string[];
  export function readFileSync(file: string): string;
  export function writeFileSync(file: string, body: string): void;
  export function existsSync(file: string): boolean;
}
declare module 'node:fs/promises' {
  export function copyFile(from: string, to: string): Promise<void>;
  export function readdir(folder: string): Promise<string[]>;
  export function readFile(file: string): Promise<string>;
  export function writeFile(file: string, body: string): Promise<void>;
}
declare module 'node:util' {
  export function promisify(callback: (...args: any[]) => void): (...args: any[]) => Promise<any>;
}
declare module 'node:zlib' {
  export function gunzipSync(body: Uint8Array): Uint8Array;
  export function gunzip(body: Uint8Array, done: (error: Error | null, result: Uint8Array) => void): void;
}
declare module 'node:crypto' {
  export function scryptSync(password: string, salt: string, length: number): Uint8Array;
  export function scrypt(password: string, salt: string, length: number, done: (error: Error | null, key: Uint8Array) => void): void;
}
