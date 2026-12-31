// Compares the engine inside each rebuilt VSIX with the engine package a release publishes. The editor workflow builds
// its own engines, so a build that stops being reproducible would ship an editor whose engine nobody published.
// Usage: node scripts/go-engine/check-vsix-engines.mjs <vsix folder> <engine tarball folder> <version>
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { releaseTargets } from './common.mjs';
import { enginePackageName, engineBinaryRelativePath } from './platform-binary.mjs';

const largestBinaryBytes = 512 * 1024 * 1024;

function commandOutput(command, args) {
  return execFileSync(command, args, { maxBuffer: largestBinaryBytes, windowsHide: true });
}

const archiveReaders = {
  vsix: (archive, entry) => commandOutput('unzip', ['-p', archive, entry]),
  tarball: (archive, entry) => commandOutput('tar', ['-xzOf', archive, entry]),
};

const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex');

/** One line per target whose VSIX does not carry the published engine. */
function vsixEngineProblems(vsixFolder, tarballFolder, version, readers = archiveReaders) {
  const problems = [];
  for (const { platform, arch } of releaseTargets) {
    const target = `${platform}-${arch}`;
    const binary = engineBinaryRelativePath(platform);
    const vsix = `loadwise-${version}-${target}.vsix`;
    const tarball = `loadwise-engine-${target}-${version}.tgz`;
    try {
      const packaged = sha256(
        readers.vsix(
          path.join(vsixFolder, vsix),
          `extension/server/node_modules/${enginePackageName(platform, arch)}/${binary}`,
        ),
      );
      const published = sha256(readers.tarball(path.join(tarballFolder, tarball), `package/${binary}`));
      if (packaged !== published)
        problems.push(`${vsix} carries an engine with SHA-256 ${packaged}, and ${tarball} publishes ${published}`);
    } catch (error) {
      problems.push(`Cannot compare ${vsix} with ${tarball}: ${error.message}`);
    }
  }
  return problems;
}

export { vsixEngineProblems };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [vsixFolder, tarballFolder, version] = process.argv.slice(2);
  if (!version) throw new Error('Usage: check-vsix-engines.mjs <vsix folder> <engine tarball folder> <version>');
  const problems = vsixEngineProblems(vsixFolder, tarballFolder, version);
  for (const problem of problems) console.error(problem);
  if (problems.length) process.exitCode = 1;
  else console.error(`All ${releaseTargets.length} VSIX engines match the published engine packages.`);
}
