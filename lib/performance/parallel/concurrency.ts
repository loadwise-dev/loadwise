import { AsyncLocalStorage } from 'node:async_hooks';
import os from 'node:os';

/** How many worker threads scan a checker's programs: `off` scans them one after another on the main thread. */
type ConcurrencySetting = 'off' | 'auto' | number;

const concurrencyVariable = 'LOADWISE_CONCURRENCY';
// The cores and memory a parent such as `check` leaves to one checker, as JSON `{ "cores": n, "memoryBytes": n }`.
const budgetVariable = 'LOADWISE_CONCURRENCY_BUDGET';
const megabyte = 1024 * 1024;
// A worker loads TypeScript, the analyzers and the bundled lib files before its first program.
const workerBaseBytes = 384 * megabyte;
// Measured on n8n's batches (about 20 MB of root source each, 3 GB of heap each): roots pull in their imports and
// declarations, so a program takes about this many heap bytes per byte of root source text.
const heapBytesPerSourceByte = 150;
// The Go engine shares parsed files between programs and has no per-thread runtime to load, so a program that runs
// beside others adds little: on Twenty with every rule running (122 MB of root sources, 4 batches of 25 MB), the
// peak live heap was 2.5 GB with 1 worker, 2.7 GB with 4 and 2.9 GB with 17, about 80 MB more per large program.
// These charge a 25 MB program 264 MB.
const goJobBaseBytes = 64 * megabyte;
const goHeapBytesPerSourceByte = 8;
// Leave room for the main thread, the operating system and the other checkers `check` runs beside this one.
const freeMemoryShare = 0.6;
// Starting a thread costs about a second of loading; two programs this small finish sooner on the main thread.
const minimumParallelSourceBytes = 2 * megabyte;

function parseConcurrency(value: string | undefined): ConcurrencySetting | undefined {
  if (value === undefined || value === '') return undefined;
  if (value === 'off' || value === 'auto') return value;
  if (/^[1-9]\d*$/.test(value)) return Number(value);
  throw new Error(`--concurrency must be off, auto or a positive whole number (got ${value}).`);
}

/** The setting `--concurrency` or LOADWISE_CONCURRENCY chose; programs run in parallel unless it says `off`. */
function configuredConcurrency(environment: NodeJS.ProcessEnv = process.env): ConcurrencySetting {
  return parseConcurrency(environment[concurrencyVariable]) ?? 'auto';
}

interface MachineResources {
  cpus: number;
  freeMemoryBytes: number;
}

function positiveNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : undefined;
}

function inheritedBudget(environment: NodeJS.ProcessEnv): Partial<MachineResources> {
  const text = environment[budgetVariable];
  if (!text) return {};
  try {
    const budget: unknown = JSON.parse(text);
    if (typeof budget !== 'object' || budget === null) return {};
    return {
      cpus: positiveNumber(Reflect.get(budget, 'cores')),
      freeMemoryBytes: positiveNumber(Reflect.get(budget, 'memoryBytes')),
    };
  } catch {
    // A malformed budget leaves this checker the machine's own measure.
    return {};
  }
}

// `availableMemory` honours a container's memory limit (cgroups) where Node can read one; free memory alone does not.
function availableMemoryBytes(): number {
  const free = os.freemem();
  const available = process.availableMemory?.();
  return available !== undefined && available > 0 ? Math.min(free, available) : free;
}

/** This checker's cores and memory: the machine's, within any share its parent process gave it. */
function machineResources(environment: NodeJS.ProcessEnv = process.env): MachineResources {
  const budget = inheritedBudget(environment);
  const cpus = os.availableParallelism();
  const freeMemoryBytes = availableMemoryBytes();
  return {
    cpus: Math.min(cpus, budget.cpus ?? cpus),
    freeMemoryBytes: Math.min(freeMemoryBytes, budget.freeMemoryBytes ?? freeMemoryBytes),
  };
}

/** One child's share when `children` checkers that build programs run side by side. */
function childBudget(children: number, resources: MachineResources = machineResources()): string {
  const share = Math.max(1, children);
  return JSON.stringify({
    cores: Math.max(1, Math.floor(resources.cpus / share)),
    memoryBytes: Math.floor(resources.freeMemoryBytes / share),
  });
}

const childBudgets = new AsyncLocalStorage<string>();

/** Runs `start` so every checker it spawns gets an equal share of this process's cores and memory. */
function withChildBudget<Result>(children: number, start: () => Result): Result {
  return childBudgets.run(childBudget(children), start);
}

/** The environment a spawned checker needs to stay within its share. */
function childBudgetEnvironment(): Record<string, string> {
  const budget = childBudgets.getStore();
  return budget === undefined ? {} : { [budgetVariable]: budget };
}

function estimatedWorkerBytes(largestSourceBytes: number): number {
  return workerBaseBytes + largestSourceBytes * heapBytesPerSourceByte;
}

function estimatedGoJobBytes(sourceBytes: number): number {
  return goJobBaseBytes + sourceBytes * goHeapBytesPerSourceByte;
}

// Go runs the jobs in one process, where a goroutine starts for free and parsed files are shared, so `auto` may use
// every core this checker has, but no more workers than it takes to run the other jobs beside the largest: the scan
// cannot finish before the largest job, and extra workers slow it on shared or efficiency cores (Twenty with every
// rule, 17 jobs on a 6+8-core CPU: 57 s with 4 workers, 62 s with 17). Charge the biggest programs that could run
// together, including every copy of a program whose reported inputs are divided among independent checkers.
function goWorkerCount(
  setting: ConcurrencySetting,
  memorySourceBytes: readonly number[],
  resources: MachineResources = machineResources(),
): number {
  if (setting === 'off') return 1;
  const sizes = [...memorySourceBytes].sort((left, right) => right - left);
  const total = sizes.reduce((sum, bytes) => sum + bytes, 0);
  const alongsideLargest = sizes[0] ? Math.ceil(total / sizes[0]) : sizes.length;
  const coreLimit = typeof setting === 'number' ? setting : Math.min(resources.cpus, alongsideLargest);
  let remaining = resources.freeMemoryBytes * freeMemoryShare;
  let count = 0;
  for (const bytes of sizes) {
    remaining -= estimatedGoJobBytes(bytes);
    if (remaining < 0 || count >= coreLimit) break;
    count++;
  }
  return Math.max(1, count);
}

/**
 * The worker count for programs whose root sources weigh `sourceBytes`, or 0 to keep the serial scan. `auto` follows
 * ESLint's `--concurrency auto`: half the cores, never more workers than programs, and here also no more than free
 * memory holds when every worker builds a program as large as the largest one.
 */
function workerCount(
  setting: ConcurrencySetting,
  sourceBytes: readonly number[],
  resources: MachineResources = machineResources(),
): number {
  if (setting === 'off' || sourceBytes.length < 2) return 0;
  if (typeof setting === 'number') return setting < 2 ? 0 : Math.min(setting, sourceBytes.length);
  const bySize = [...sourceBytes].sort((left, right) => right - left);
  // The largest program bounds the wall time; parallel work only pays when the others are worth a thread.
  const parallelBytes = bySize.slice(1).reduce((total, bytes) => total + bytes, 0);
  if (parallelBytes < minimumParallelSourceBytes) return 0;
  const byCores = Math.max(1, Math.floor(resources.cpus / 2));
  const byMemory = Math.floor((resources.freeMemoryBytes * freeMemoryShare) / estimatedWorkerBytes(bySize[0]));
  const count = Math.min(byCores, byMemory, sourceBytes.length);
  return count < 2 ? 0 : count;
}

export {
  budgetVariable,
  childBudget,
  childBudgetEnvironment,
  concurrencyVariable,
  configuredConcurrency,
  goWorkerCount,
  machineResources,
  parseConcurrency,
  withChildBudget,
  workerCount,
};
export type { ConcurrencySetting, MachineResources };
