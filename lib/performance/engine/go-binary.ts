import fs from 'node:fs';
import path from 'node:path';
import { packagePath } from '../../shared/package-root.js';
import { CliUsageError } from '../../shared/system/sentry.js';

const engineVariable = 'LOADWISE_ENGINE';
const binaryVariable = 'LOADWISE_ENGINE_BINARY';
const goEngineName = 'go';
const jsEngineName = 'js';

/** Engine choice reaches every checker process of the run through the environment. */
function selectGoEngine(enabled = true): void {
  process.env[engineVariable] = enabled ? goEngineName : jsEngineName;
}

function configuredBinary(environment: NodeJS.ProcessEnv, cwd = process.cwd()): { binary: string; absolute: string } {
  const configured = environment[binaryVariable];
  const binary =
    configured ??
    packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  return { binary, absolute: path.resolve(cwd, binary) };
}

function goEngineSelected(environment: NodeJS.ProcessEnv = process.env): boolean {
  const selected = environment[engineVariable];
  if (selected === jsEngineName) return false;
  if (selected === goEngineName) return true;
  if (selected) return false;
  const { binary, absolute } = configuredBinary(environment);
  return Boolean(binary) && fs.existsSync(absolute);
}

/** The engine a report names for a scan the JS planner runs: the Go engine when it scans the planned programs. */
function plannedScanEngine(): 'go' | 'js' {
  return goEngineSelected() ? goEngineName : jsEngineName;
}

function engineBinary(cwd = process.cwd()): string {
  const { binary, absolute } = configuredBinary(process.env, cwd);
  if (!binary || !fs.existsSync(absolute)) {
    throw new CliUsageError(
      `--engine go needs the Go engine binary at ${binary}. Build it with node scripts/go-engine/build.mjs, or set ${binaryVariable}.`,
    );
  }
  return absolute;
}

export { engineBinary, goEngineName, goEngineSelected, plannedScanEngine, selectGoEngine };
