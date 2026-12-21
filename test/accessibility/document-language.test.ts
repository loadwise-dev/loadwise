import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import { documentLanguageReason } from '../../lib/accessibility/document-language.js';
import { checkTemplateFile } from './check-template-file.js';
import { withProgram } from '../performance/helpers.js';

function missingLanguageFindings(file: string, source: string) {
  return checkTemplateFile(file, source).filter(({ ruleId }) => ruleId === 'a11y-html-missing-lang');
}

test('early classic inline scripts setting document language mark missing-lang as contextual', () => {
  const page = (script: string, body = 'Hello') => `<html><head>${script}</head><body>${body}</body></html>`;
  const noted = [
    page("<script>document.documentElement.lang = 'en';</script>"),
    page("<script>document.documentElement.setAttribute('lang', 'fr-CA');</script>"),
    page("<script>const locale = 'fr-CA'; document.documentElement.lang = locale;</script>"),
    page("<script>let locale; locale = stored || 'de'; document.documentElement.lang = locale;</script>"),
    page("<script>(() => { document.documentElement.lang = 'es'; })();</script>"),
    page(
      `<script>(function () {
        var locale = new URLSearchParams(location.search).get('lng');
        if (!locale) { try { locale = localStorage.getItem('lng'); } catch (_) {} }
        if (!locale) locale = navigator.language || 'en-US';
        document.documentElement.lang = locale;
      })();</script>`,
    ),
    page(
      `<script>(function () {
        function ok() { return true; }
        if (!ok()) { window.location.href = '/not-compatible.html'; return; }
        var locale = navigator.language || 'en-US';
        document.documentElement.lang = locale;
      })();</script>`,
    ),
    page(
      `<script>(function () {
        function helper() { if (Math.random() > 0.5) return 'a'; return 'b'; }
        document.documentElement.lang = 'en';
      })();</script>`,
    ),
    '<html><body><script>document.documentElement.lang = "ja";</script>Hello</body></html>',
    '<html lang=""><head><script>document.documentElement.lang = "en";</script></head><body>Hello</body></html>',
  ];
  for (const source of noted) {
    const findings = missingLanguageFindings('index.html', source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].contextualReason, documentLanguageReason, source);
  }
});

test('inline language notes stay off for unproven, conditional, late, shadowed, or non-HTML writes', () => {
  const page = (script: string, body = 'Hello') => `<html><head>${script}</head><body>${body}</body></html>`;
  const silent = [
    ['index.html', '<html><head><title>Sample</title></head><body>Text</body></html>'],
    ['index.html', page("<script>const note = 'document.documentElement.lang = en';</script>")],
    ['index.html', page('<script>/* document.documentElement.lang = "en"; */</script>')],
    ['index.html', page('<script src="/lang.js"></script>')],
    ['index.html', page('<script type="module">document.documentElement.lang = "en";</script>')],
    ['index.html', page('<script type="application/json">{"lang":"en"}</script>')],
    ['index.html', page('<script defer>document.documentElement.lang = "en";</script>')],
    ['index.html', page('<script>(function () { return; document.documentElement.lang = "en"; })();</script>')],
    ['index.html', page('<script>if (ready) return; document.documentElement.lang = "en";</script>')],
    ['index.html', page('<script>if (ready) document.documentElement.lang = "en";</script>')],
    ['index.html', page('<script>const document = window; document.documentElement.lang = "en";</script>')],
    ['index.html', page('<script>document.documentElement.lang = stored;</script>')],
    ['index.html', page('<script>document.documentElement.lang = "english";</script>')],
    ['index.html', '<html><body>Hello<script>document.documentElement.lang = "en";</script></body></html>'],
    ['index.html', '<html></html><html><script>document.documentElement.lang = "en";</script></html>'],
    [
      'index.html',
      page("<script>let x = 'en'; if (ready) x = 'de'; else x = stored; document.documentElement.lang = x;</script>"),
    ],
    [
      'index.html',
      page(
        "<script>let x = 'en'; if (ready) { ready = false; x = stored; } document.documentElement.lang = x;</script>",
      ),
    ],
    [
      'index.html',
      page("<script>let x = 'en'; if (x = stored) ready = true; document.documentElement.lang = x;</script>"),
    ],
    [
      'index.html',
      page("<script>let x = 'en'; try { x = stored; } catch (error) {} document.documentElement.lang = x;</script>"),
    ],
    [
      'index.html',
      page("<script>let x = 'en'; for (const item of list) x = item; document.documentElement.lang = x;</script>"),
    ],
    ['index.html', page("<script>let x = 'en'; for (x of list) {} document.documentElement.lang = x;</script>")],
    [
      'index.html',
      page("<script>let x = 'en'; switch (mode) { case 1: x = stored; } document.documentElement.lang = x;</script>"),
    ],
    ['index.html', page("<script>let x = 'en'; x += suffix; document.documentElement.lang = x;</script>")],
    ['index.html', page("<script>let x = 'en'; x++; document.documentElement.lang = x;</script>")],
    ['index.html', page("<script>let x = 'en'; [x] = list; document.documentElement.lang = x;</script>")],
    ['index.html', page("<script>let x = 'en'; ({ x } = options); document.documentElement.lang = x;</script>")],
    ['index.html', page("<script>var x = 'en'; var { x } = options; document.documentElement.lang = x;</script>")],
    [
      'index.html',
      page("<script>let x = 'en'; function load() { x = stored; } load(); document.documentElement.lang = x;</script>"),
    ],
    [
      'index.html',
      page("<script>let x = 'en'; (() => { x = stored; })(); document.documentElement.lang = x;</script>"),
    ],
    [
      'index.html',
      page("<script>const x = 'en'; (function (x) { document.documentElement.lang = x; })(stored);</script>"),
    ],
    [
      'App.vue',
      '<template><html><head><script>document.documentElement.lang = "en";</script></head></html></template>',
    ],
  ] as const;
  for (const [file, source] of silent) {
    const findings = missingLanguageFindings(file, source);
    assert.ok(findings.length >= 1, source);
    assert.equal(
      findings.every(({ contextualReason }) => contextualReason !== documentLanguageReason),
      true,
      source,
    );
  }
  const fixture = missingLanguageFindings(
    'test/fixtures/page.html',
    page("<script>document.documentElement.lang = 'en';</script>"),
  );
  assert.equal(fixture.length, 1);
  assert.equal(fixture[0].contextualReason, 'HTML fixture for tests; verify whether this document is served to users.');
  assert.deepEqual(
    checkTemplateFile(
      'index.html',
      '<html lang="english"><head><script>document.documentElement.lang = "en";</script></head></html>',
    ).map(({ ruleId }) => ruleId),
    ['a11y-html-invalid-lang'],
  );
});

test('JSX html without lang does not take the inline HTML language note', () => {
  withProgram(
    '',
    {
      'Page.tsx':
        'export const page = <html><head><script>document.documentElement.lang = "en";</script></head><body>Hello</body></html>;',
    },
    (program) => {
      const file = program.getSourceFiles?.().find((entry) => path.basename(entry.fileName) === 'Page.tsx');
      assert.ok(file);
      const findings = analyzeFile(program, file).filter(({ ruleId }) => ruleId === 'a11y-html-missing-lang');
      assert.equal(findings.length, 1);
      assert.equal(findings[0].contextualReason, undefined);
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});
