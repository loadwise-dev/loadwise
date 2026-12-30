// Keep the finish-data loader hooks separate from normal registry imports.
import { execFileSync } from 'node:child_process';
import { parseArgs } from 'node:util';

const { values } = parseArgs({ options: { check: { type: 'boolean' } } });
const flags = values.check ? ['--check'] : [];
const generatorTimeoutMs = 5 * 60_000;
for (const generator of ['scripts/go-engine/finish-data.mjs', 'engine/internal/plan/lwconfig/gen_registry.mjs']) {
  execFileSync(process.execPath, [generator, ...flags], {
    stdio: 'inherit',
    windowsHide: true,
    timeout: generatorTimeoutMs,
  });
}
