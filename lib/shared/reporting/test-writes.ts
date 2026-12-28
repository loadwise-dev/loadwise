import path from 'node:path';
import { isTempRoot, safeExists } from '../project-root.js';
import { testPathKind } from '../test-paths.js';

const testWriteRules = new Set(['prisma-dependent-writes', 'drizzle-unfiltered-write', 'orm-unfiltered-write']);
const projectRootMarkers = ['package.json', 'tsconfig.json', 'jsconfig.json', '.git'];

function testWriteContext(file: string, ruleId: string): string | undefined {
  if (!testWriteRules.has(ruleId)) return;
  if (testPathKind(file)) {
    return 'Write in a test source. Verify fixture setup or cleanup semantics.';
  }
}

function createProjectRelativizer() {
  const roots = new Map<string, string | undefined>();
  const relatives = new Map<string, string>();
  function projectRoot(directory: string): string | undefined {
    if (!roots.has(directory)) {
      const parent = path.dirname(directory);
      let root: string | undefined;
      if (projectRootMarkers.some((name) => safeExists(path.join(directory, name)))) root = directory;
      else if (parent !== directory && !isTempRoot(directory)) root = projectRoot(parent);
      roots.set(directory, root);
    }
    return roots.get(directory);
  }
  return (file: string, fromWorkingDirectoryWhenMarkerless = false): string => {
    const cached = relatives.get(file);
    if (!fromWorkingDirectoryWhenMarkerless && cached !== undefined) return cached;
    const absolute = path.resolve(file);
    const root = projectRoot(path.dirname(absolute));
    if (root || !fromWorkingDirectoryWhenMarkerless) {
      const result = cached ?? (root ? path.relative(root, absolute) : path.basename(absolute));
      relatives.set(file, result);
      return result;
    }
    const relative = path.relative(process.cwd(), absolute);
    if (path.isAbsolute(relative) || relative === '..' || relative.startsWith(`..${path.sep}`))
      return path.basename(absolute);
    return relative;
  };
}

function createTestWriteClassifier(): (file: string, ruleId: string) => string | undefined {
  const relativize = createProjectRelativizer();
  return (file, ruleId) => {
    if (!testWriteRules.has(ruleId)) return;
    return testWriteContext(relativize(file), ruleId);
  };
}

export { createProjectRelativizer, createTestWriteClassifier, testWriteContext };
