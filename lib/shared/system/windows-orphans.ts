// Windows only: stops what a killed process left running.
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { childEnvironment } from './child-environment.js';
import { buildCleanupScript } from './windows-orphans-script.js';

const cleanupTimeoutMs = 20_000;

function killOrphanedDescendants(leaderPid: number, startedAt: Date, endedAt: Date, gitRoot: string) {
  const script = buildCleanupScript(leaderPid, startedAt, endedAt, gitRoot);
  const powershellHome = path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'WindowsPowerShell', 'v1.0');
  const powershell = path.join(powershellHome, 'powershell.exe');
  return spawnSync(powershell, ['-NoProfile', '-NonInteractive', '-Command', script], {
    stdio: ['ignore', 'pipe', 'ignore'],
    encoding: 'utf8',
    // Resolve CimCmdlets from Windows without probing user or runner-installed modules during cleanup.
    env: {
      ...childEnvironment(),
      COMPUTERNAME: process.env.COMPUTERNAME,
      USERDOMAIN: process.env.USERDOMAIN,
      USERDOMAIN_ROAMINGPROFILE: process.env.USERDOMAIN_ROAMINGPROFILE,
      ALLUSERSPROFILE: process.env.ALLUSERSPROFILE,
      PUBLIC: process.env.PUBLIC,
      PSModulePath: path.join(powershellHome, 'Modules'),
    },
    windowsHide: true,
    timeout: cleanupTimeoutMs,
  });
}

export { killOrphanedDescendants };
