import type { SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { isIgnoredSource } from './source-helpers.js';
import { checkAcquisitions } from './resource-leak-acquisitions.js';
import { checkIntervals } from './resource-leak-intervals.js';
import { checkCallbackCheckouts } from './resource-leak-sessions.js';

export { isIntervalCall } from './resource-leak-intervals.js';
export {
  declaringStatement,
  importedReference,
  importsModule,
  noMethods,
  insideNestedFunction,
  isUsingDeclaration,
  outermostWrapper,
  referenceKind,
  referencesTo,
  sameMembers,
} from './resource-leak-acquisitions.js';

function checkResourceLeaks(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (isIgnoredSource(sourceFile, file)) return [];
  const findings: Finding[] = [];
  checkAcquisitions(sourceFile, file, checker, findings);
  checkIntervals(sourceFile, file, checker, findings);
  checkCallbackCheckouts(sourceFile, file, checker, findings);
  return findings;
}

export { checkResourceLeaks };
