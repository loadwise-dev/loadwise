// Where the ast-grep binary is installed. The launcher imports this, so it only uses node: built-ins. The Go engine
// does the same lookup (engine/internal/rules/maint/polyglot/binary.go): both must name the same packages and tell
// musl from glibc the same way.
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

// Whether this system carries the musl loader or is Alpine.
function isMusl(): boolean {
  if (fs.existsSync('/etc/alpine-release')) return true;
  return fs.existsSync('/lib') && fs.readdirSync('/lib').some((name) => /^ld-musl-.*\.so\.1$/.test(name));
}

// The npm packages that may hold the platform's binary, the likely one first. On Linux a package manager installs the
// one matching the C library; one that ignores that installs both.
function platformPackages(platform: NodeJS.Platform, arch: string, musl: () => boolean = isMusl): string[] {
  if (arch !== 'x64' && arch !== 'arm64') return [];
  if (platform === 'darwin') return [`@ast-grep/cli-darwin-${arch}`];
  if (platform === 'win32') return [`@ast-grep/cli-win32-${arch}-msvc`];
  if (platform !== 'linux') return [];
  const libcs = musl() ? ['musl', 'gnu'] : ['gnu', 'musl'];
  return libcs.map((libc) => `@ast-grep/cli-linux-${arch}-${libc}`);
}

/** The ast-grep binary in the platform package installed for the Loadwise package at `packageRoot`. */
function findAstGrepBinary(packageRoot: string): string | undefined {
  const load = createRequire(path.join(packageRoot, 'package.json'));
  const binaryName = process.platform === 'win32' ? 'ast-grep.exe' : 'ast-grep';
  for (const name of platformPackages(process.platform, process.arch)) {
    try {
      const manifest = load.resolve(`${name}/package.json`);
      const binary = path.join(path.dirname(manifest), binaryName);
      if (fs.statSync(binary, { throwIfNoEntry: false })?.isFile()) return binary;
    } catch {
      continue;
    }
  }
  return undefined;
}

export { findAstGrepBinary, platformPackages };
