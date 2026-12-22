import assert from 'node:assert/strict';
import test from 'node:test';
import { scanProject } from '../cli/scan-project.js';

const blockingScript = '<html><head><script src="app.js"></script></head><body></body></html>';

test('the perf scan reads Vue and Svelte components and HTML app shells only', (context) => {
  const { findings } = scanProject(context, {
    'package.json': '{}',
    'src/App.vue': '<template><span v-for="item of items" /></template>',
    'src/routes/+page.svelte': '{#each tags as tag}<input value={tag.name} />{/each}',
    'index.html': blockingScript,
    'src/app.html': blockingScript,
    'templates/app.html': blockingScript,
    'src/app/orders.component.html': '<li *ngFor="let item of items">{{ item }}</li>',
  });
  assert.deepEqual([...new Set(findings.map(({ file }) => file?.replaceAll('\\', '/')))].sort(), [
    'index.html',
    'src/App.vue',
    'src/app.html',
    'src/routes/+page.svelte',
  ]);
});
