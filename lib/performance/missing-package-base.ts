import * as ts from 'typescript';
import { isGeneratedConfigPath } from '../shared/workspaces.js';

const missingFileCode = 6053;
const unreadableFileCode = 5083;

// A missing non-relative tsconfig base (`"extends": "@org/tsconfig/base.json"`) is a package that
// is not installed, and an unreadable base inside a generated folder is a project that was never prepared.
function missingPackageBase(diagnostic: ts.Diagnostic): string | undefined {
  const missing = /'([^']+)'/.exec(ts.flattenDiagnosticMessageText(diagnostic.messageText, ' '))?.[1];
  if (missing === undefined) return undefined;
  if (diagnostic.code === unreadableFileCode) return isGeneratedConfigPath(missing) ? missing : undefined;
  if (diagnostic.code !== missingFileCode) return undefined;
  return !/^(?:\.|\/|[a-z]:)/i.test(missing) ? missing : undefined;
}

export { missingPackageBase };
