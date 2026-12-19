// Finds the Go engine binary that npm installed for this machine, from the `@loadwise/engine-<platform>-<arch>` optional
// dependency of the loadwise package. Dependency-free on purpose: package-platforms.mjs imports the naming from here,
// and the CLI imports the lookup (move the file under lib/ and add types when wiring it in).
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const scope = '@loadwise';
const packagePrefix = 'engine-';
const binaryName = 'loadwise-engine';

/** `@loadwise/engine-linux-x64`, named after Node's `process.platform` and `process.arch`. */
function enginePackageName(platform, arch) {
  return `${scope}/${packagePrefix}${platform}-${arch}`;
}

/** The path of the executable inside a child package, relative to the package root. */
function engineBinaryRelativePath(platform) {
  return `bin/${binaryName}${platform === 'win32' ? '.exe' : ''}`;
}

function sha256Of(file) {
  return createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}

/**
 * The installed child binary for a platform, or undefined when none is installed (unsupported host, or optional
 * dependencies omitted), so the caller can fall back to the JavaScript engine or print its own hint.
 * Throws when a binary is present but is not the one the parent expects: wrong package version, or wrong SHA-256.
 *
 * @param {object} options
 * @param {string} options.fromPackageJson Absolute path of the loadwise package.json; resolution starts there so the
 *   scanned project, PATH and the working directory are never searched.
 * @param {string} [options.expectedVersion] The parent's version; the child must match it exactly.
 * @param {Record<string, string>} [options.expectedSha256] Parent's `loadwiseEngine.sha256`, keyed `<platform>-<arch>`.
 */
function resolvePlatformBinary({
  fromPackageJson,
  platform = process.platform,
  arch = process.arch,
  expectedVersion,
  expectedSha256,
}) {
  const name = enginePackageName(platform, arch);
  let packageJsonPath;
  try {
    packageJsonPath = createRequire(fromPackageJson).resolve(`${name}/package.json`);
  } catch (error) {
    if (error?.code === 'MODULE_NOT_FOUND') return undefined;
    throw error;
  }
  const manifest = JSON.parse(fs.readFileSync(packageJsonPath, 'utf8'));
  if (manifest.name !== name) throw new Error(`${packageJsonPath} is ${manifest.name}, expected ${name}.`);
  if (expectedVersion && manifest.version !== expectedVersion)
    throw new Error(`${name} is ${manifest.version} but loadwise ${expectedVersion} needs the same version.`);
  const root = path.dirname(packageJsonPath);
  const binary = path.join(root, engineBinaryRelativePath(platform));
  if (!fs.statSync(binary, { throwIfNoEntry: false })?.isFile()) return undefined;
  const expected = expectedSha256?.[`${platform}-${arch}`];
  if (expected && sha256Of(binary) !== expected)
    throw new Error(`${binary} does not match the SHA-256 pinned by loadwise.`);
  return binary;
}

export { binaryName, enginePackageName, engineBinaryRelativePath, resolvePlatformBinary, scope, sha256Of };
