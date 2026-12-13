import path from 'node:path';
import { requireNativeSourceFile } from '../types/native-program.js';
import { requireNative } from '../../lib/performance/engine/native-runtime.js';
import { withSyntax } from '../../lib/shared/analysis/compiler.js';
import { adaptProgram } from '../../lib/performance/engine/native-checker.js';
import { analyzeFile } from '../../lib/performance/analyze.js';
import type { FileMap } from '../types/project-files.js';
import type { PerformancePolicy } from '../../lib/performance/types/performance-policy.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { NativeSourceFile } from '../../lib/performance/types/native-typescript.js';
import { packagePath } from '../../lib/shared/package-root.js';
const { API, ModuleKind, ModuleResolutionKind } = requireNative('typescript/sync');
const { ScriptTarget } = requireNative('typescript/ast');
const { createFileSystemWithLib } = requireNative('typescript/fs');

import nativeSyntax from '../../lib/performance/engine/native-syntax.js';

function withNativeFixture<Result>(
  fileName: string,
  files: FileMap,
  run: (program: ProgramAdapter, source: NativeSourceFile) => Result,
  libraries = ['es2022'],
): Result {
  const root = packagePath('test/performance/virtual-project');
  const main = path.join(root, fileName);
  const entries = Object.entries(files).map(([name, contents]) => [path.join(root, name), contents]);
  const rootFiles = entries
    .filter(([name]) => !name.includes(path.sep + 'node_modules' + path.sep) && /\.[cm]?[jt]sx?$/.test(name))
    .map(([name]) => name);
  const api = new API();
  try {
    const snapshot = api.createSnapshot({
      fileSystem: createFileSystemWithLib(entries),
      createPrograms: [
        {
          rootFiles,
          compilerOptions: {
            target: ScriptTarget.ES2022,
            module: ModuleKind.NodeNext,
            moduleResolution: ModuleResolutionKind.NodeNext,
            strict: true,
            allowJs: true,
            skipLibCheck: true,
            types: [],
            lib: libraries,
          },
        },
      ],
    });
    try {
      const program = snapshot.operation.createdPrograms[0];
      try {
        const adapted = adaptProgram(program, { strict: true });
        return withSyntax(nativeSyntax, () => run(adapted, requireNativeSourceFile(program, main)));
      } finally {
        program.dispose();
      }
    } finally {
      snapshot.dispose();
    }
  } finally {
    api.close();
  }
}

function lint(source: string, files: FileMap, policy?: PerformancePolicy) {
  return withNativeFixture('main.ts', { 'main.ts': source, ...files }, (program, file) =>
    analyzeFile(program, file, policy),
  );
}

export { lint, withNativeFixture };
