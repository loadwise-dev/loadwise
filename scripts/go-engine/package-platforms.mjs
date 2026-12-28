// Writes the per-platform npm packages (esbuild style) that carry the Go engine, from binaries built by build.mjs.
//
//   node scripts/go-engine/build.mjs --require --all
//   node scripts/go-engine/package-platforms.mjs [--version <v>] [--out <folder>] [--allow-missing]
//
// Output (default out/go-engine-npm, gitignored): one folder per target holding package.json, the binary, README.md,
// Loadwise's LICENSE and THIRD-PARTY-NOTICES.txt for what is compiled into that binary, plus engine-pins.json with the `optionalDependencies` and `loadwiseEngine.sha256` entries the parent
// package.json needs. Run `npm pack --ignore-scripts` in each folder on Linux or macOS so the executable keeps mode 0755.
// --allow-missing skips missing binaries only. Every package must include the license and the notices.
// A build of a release tag also fails unless the binaries are the ones engine/release-pins.json names.
import fs from 'node:fs';
import path from 'node:path';
import { releaseBinaryPath, releaseTargets, repositoryRoot } from './common.mjs';
import { engineNotices } from './notices.mjs';
import { enginePackageName, engineBinaryRelativePath, sha256Of } from './platform-binary.mjs';
import { releasePinsProblem } from './release-pins.mjs';

const executableMode = 0o755;
const noticesName = 'THIRD-PARTY-NOTICES.txt';

function option(name) {
  const index = process.argv.indexOf(name);
  return index === -1 ? undefined : process.argv[index + 1];
}

function readJson(file) {
  return JSON.parse(fs.readFileSync(file, 'utf8'));
}

function writeJson(file, value) {
  fs.writeFileSync(file, JSON.stringify(value, null, 2) + '\n');
}

function readme(name, platform, arch) {
  return [
    `# ${name}`,
    '',
    `The Loadwise Go scan engine for ${platform} ${arch}. Install \`loadwise\`, not this package: it lists this one as an optional dependency and picks the matching build for the machine.`,
    '',
  ].join('\n');
}

function isFile(file) {
  return fs.statSync(file, { throwIfNoEntry: false })?.isFile();
}

function readLicense() {
  const file = path.join(repositoryRoot, 'LICENSE');
  const contents = isFile(file) ? fs.readFileSync(file) : undefined;
  if (!contents?.length)
    throw new Error(`Missing or empty required attribution file ${file}. Restore it from the matching checkout.`);
  return contents;
}

function writeChild(outRoot, rootManifest, version, { target, license, notices }) {
  const { platform, arch } = target;
  const key = `${platform}-${arch}`;
  const source = releaseBinaryPath(platform, arch);
  const name = enginePackageName(platform, arch);
  const folder = path.join(outRoot, key);
  const binaryRelative = engineBinaryRelativePath(platform);
  fs.mkdirSync(path.join(folder, 'bin'), { recursive: true });
  const destination = path.join(folder, binaryRelative);
  fs.copyFileSync(source, destination);
  fs.chmodSync(destination, executableMode);
  fs.writeFileSync(path.join(folder, 'LICENSE'), license);
  fs.writeFileSync(path.join(folder, noticesName), notices);
  fs.writeFileSync(path.join(folder, 'README.md'), readme(name, platform, arch));
  writeJson(path.join(folder, 'package.json'), {
    name,
    version,
    description: `Loadwise Go scan engine for ${platform} ${arch}`,
    os: [platform],
    cpu: [arch],
    files: [binaryRelative, 'README.md', 'LICENSE', noticesName],
    license: rootManifest.license,
    repository: rootManifest.repository,
    homepage: rootManifest.homepage,
    bugs: rootManifest.bugs,
    preferUnplugged: true,
    publishConfig: { access: 'public' },
  });
  return { key, name, sha256: sha256Of(destination) };
}

/** The committed pins are what the Action at this tag accepts, so a release must not ship other binaries. */
function requireReleasePins(version, targets) {
  const built = Object.fromEntries(
    targets.map(({ platform, arch }) => [`${platform}-${arch}`, sha256Of(releaseBinaryPath(platform, arch))]),
  );
  const problem = releasePinsProblem(version, built);
  if (problem)
    throw new Error(
      `${problem}. Write it with scripts/go-engine/release-pins.mjs from this commit's engine-pins.json before tagging.`,
    );
}

function main() {
  const rootManifest = readJson(path.join(repositoryRoot, 'package.json'));
  const version = option('--version') ?? rootManifest.version;
  const outRoot = path.resolve(option('--out') ?? path.join(repositoryRoot, 'out', 'go-engine-npm'));
  const allowMissing = process.argv.includes('--allow-missing');
  const available = [];
  const missing = [];
  for (const target of releaseTargets) {
    if (isFile(releaseBinaryPath(target.platform, target.arch))) available.push(target);
    else missing.push(`${target.platform}-${target.arch}`);
  }
  if (missing.length > 0 && !allowMissing)
    throw new Error(`No built binary for ${missing.join(', ')}. Run node scripts/go-engine/build.mjs --require --all.`);
  // Gathered for every target before the old output goes, so a missing licence text leaves it intact.
  const contents = available.map((target) => ({
    target,
    license: readLicense(),
    notices: engineNotices(releaseBinaryPath(target.platform, target.arch)),
  }));
  if (process.env.GITHUB_REF_TYPE === 'tag') requireReleasePins(version, available);

  const isPreviousOutput = fs.existsSync(path.join(outRoot, 'engine-pins.json'));
  if (fs.existsSync(outRoot) && fs.readdirSync(outRoot).length > 0 && !isPreviousOutput)
    throw new Error(`${outRoot} is not empty and is not a previous package-platforms output; refusing to clear it.`);
  fs.rmSync(outRoot, { recursive: true, force: true });
  fs.mkdirSync(outRoot, { recursive: true });

  const written = contents.map((content) => writeChild(outRoot, rootManifest, version, content));
  writeJson(path.join(outRoot, 'engine-pins.json'), {
    optionalDependencies: Object.fromEntries(written.map(({ name }) => [name, version])),
    loadwiseEngine: { sha256: Object.fromEntries(written.map(({ key, sha256 }) => [key, sha256])) },
  });
  for (const { key, sha256 } of written) console.error(`packaged ${key} ${sha256}`);
  if (missing.length > 0) console.error(`skipped (no binary): ${missing.join(', ')}`);
}

main();
