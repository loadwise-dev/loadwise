import path from 'node:path';
import module, { createRequire } from 'node:module';
import url from 'node:url';

import { unwatchedFs } from '../../shared/analysis/scan-cache-sources.js';
import { packagePath } from '../../shared/package-root.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import type { NativeModules, PackageManifest } from '../types/native-modules.js';

// Resolve the upstream package's own exports from its vendored location. Its
// executable stays in the official optional package for this OS and CPU.
const nativeRequire = createRequire(packagePath('lib/performance/vendor/typescript/package.json'));

// Known ids return their module type; other ids take the shape the caller declares.
function requireNative<Id extends keyof NativeModules>(id: Id): NativeModules[Id];
function requireNative<Module>(id: string): Module;
function requireNative(id: string): unknown {
  return nativeRequire(id);
}

function executable(): string {
  try {
    const filename = requireNative('./lib/getExePath.js').default({ fs: unwatchedFs, module, path, url });
    const binaryPackage: PackageManifest = JSON.parse(
      unwatchedFs.readFileSync(path.resolve(path.dirname(filename), '../package.json'), 'utf8'),
    );
    const expected = requireNative('./package.json').version;
    if (binaryPackage.version !== expected)
      throw new Error(`Expected version ${expected}, found ${binaryPackage.version}.`);
    return filename;
  } catch (error) {
    throw new Error(
      '--native requires the official TypeScript binary for this platform. Run npm install --include=optional. ' +
        (error instanceof Error ? error.message : String(error)),
    );
  }
}

// The Windows sync client only reports this timeout during its initial pipe handshake.
function nativeStartupError(error: unknown): unknown {
  if (!(error instanceof Error) || error.message !== 'SyncRpcChannel: timed out connecting to named pipe') return error;
  return new CliUsageError(
    'The native TypeScript compiler timed out connecting to its named pipe. Check local pipe permissions, or run without --engine native or --native.',
  );
}

export { requireNative, executable, nativeStartupError };
