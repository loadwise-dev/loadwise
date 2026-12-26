import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

/** `name` is loadwise, or one of the engine packages it is published after. */
export function verifyNpmRelease(version, commit, registry, artifact, name = 'loadwise') {
  if (registry?.name !== name || registry.version !== version) {
    throw new Error(`The approved npm version is not ${name}@${version}.`);
  }
  if (registry.gitHead && registry.gitHead !== commit) {
    throw new Error('npm reports a different commit from the verified release run.');
  }
  const expected = 'sha512-' + createHash('sha512').update(artifact).digest('base64');
  if (registry.dist?.integrity !== expected) {
    throw new Error('The approved npm package has a different integrity hash from the verified tarball.');
  }
  return expected;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [version, commit, registryFile, tarball, name] = process.argv.slice(2);
  if (!/^[0-9a-f]{40}$/.test(commit)) throw new Error('The verified release commit must be a 40-digit SHA.');
  const integrity = verifyNpmRelease(
    version,
    commit,
    JSON.parse(fs.readFileSync(registryFile, 'utf8')),
    fs.readFileSync(tarball),
    name,
  );
  if (process.env.GITHUB_OUTPUT)
    fs.appendFileSync(process.env.GITHUB_OUTPUT, `commit=${commit}\nintegrity=${integrity}\n`);
}
