// One minimal sample per accessibility fix builder.
import type { FixVerificationCase } from '../../fix-verification-cases.js';

const buttonInForm = [
  'export function SaveForm() {',
  '  return (',
  '    <form>',
  '      <button onClick={() => undefined}>Save draft</button>',
  '    </form>',
  '  );',
  '}',
  '',
].join('\n');

const viewportHtml = '<head><meta name="viewport" content="width=device-width, user-scalable=no"></head>\n';

const accessibilityCases: FixVerificationCase[] = [
  {
    ruleId: 'a11y-button-missing-type',
    files: { 'package.json': JSON.stringify({ private: true, type: 'module' }), 'SaveForm.tsx': buttonInForm },
  },
  {
    ruleId: 'a11y-viewport-zoom-disabled',
    files: { 'index.html': viewportHtml },
  },
  {
    ruleId: 'a11y-invalid-aria',
    files: { 'App.tsx': 'export const view = <div aria-lable="Name" />;\n' },
  },
  {
    ruleId: 'a11y-html-invalid-lang',
    files: { 'index.html': '<html lang="en_US"><body>Hello</body></html>\n' },
  },
];

export { accessibilityCases };
