/** How many programs the engine scans at once: `off` scans them one after another. */
type ConcurrencySetting = 'off' | 'auto' | number;

const concurrencyVariable = 'LOADWISE_CONCURRENCY';

function parseConcurrency(value: string | undefined): ConcurrencySetting | undefined {
  if (value === undefined || value === '') return undefined;
  if (value === 'off' || value === 'auto') return value;
  if (/^[1-9]\d*$/.test(value)) return Number(value);
  throw new Error(`--concurrency must be off, auto or a positive whole number (got ${value}).`);
}

export { concurrencyVariable, parseConcurrency };
