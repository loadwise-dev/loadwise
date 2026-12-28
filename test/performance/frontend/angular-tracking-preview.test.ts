import assert from 'node:assert/strict';
import test from 'node:test';
import { scanProject } from '../cli/scan-project.js';

test('the Angular trackBy method takes a name that no class member or template reference uses', (context) => {
  const template = '<input #trackListItem2><li *ngFor="let item of items" [id]="item.kind"></li>';
  const { findings } = scanProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', experimentalDecorators: true, types: [] },
      include: ['widget.ts'],
    }),
    'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
    'widget.ts': [
      "import { Component } from '@angular/core';",
      `@Component({ template: '${template}' })`,
      'export class Widget {',
      '  items: { kind: string }[] = [];',
      "  'trackListItem' = 0;",
      "  ['trackListItem3'] = 1;",
      '}',
    ].join('\n'),
  });
  const finding = findings.find(({ ruleId }) => ruleId === 'angular-ngfor-missing-trackby');
  assert.ok(finding?.fix?.requiresReview);
  const after = finding.fix.changes.map((change) => change.after).join('\n');
  assert.match(after, /trackBy: trackListItem4/);
  assert.match(after, /trackListItem4\(_index: number, item: \{ readonly kind: string \}\)/);
});
