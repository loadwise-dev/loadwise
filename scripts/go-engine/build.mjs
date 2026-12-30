// Builds the Go scan engine into engine/bin.
//
//   node scripts/go-engine/build.mjs                 this platform; skipped with a note when Go is not installed
//   node scripts/go-engine/build.mjs --require       this platform; fails when Go is not installed (CI)
//   node scripts/go-engine/build.mjs --all           every release platform, into engine/bin/<platform>-<arch>/
//   node scripts/go-engine/build.mjs --target linux-arm64
//   node scripts/go-engine/build.mjs --unit <name>   link one porting unit only (go build -tags "lwonly lwonly_<name>")
//   node scripts/go-engine/build.mjs --unit <name> --with <name>,<name>   link those units next to it
//   node scripts/go-engine/build.mjs --out <file>    write this platform's binary elsewhere (an agent's own copy)
//   node scripts/go-engine/build.mjs --no-pgo        compile without the CPU profile
//
// The build is reproducible: no cgo, no VCS stamp, no build id and trimmed paths, so the same commit and Go version
// give the same bytes on any machine. LOADWISE_GO names the Go command when `go` is not on PATH. The PostgreSQL parser's
// WASM is embedded from node_modules/libpg-query after a hash check against engine/libpg-query.pin.json.
//
// Release and plain builds use profile-guided optimization (https://go.dev/doc/pgo) with the committed CPU profile
// engine/cmd/loadwise-engine/default.pgo, which scripts/go-engine/pgo-profile.mjs regenerates. The profile changes only
// how the compiler inlines and lays out code, never what the engine outputs. --unit builds skip it: they link a subset
// of the engine and PGO makes each compile slower and larger.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { writeBuildStamp } from './build-stamp.mjs';
import { engineSourceDigest } from './release-pins.mjs';
import {
  binaryPath,
  embedLibpgQuery,
  engineRoot,
  goCommand,
  releaseBinaryPath,
  releaseTargets,
  run,
} from './common.mjs';

const pinScript = path.join(import.meta.dirname, 'pin.mjs');
const reproducibleFlags = ['-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid='];
const pgoProfile = path.join(engineRoot, 'cmd', 'loadwise-engine', 'default.pgo');

function selectedTargets({ all, target: named }) {
  if (all) return releaseTargets;
  if (named === undefined) return [{ platform: process.platform, arch: process.arch }];
  const target = releaseTargets.find(({ platform, arch }) => `${platform}-${arch}` === named);
  if (!target)
    throw new Error(
      `Unknown target ${named}. Known: ${releaseTargets.map((t) => `${t.platform}-${t.arch}`).join(', ')}`,
    );
  return [target];
}

export function buildOptions(args) {
  const { values } = parseArgs({
    args,
    options: {
      require: { type: 'boolean' },
      all: { type: 'boolean' },
      target: { type: 'string' },
      unit: { type: 'string' },
      with: { type: 'string' },
      out: { type: 'string' },
      'no-pgo': { type: 'boolean' },
    },
  });
  if (values.all && values.target !== undefined) throw new Error('Choose either --all or --target.');
  if (values.all && values.out !== undefined) throw new Error('--out cannot name one binary for --all targets.');
  if (values.out !== undefined && !values.out.trim()) throw new Error('--out requires a file path.');
  if (values.with !== undefined && values.unit === undefined) throw new Error('--with requires --unit.');
  const units =
    values.unit === undefined ? [] : [values.unit, ...(values.with?.split(',') ?? [])].map((unit) => unit.trim());
  if (units.includes('')) throw new Error('--unit and --with require nonempty unit names.');
  return {
    targets: selectedTargets(values),
    required: Boolean(values.require),
    units,
    output: values.out && path.resolve(values.out),
    pgo: !values['no-pgo'] && units.length === 0,
  };
}

/** A target named with --all or --target is a release build; the plain build is the binary this checkout scans with. */
function outputOf(target) {
  return target.goos ? releaseBinaryPath(target.platform, target.arch) : binaryPath();
}

/** The build tags that link only the named units: `lwonly` leaves every unit out, `lwonly_<unit>` puts one back. */
function unitTags(units) {
  return ['-tags', ['lwonly', ...units.map((unit) => `lwonly_${unit.replaceAll('-', '_')}`)].join(' ')];
}

const unitBuildParallelism = 2;
// A soft heap target per compiler process for --unit builds: cold builds of typescript-go packages otherwise reach
// several GB each, and many agents compiling at once exhausted the machine.
const unitBuildMemoryLimit = '1536MiB';

function build(go, target, options) {
  const { units } = options;
  const output = options.output ?? outputOf(target);
  fs.mkdirSync(path.dirname(output), { recursive: true });
  const tags = units.length > 0 ? unitTags(units) : [];
  // A --unit build is a porting agent's development binary, and dozens of those agents build at once: two parallel
  // compiles each keeps the machine within memory. Release builds keep Go's default parallelism.
  const parallelism = units.length > 0 ? ['-p', String(unitBuildParallelism)] : [];
  // Named explicitly rather than left to Go's -pgo=auto, so --no-pgo and --unit builds really go without it.
  const usePgo = options.pgo && fs.existsSync(pgoProfile);
  const pgo = `-pgo=${usePgo ? pgoProfile : 'off'}`;
  // Take the snapshot before compiling so edits during the build still show up as stale.
  const source = output === binaryPath() && !units.length ? engineSourceDigest() : undefined;
  run(go, ['build', ...parallelism, ...reproducibleFlags, pgo, ...tags, '-o', output, './cmd/loadwise-engine'], {
    cwd: engineRoot,
    env: {
      ...process.env,
      CGO_ENABLED: '0',
      GOFLAGS: '-mod=readonly',
      ...(units.length > 0 && { GOMEMLIMIT: unitBuildMemoryLimit }),
      ...(target.goos && { GOOS: target.goos, GOARCH: target.goarch }),
    },
  });
  if (source) writeBuildStamp(output, source);
  return output;
}

function main() {
  const options = buildOptions(process.argv.slice(2));
  const go = goCommand();
  if (!go) {
    const message =
      'Go is not installed, so the Go scan engine was not built (loadwise cannot scan from this checkout).';
    console.error((options.required ? 'Error: ' : 'Note: ') + message);
    if (options.required) process.exitCode = 1;
    return;
  }
  run(process.execPath, [pinScript]);
  embedLibpgQuery();
  for (const target of options.targets)
    console.error('built ' + path.relative(process.cwd(), build(go, target, options)));
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) main();
