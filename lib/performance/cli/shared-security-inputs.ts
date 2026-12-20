// Security's project-file and dependency scans for the shared `check` pass. A failure of either is kept for the
// security report alone, so the other checkers of the pass still report their results.
import * as security from '../../security/cli.js';
import { noteOffline } from '../../security/deps/cli.js';
import { scanDependencies } from '../../security/deps/scan.js';
import type { ChangedScope } from '../types/source-scan-values.js';
import type { ScanValues, WorkspaceTarget } from './cli-types.js';

interface SharedSecurityInputs {
  files?: ReturnType<typeof security.scanFiles>;
  filesError?: unknown;
  dependencies?: Awaited<ReturnType<typeof scanDependencies>>;
  dependencyError?: unknown;
}

async function sharedSecurityInputs(
  values: Parameters<typeof security.scanFiles>[0] & Pick<ScanValues, 'online' | 'projectDirectory'>,
  files: readonly string[],
  workspace: WorkspaceTarget | undefined,
  scope: ChangedScope | undefined,
  scanFiles = () => security.scanFiles(values, files, workspace, scope?.isChangedFile),
): Promise<SharedSecurityInputs> {
  const inputs: SharedSecurityInputs = {};
  try {
    inputs.files = scanFiles();
  } catch (error) {
    inputs.filesError = error;
  }
  if (values.online) {
    try {
      inputs.dependencies = await scanDependencies(values.projectDirectory);
    } catch (error) {
      inputs.dependencyError = error;
    }
  } else if (!scope) {
    noteOffline(values.projectDirectory);
  }
  return inputs;
}

export { sharedSecurityInputs };
