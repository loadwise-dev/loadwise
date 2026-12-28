// Development builds record the checkout they compiled. This is a test warning only, never a release pin.
import fs from 'node:fs';
import path from 'node:path';
import { binaryPath, repositoryRoot } from './common.mjs';
import { engineSourceDigest } from './release-pins.mjs';

function stampFile(binary) {
  return path.join(path.dirname(binary), '.build-stamp.json');
}

function binaryMetadata(binary) {
  const { size, mtimeMs, ctimeMs } = fs.statSync(binary);
  return { size, mtimeMs, ctimeMs };
}

export function writeBuildStamp(binary, source) {
  const stamp = { source, ...binaryMetadata(binary) };
  fs.writeFileSync(stampFile(binary), JSON.stringify(stamp) + '\n');
}

export function buildStampProblem(root = repositoryRoot, binary = binaryPath()) {
  if (!fs.existsSync(binary)) return;
  try {
    const stamp = JSON.parse(fs.readFileSync(stampFile(binary), 'utf8'));
    const { size, mtimeMs, ctimeMs } = binaryMetadata(binary);
    if (stamp.size !== size || stamp.mtimeMs !== mtimeMs || stamp.ctimeMs !== ctimeMs)
      return 'the local engine binary changed since the last build';
    if (stamp.source !== engineSourceDigest(root)) return 'engine sources changed since the last local build';
  } catch {
    return 'the local engine build could not be verified';
  }
}
