import path from 'node:path';
import ts from 'typescript';

// A config whose root files hold more source than this cannot be analysed as one program inside a
// 6 GB heap (n8n: 162 MB of source), so its roots are split into several programs.
const defaultBatchSourceBytes = 24 * 1024 * 1024;

// Internal tuning knob, like LOADWISE_TAINT_CALL_HOPS; tests lower it to force batching.
function batchSourceBytes(): number {
  const configured = Number(process.env.LOADWISE_BATCH_SOURCE_BYTES);
  return Number.isFinite(configured) && configured > 0 ? configured : defaultBatchSourceBytes;
}

interface BatchPlanInput {
  inputs: readonly string[];
  sizeOf(file: string): number;
  /** The nearest package.json directory of a file, so a package's files stay together. */
  packageOf(file: string): string;
  limit: number;
  /** Bytes of non-batch roots retained in every batch program (declarations, out-of-scope, fact files). */
  retainedBytes?: number;
}

const projectFactPatterns: readonly RegExp[] = [
  /['"](?:express-rate-limit|rate-limiter-flexible|express-slow-down|@fastify\/rate-limit|fastify-rate-limit|hono-rate-limiter|@nestjs\/throttler)['"]/,
  /['"](?:helmet|@fastify\/helmet|fastify-helmet|koa-helmet|lusca)(?:\/[^'"]*)?['"]/,
  /x-content-type-options|strict-transport-security/i,
  /['"]express-async-(?:errors|handler)['"]/,
  /\bValidationPipe\b/,
  /\b_id\s*:\s*(?:\{[^{}]*\btype\s*:\s*)?(?:(?:mongoose\.)?(?:Schema\.Types\.)?String\b|['"]String['"])/,
  /\b(?:toJSON|toObject)\s*:|\.set\(\s*['"](?:toJSON|toObject)['"]|\bmethods\.(?:toJSON|toObject)\b/,
  /\b(?:bootstrapApplication|provideZonelessChangeDetection|provideExperimentalZonelessChangeDetection|provideZoneChangeDetection)\b/,
];

function isProjectFactFile(file: string, readFile: (filename: string) => string | undefined): boolean {
  const text = readFile(file);
  return text !== undefined && projectFactPatterns.some((pattern) => pattern.test(text));
}

// Splits `inputs` into consecutive batches so each batch plus `retainedBytes` fits within `limit`.
// Files are grouped by package directory (sorted), so cross-file facts inside a package mostly stay
// inside one batch; a package larger than the budget is cut along its sorted file order. A single
// input is never split from itself, and input under the budget stays one batch.
function planBatches({ inputs, sizeOf, packageOf, limit, retainedBytes = 0 }: BatchPlanInput): string[][] {
  const sizes = new Map(inputs.map((file) => [file, sizeOf(file)]));
  let total = 0;
  for (const size of sizes.values()) total += size;
  if (total + retainedBytes <= limit) return [[...inputs]];
  const batchLimit = Math.max(1, Math.floor(limit / 4), limit - retainedBytes);

  const byPackage = new Map<string, string[]>();
  for (const file of inputs) {
    const directory = packageOf(file);
    const group = byPackage.get(directory);
    if (group) group.push(file);
    else byPackage.set(directory, [file]);
  }
  const batches: string[][] = [];
  let current: string[] = [];
  let currentBytes = 0;
  const flush = () => {
    if (current.length) batches.push(current);
    current = [];
    currentBytes = 0;
  };
  const add = (file: string) => {
    const size = sizes.get(file) ?? 0;
    if (current.length && currentBytes + size > batchLimit) flush();
    current.push(file);
    currentBytes += size;
  };
  const compare = (left: string, right: string) => (left < right ? -1 : left > right ? 1 : 0);
  for (const directory of [...byPackage.keys()].sort(compare)) {
    const group = byPackage.get(directory) ?? [];
    let groupBytes = 0;
    for (const file of group) groupBytes += sizes.get(file) ?? 0;
    // A package that fits whole starts a fresh batch rather than straddling two.
    if (groupBytes <= batchLimit && currentBytes + groupBytes > batchLimit) flush();
    for (const file of group.sort(compare)) add(file);
  }
  flush();
  return batches;
}

// Resolves each file's nearest package directory, remembering directories already seen.
function packageDirectoryFinder(fileExists: (filename: string) => boolean): (file: string) => string {
  const known = new Map<string, string>();
  const find = (directory: string): string => {
    const cached = known.get(directory);
    if (cached !== undefined) return cached;
    const parent = path.dirname(directory);
    const found = fileExists(path.join(directory, 'package.json')) || parent === directory ? directory : find(parent);
    known.set(directory, found);
    return found;
  };
  return (file) => find(path.dirname(path.resolve(file)));
}

// The roots of one batch's program: every root that is not an analysed input (declarations, files
// outside scope), any project-wide fact files, plus this batch's inputs.
function batchRoots(
  roots: readonly string[],
  allInputs: ReadonlySet<string>,
  batch: ReadonlySet<string>,
  retainedFacts?: ReadonlySet<string>,
): string[] {
  return roots.filter((file) => !allInputs.has(file) || batch.has(file) || Boolean(retainedFacts?.has(file)));
}

function sourceBytes(file: string): number {
  return ts.sys.getFileSize?.(file) ?? 0;
}

interface ConfigBatchPlanInput {
  roots: readonly string[];
  inputs: readonly string[];
  allInputs: ReadonlySet<string>;
  configName: string;
  packageOf(file: string): string;
  readFile(filename: string): string | undefined;
  sizeOf?(file: string): number;
  limit?: number;
  retainedBytes?: number;
}

function planConfigBatches({
  roots,
  inputs,
  allInputs,
  configName,
  packageOf,
  readFile,
  sizeOf = sourceBytes,
  limit = batchSourceBytes(),
  retainedBytes: extraRetainedBytes,
}: ConfigBatchPlanInput): {
  batches: string[][];
  retainedFacts: Set<string>;
  notes: string[];
} {
  const retainedFacts = new Set<string>();
  let inputBytes = 0;
  let nonInputBytes = 0;
  for (const file of roots) {
    const bytes = sizeOf(file);
    if (allInputs.has(file)) inputBytes += bytes;
    else nonInputBytes += bytes;
  }
  if (inputBytes + nonInputBytes > limit) {
    for (const file of inputs) {
      if (isProjectFactFile(file, readFile)) retainedFacts.add(file);
    }
  }
  let retainedBytes = extraRetainedBytes ?? nonInputBytes;
  for (const file of retainedFacts) retainedBytes += sizeOf(file);
  const batches = planBatches({
    inputs,
    sizeOf,
    packageOf,
    limit,
    retainedBytes,
  });
  const batchLimit = Math.max(1, Math.floor(limit / 4), limit - retainedBytes);
  const notes: string[] = [];
  if (batches.length > 1) {
    notes.push(
      `Note: ${configName}: analysed in ${batches.length} batches to fit memory; cross-file findings between batches may be missing.`,
    );
    if (retainedBytes + batchLimit > limit) {
      const retainedMb = (retainedBytes / (1024 * 1024)).toFixed(1);
      const limitMb = (limit / (1024 * 1024)).toFixed(1);
      notes.push(
        `Note: ${configName}: retained declarations and project-wide roots (${retainedMb} MB) exceed the ${limitMb} MB batch budget; memory use may exceed the target.`,
      );
    }
  }
  return { batches, retainedFacts, notes };
}

export { batchRoots, batchSourceBytes, packageDirectoryFinder, planConfigBatches };
