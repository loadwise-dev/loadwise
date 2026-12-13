// Path-write and deep-merge libraries whose later releases skip `__proto__` and `constructor`
// keys. The installed release comes from the compiler's module resolution, as js-yaml.ts reads it.
import { ts } from '../../shared/analysis/compiler.js';
import { gte, valid } from 'semver';
import type { ModuleResolutionHost, Program } from 'typescript';
import type { ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';

// The first release of each package that skips the prototype keys in merge and path writes.
const firstSafeReleases: Readonly<Record<string, string>> = {
  lodash: '4.17.21',
  'lodash-es': '4.17.21',
  'dot-prop': '5.1.1',
  'object-path': '0.11.8',
};

// The contextual reason for a call into `module` when its installed release skips the prototype
// keys. An unknown release, or an older one, gives undefined so the finding keeps its level.
function safeReleaseReason(module: string, context: SecurityRuleContext): string | undefined {
  const { sourceFile } = context;
  const program: ProgramAdapter &
    Partial<Pick<Program, 'getResolvedModule' | 'getModeForUsageLocation'>> &
    Partial<ModuleResolutionHost> = context.program;
  if (!program.getResolvedModule || !program.getModeForUsageLocation) return;
  const specifier = sourceFile.imports?.find((candidate) => candidate.text === module);
  // TypeScript omits CommonJS require calls from the imports of a TS source file.
  const mode = specifier ? program.getModeForUsageLocation(sourceFile, specifier) : ts.ModuleKind.CommonJS;
  const resolved = program.getResolvedModule(sourceFile, module, mode)?.resolvedModule;
  const packageId =
    resolved?.packageId ??
    (!specifier && program.fileExists && program.readFile
      ? ts.resolveModuleName(
          module,
          sourceFile.fileName,
          program.getCompilerOptions(),
          { fileExists: program.fileExists, readFile: program.readFile },
          undefined,
          undefined,
          mode,
        ).resolvedModule?.packageId
      : undefined);
  if (!packageId || !Object.hasOwn(firstSafeReleases, packageId.name) || !valid(packageId.version)) return;
  if (!gte(packageId.version, firstSafeReleases[packageId.name])) return;
  return `The installed ${packageId.name} ${packageId.version} skips \`__proto__\` and \`constructor\` keys; confirm no older copy is bundled.`;
}

export { safeReleaseReason };
