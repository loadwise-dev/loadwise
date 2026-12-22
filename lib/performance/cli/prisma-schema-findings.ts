import path from 'node:path';
import { withSchemaInventory } from '../schema/context.js';
import { findProjectRoot } from '../../shared/nearest-project-root.js';
import { projectDialect } from '../schema/project-indexes.js';
import { checkSchemaFile, findPrismaSchemaFiles } from '../schema/prisma-schema.js';
import { checkRedundantSchemaIndexes } from '../index-rules/redundant-indexes.js';
import type { ChangedScope } from '../types/source-scan-values.js';
import type { PerformanceScanResult } from './cli-types.js';

// schema.prisma is not TypeScript, so its foreign-key findings come from the parsed schema after
// the scan.
function appendPrismaSchemaFindings(
  result: Pick<PerformanceScanResult, 'findings'>,
  projects: readonly string[],
  scope?: ChangedScope,
): void {
  // Reuse the migration replay across redundant indexes and every table's foreign-key checks in this pass.
  withSchemaInventory(() => {
    const roots = new Set(projects.map((project) => findProjectRoot(path.resolve(project))));
    for (const root of roots) {
      const options = { isChangedFile: scope?.isChangedFile, dialect: projectDialect(root) };
      result.findings.push(...checkRedundantSchemaIndexes(root, options));
    }
    if (scope && ![...scope.changedLines.keys()].some((file) => file.endsWith('.prisma'))) return;
    for (const root of roots) {
      if (!scope || findPrismaSchemaFiles(root).some(scope.isChangedFile))
        result.findings.push(...checkSchemaFile(root));
    }
  });
}

export { appendPrismaSchemaFindings };
