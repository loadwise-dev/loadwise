// Builds the Go scan engine into engine/bin.
//
//   node scripts/go-engine/build.mjs                 this platform; skipped with a note when Go is not installed
//   node scripts/go-engine/build.mjs --require       this platform; fails when Go is not installed (CI)
//   node scripts/go-engine/build.mjs --all           every release platform, into engine/bin/<platform>-<arch>/
//   node scripts/go-engine/build.mjs --target linux-arm64
//   node scripts/go-engine/build.mjs --unit <name>   link one porting unit only (go build -tags "lwonly lwonly_<name>")
//   node scripts/go-engine/build.mjs --out <file>    write this platform's binary elsewhere (an agent's own copy)
//
// The build is reproducible: no cgo, no VCS stamp, no build id and trimmed paths, so the same commit and Go version
// give the same bytes on any machine. LOADWISE_GO names the Go command when `go` is not on PATH.
import fs from 'node:fs';
import path from 'node:path';
import { binaryPath, engineRoot, goCommand, releaseBinaryPath, releaseTargets, run } from './common.mjs';

const pinScript = path.join(import.meta.dirname, 'pin.mjs');
const reproducibleFlags = ['-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid='];

function option(name) {
  const index = process.argv.indexOf(name);
  return index === -1 ? undefined : process.argv[index + 1];
}

function selectedTargets() {
  if (process.argv.includes('--all')) return releaseTargets;
  const named = option('--target');
  if (!named) return [{ platform: process.platform, arch: process.arch }];
  const target = releaseTargets.find(({ platform, arch }) => `${platform}-${arch}` === named);
  if (!target)
    throw new Error(
      `Unknown target ${named}. Known: ${releaseTargets.map((t) => `${t.platform}-${t.arch}`).join(', ')}`,
    );
  return [target];
}

/** A target named with --all or --target is a release build; the plain build is the binary this checkout scans with. */
function outputOf(target) {
  return target.goos ? releaseBinaryPath(target.platform, target.arch) : binaryPath();
}

function build(go, target, unit) {
  const output = option('--out') ? path.resolve(option('--out')) : outputOf(target);
  fs.mkdirSync(path.dirname(output), { recursive: true });
  const tags = unit ? ['-tags', `lwonly lwonly_${unit.replaceAll('-', '_')}`] : [];
  run(go, ['build', ...reproducibleFlags, ...tags, '-o', output, './cmd/loadwise-engine'], {
    cwd: engineRoot,
    env: {
      ...process.env,
      CGO_ENABLED: '0',
      GOFLAGS: '-mod=readonly',
      ...(target.goos && { GOOS: target.goos, GOARCH: target.goarch }),
    },
  });
  return output;
}

function main() {
  const go = goCommand();
  if (!go) {
    const message = 'Go is not installed, so the Go scan engine was not built (--engine go will be unavailable).';
    console.error((process.argv.includes('--require') ? 'Error: ' : 'Note: ') + message);
    if (process.argv.includes('--require')) process.exitCode = 1;
    return;
  }
  run(process.execPath, [pinScript]);
  const unit = option('--unit');
  for (const target of selectedTargets())
    console.error('built ' + path.relative(process.cwd(), build(go, target, unit)));
}

main();
