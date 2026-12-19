// Writes the per-platform npm packages (esbuild style) that carry the Go engine, from binaries built by build.mjs.
//
//   node scripts/go-engine/build.mjs --require --all
//   node scripts/go-engine/package-platforms.mjs [--version <v>] [--out <folder>] [--allow-missing]
//
// Output (default out/go-engine-npm, gitignored): one folder per target holding package.json, the binary, README.md and
// the licenses, plus engine-pins.json with the `optionalDependencies` and `loadwiseEngine.sha256` entries the parent
// package.json needs. Run `npm pack --ignore-scripts` in each folder on Linux or macOS so the executable keeps mode 0755.
// Fails when a target's binary is missing unless --allow-missing is given (then that target is skipped, and listed).
import fs from 'node:fs';
import path from 'node:path';
import { engineRoot, releaseBinaryPath, releaseTargets, repositoryRoot } from './common.mjs';
import { enginePackageName, engineBinaryRelativePath, sha256Of } from './platform-binary.mjs';

const executableMode = 0o755;
const compilerLicenseFiles = ['LICENSE', 'NOTICE.txt'];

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

/** Licenses that must travel with the binary: Loadwise's own and the linked typescript-go compiler's, when fetched. */
function licenseFiles() {
  const compiler = path.join(engineRoot, '.typescript-go');
  const candidates = [
    { from: path.join(repositoryRoot, 'LICENSE'), to: 'LICENSE' },
    ...compilerLicenseFiles.map((file) => ({
      from: path.join(compiler, file),
      to: file === 'LICENSE' ? 'TYPESCRIPT-GO-LICENSE' : 'TYPESCRIPT-GO-NOTICE.txt',
    })),
  ];
  return candidates.filter(({ from }) => fs.existsSync(from));
}

function writeChild(outRoot, rootManifest, version, target, licenses) {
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
  for (const { from, to } of licenses) fs.copyFileSync(from, path.join(folder, to));
  fs.writeFileSync(path.join(folder, 'README.md'), readme(name, platform, arch));
  writeJson(path.join(folder, 'package.json'), {
    name,
    version,
    description: `Loadwise Go scan engine for ${platform} ${arch}`,
    os: [platform],
    cpu: [arch],
    files: [binaryRelative, 'README.md', ...licenses.map(({ to }) => to)],
    license: rootManifest.license,
    repository: rootManifest.repository,
    homepage: rootManifest.homepage,
    bugs: rootManifest.bugs,
    preferUnplugged: true,
    publishConfig: { access: 'public' },
  });
  return { key, name, sha256: sha256Of(destination) };
}

function main() {
  const rootManifest = readJson(path.join(repositoryRoot, 'package.json'));
  const version = option('--version') ?? rootManifest.version;
  const outRoot = path.resolve(option('--out') ?? path.join(repositoryRoot, 'out', 'go-engine-npm'));
  const allowMissing = process.argv.includes('--allow-missing');
  const licenses = licenseFiles();
  const isPreviousOutput = fs.existsSync(path.join(outRoot, 'engine-pins.json'));
  if (fs.existsSync(outRoot) && fs.readdirSync(outRoot).length > 0 && !isPreviousOutput)
    throw new Error(`${outRoot} is not empty and is not a previous package-platforms output; refusing to clear it.`);
  fs.rmSync(outRoot, { recursive: true, force: true });
  fs.mkdirSync(outRoot, { recursive: true });

  const written = [];
  const missing = [];
  for (const target of releaseTargets) {
    if (!fs.existsSync(releaseBinaryPath(target.platform, target.arch))) {
      missing.push(`${target.platform}-${target.arch}`);
      continue;
    }
    written.push(writeChild(outRoot, rootManifest, version, target, licenses));
  }
  if (missing.length > 0 && !allowMissing)
    throw new Error(`No built binary for ${missing.join(', ')}. Run node scripts/go-engine/build.mjs --require --all.`);

  writeJson(path.join(outRoot, 'engine-pins.json'), {
    optionalDependencies: Object.fromEntries(written.map(({ name }) => [name, version])),
    loadwiseEngine: { sha256: Object.fromEntries(written.map(({ key, sha256 }) => [key, sha256])) },
  });
  for (const { key, sha256 } of written) console.error(`packaged ${key} ${sha256}`);
  if (missing.length > 0) console.error(`skipped (no binary): ${missing.join(', ')}`);
}

main();
