import type * as nodeFs from 'node:fs';
import type * as nodeModule from 'node:module';
import type * as nodePath from 'node:path';
import type * as nodeUrl from 'node:url';
import type {
  NativeAst,
  NativeAstUtils,
  NativeBinding,
  NativeFileSystemModule,
  NativeFlags,
  NativeGuards,
  NativeProtocol,
} from './native-typescript.js';

export interface PackageManifest {
  version: string;
}

// Upstream takes the Node modules as arguments so the file loads in any environment.
interface ExecutablePathModule {
  default(modules: {
    fs: typeof nodeFs;
    module: Pick<typeof nodeModule, 'createRequire'>;
    path: typeof nodePath;
    url: typeof nodeUrl;
  }): string;
}

/** The vendored native compiler modules `requireNative` loads, by the id they are required with. */
export interface NativeModules {
  'typescript/ast': NativeAst;
  'typescript/ast/is': NativeGuards;
  'typescript/ast/utils': NativeAstUtils;
  'typescript/fs': NativeFileSystemModule;
  'typescript/sync': NativeBinding & NativeFlags;
  './dist/api/node/protocol.js': NativeProtocol;
  './lib/getExePath.js': ExecutablePathModule;
  './package.json': PackageManifest;
}
