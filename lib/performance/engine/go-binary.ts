import fs from 'node:fs';
import path from 'node:path';
import { packagePath } from '../../shared/package-root.js';
import { CliUsageError } from '../../shared/system/sentry.js';

const engineVariable = 'LOADWISE_ENGINE';
const binaryVariable = 'LOADWISE_ENGINE_BINARY';
const goEngineName = 'go';

/** `--engine go` reaches every checker process of the run through the environment. */
function selectGoEngine(enabled = true): void {
  if (enabled) process.env[engineVariable] = goEngineName;
  else delete process.env[engineVariable];
}

function goEngineSelected(environment: NodeJS.ProcessEnv = process.env): boolean {
  return environment[engineVariable] === goEngineName;
}

/** The engine a report names for a scan the JS planner runs: the Go engine when it scans the planned programs. */
function plannedScanEngine(): 'go' | 'js' {
  return goEngineSelected() ? goEngineName : 'js';
}

function engineBinary(cwd = process.cwd()): string {
  const configured = process.env[binaryVariable];
  const binary =
    configured ??
    packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  const absolute = path.resolve(cwd, binary);
  if (!binary || !fs.existsSync(absolute)) {
    throw new CliUsageError(
      `--engine go needs the Go engine binary at ${binary}. Build it with node scripts/go-engine/build.mjs, or set ${binaryVariable}.`,
    );
  }
  return absolute;
}

export { engineBinary, goEngineName, goEngineSelected, plannedScanEngine, selectGoEngine };
