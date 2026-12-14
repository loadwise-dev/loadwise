import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { attributeNamed } from '../../lib/accessibility/markup.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { checkCode } from '../../lib/performance/cli/cli-scan.js';
import { tempProject } from '../shared/temp-project.js';
import { checkTemplateFile } from './check-template-file.js';

const idReferenceRule = 'a11y-invalid-id-reference';
const svgNameRule = 'a11y-svg-image-missing-name';

function referenceFindings(body: string) {
  const page = `<!doctype html><html lang="en"><head><title>Order details</title></head><body>${body}</body></html>`;
  return checkTemplateFile('orders.html', page).filter(
    ({ ruleId }) => ruleId === idReferenceRule || ruleId === svgNameRule,
  );
}

function jsxNameFindings(markup: string) {
  const file = 'App.tsx';
  const source = `const view = ${markup};`;
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  return checkMarkup(jsxDocument(sourceFile, file)).filter(({ ruleId }) => ruleId === svgNameRule);
}

test('ID-reference findings are collected without a variadic append, including in the shared report', async (context) => {
  const push = Array.prototype.push;
  context.after(() => {
    Array.prototype.push = push;
  });
  Array.prototype.push = function (this: unknown[], ...entries: unknown[]) {
    const [entry] = entries;
    if (
      entries.length > 1 &&
      entry &&
      typeof entry === 'object' &&
      'ruleId' in entry &&
      entry.ruleId === idReferenceRule
    )
      throw new Error('ID-reference findings must be appended individually');
    return push.apply(this, entries);
  };
  assert.equal(referenceFindings('<p aria-describedby="shipping unavailable"></p>').length, 2);

  const project = tempProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, types: [] }, files: ['index.ts'] }),
    'index.ts': 'export const count = 1;\n',
    'page.html':
      '<html lang="en"><body><p aria-describedby="shipping"></p><p aria-describedby="unavailable"></p></body></html>',
    'loadwise.config.json': JSON.stringify({ rules: { [idReferenceRule]: 'off' } }),
  });
  const log = context.mock.method(console, 'log', () => undefined);
  context.mock.method(console, 'error', () => undefined);
  assert.equal(await checkCode(['-p', project, '--with', 'sec,a11y', '--json']), 0);
  const { accessibility, security } = JSON.parse(String(log.mock.calls.at(-1)?.arguments[0]));
  assert.equal(accessibility.code, 0);
  assert.deepEqual(JSON.parse(accessibility.stdout).findings, []);
  assert.equal(security.code, 0);
  assert.equal(JSON.parse(security.stdout).scannedFiles, 1);
});

test('static HTML can prove an ordinary missing or duplicate reference and an unnamed image', () => {
  const findings = referenceFindings(
    [
      '',
      '  <span id="shipping">Shipping</span>',
      '    <span id="shipping">Dispatch</span>',
      '    <p aria-describedby="shipping unavailable"></p>',
      '  <svg role="img"></svg>',
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [
      { ruleId: idReferenceRule, line: 4, column: 8 },
      { ruleId: idReferenceRule, line: 4, column: 8 },
      { ruleId: svgNameRule, line: 5, column: 3 },
    ],
  );
  assert.deepEqual(findings[0].related, [
    { file: 'orders.html', line: 2, column: 3 },
    { file: 'orders.html', line: 3, column: 5 },
  ]);
  assert.match(findings[1].message, /no matching ID/);
});

test('duplicate labelledby targets remain a possible SVG name source', () => {
  const labels = '<span id="name">Name</span><span id="name">Other</span>';
  for (const role of ['img', 'image']) {
    const findings = referenceFindings(`${labels}<svg role="${role}" aria-labelledby="name"></svg>`);
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      [idReferenceRule],
    );
  }
});

test('ambiguous references retain two precise target locations when many elements share the ID', () => {
  const count = 160;
  const targets = [
    '  <span id="shipping">Shipping</span>',
    '    <span id="shipping">Dispatch</span>',
    ...Array.from({ length: count - 2 }, () => '<span id="shipping">Delivery</span>'),
  ];
  const references = Array.from({ length: count }, () => '    <p aria-describedby="shipping"></p>');
  const findings = referenceFindings(['', ...targets, ...references].join('\n'));

  assert.equal(findings.length, count);
  for (const [index, entry] of findings.entries()) {
    assert.equal(entry.ruleId, idReferenceRule);
    assert.equal(entry.line, count + index + 2);
    assert.equal(entry.column, 8);
    assert.deepEqual(entry.related, [
      { file: 'orders.html', line: 2, column: 3 },
      { file: 'orders.html', line: 3, column: 5 },
    ]);
  }
});

test('complete documents with HTML character references do not imply broken references or missing SVG names', () => {
  for (const body of [
    '<span id="shipping&amp;delivery">Dispatch</span><svg role="img" aria-labelledby="shipping&#38;delivery"></svg>',
    '<span id="delivery">Dispatch</span><svg role="img" aria-labelledby="deli&#118;ery"></svg>',
    '<span id="delivery">Dispatch</span><svg role="img" aria-labelledby="deli&#x76;ery"></svg>',
    '<span id="\u00a0delivery">Dispatch</span><svg role="img" aria-labelledby="\u00a0delivery"></svg>',
  ])
    assert.deepEqual(referenceFindings(body), [], body);
});

test('image alternatives require a usable ARIA label when alt is absent', () => {
  const imageRule = 'a11y-img-missing-alt';
  const imageFindings = (name: string, source: string) =>
    checkTemplateFile(name, source).filter(({ ruleId }) => ruleId === imageRule);
  const document = [
    '<!doctype html><html lang="en"><head><title>Account</title></head><body>',
    '<p id="caption">Account statement</p>',
    '<img src="statement.png" aria-label=" ">',
    '<img src="statement.png" aria-labelledby=" ">',
    '<img src="statement.png" aria-labelledby="missing">',
    '<img src="statement.png" aria-label="Account statement">',
    '<img src="statement.png" aria-labelledby="missing caption">',
    '<img src="rule.png" alt="">',
    '<img src="rule.png" role="presentation" aria-label="">',
    '<input type="image" src="open.png" aria-labelledby="missing">',
    '<input type="image" src="open.png" title="Open statement">',
    '<input type="image" src="open.png" alt="Open statement">',
    '<label>Open statement <input type="image" src="open.png"></label>',
    '<img src="statement.png" aria-label="" title="Account statement">',
    '<img src="statement.png" aria-labelledby="missing" title="Account statement">',
    '</body></html>',
  ].join('\n');
  assert.deepEqual(
    imageFindings('statement.html', document).map(({ line }) => line),
    [3, 4, 5, 10],
  );
  assert.deepEqual(
    imageFindings('image-fragment.html', '<img src="statement.png" aria-labelledby="outer-caption">'),
    [],
  );
});

test('inline page events can establish media name references at runtime', () => {
  const findings = checkTemplateFile(
    'reports.html',
    [
      '<!doctype html><html lang="en"><head><title>Reports</title></head>',
      "<body onload=\"document.querySelector('.caption').id = 'caption'\">",
      '<p class="caption">Monthly reports</p>',
      '<img src="statement.png" aria-labelledby="caption">',
      '<iframe aria-labelledby="caption"></iframe>',
      '<img src="unnamed.png" aria-labelledby=" ">',
      '<iframe aria-labelledby=" "></iframe>',
      '</body></html>',
    ].join('\n'),
  ).filter(({ ruleId }) => ruleId === 'a11y-img-missing-alt' || ruleId === 'a11y-iframe-missing-title');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [6, 7],
  );
});

test('iframes require a usable accessible name or a label that may resolve at runtime', () => {
  const iframeNameRule = 'a11y-iframe-missing-title';
  const findings = checkTemplateFile(
    'reports.html',
    [
      '<!doctype html><html lang="en"><head><title>Reports</title></head><body>',
      '<span id="monthly">Monthly reports</span>',
      '<iframe aria-label=" "></iframe>',
      '<iframe aria-labelledby=" "></iframe>',
      '<iframe aria-labelledby="missing"></iframe>',
      '<iframe aria-label="Archived reports"></iframe>',
      '<iframe aria-labelledby="missing monthly"></iframe>',
      '<iframe aria-labelledby="missing" title="Annual reports"></iframe>',
      '</body></html>',
    ].join('\n'),
  ).filter(({ ruleId }) => ruleId === iframeNameRule);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [3, 4, 5],
  );

  const fragment = checkTemplateFile('report.html', '<iframe aria-labelledby="outer-heading"></iframe>');
  assert.equal(
    fragment.some(({ ruleId }) => ruleId === iframeNameRule),
    false,
  );
});

test('an SVG with a real name and incomplete document controls remain quiet', () => {
  assert.deepEqual(
    referenceFindings(
      '<span id="orders">Orders</span><svg role="img" aria-labelledby="orders"></svg>' +
        '<svg role="img"><title>Orders</title></svg><svg role="img" aria-label="Orders"></svg>',
    ),
    [],
  );
  assert.deepEqual(
    referenceFindings('<script src="runtime.js"></script><svg role="img" aria-labelledby="dynamic"></svg>'),
    [],
  );
});

test('SVG images require nonblank direct titles in HTML and JSX', () => {
  for (const title of ['', ' \n\t ']) {
    const svg = `<svg role="img"><title>${title}</title></svg>`;
    assert.deepEqual(
      referenceFindings(svg).map(({ ruleId }) => ruleId),
      [svgNameRule],
    );
  }
  assert.deepEqual(referenceFindings('<svg role="img"><title>{{ currentTitle }}</title></svg>'), []);

  for (const [title, named] of [
    ['<title />', false],
    ['<title></title>', false],
    ['<title>    </title>', false],
    ['<title>{" "}</title>', false],
    ['<title>Orders</title>', true],
    ['<title>{currentTitle}</title>', true],
  ] as const) {
    assert.equal(jsxNameFindings(`<svg role="img">${title}</svg>`).length, named ? 0 : 1, title);
  }
});

test('SVG visibility presentation attributes hide images only in SVG scope', () => {
  for (const value of ['hidden', 'collapse']) {
    assert.deepEqual(jsxNameFindings(`<svg role="img" visibility="${value}" />`), []);
    assert.deepEqual(jsxNameFindings(`<svg><g visibility="${value}"><svg role="img" /></g></svg>`), []);
    assert.equal(jsxNameFindings(`<div visibility="${value}"><svg role="img" /></div>`).length, 1);
  }
  assert.equal(jsxNameFindings('<svg role="img" visibility="visible" />').length, 1);
});

test('a nonblank title attribute names an SVG image', () => {
  assert.deepEqual(referenceFindings('<svg role="img" title="Company logo"></svg>'), []);
  assert.deepEqual(jsxNameFindings('<svg role="img" title={logoTitle} />'), []);
  assert.deepEqual(
    referenceFindings('<svg role="img" title=" "></svg>').map(({ ruleId }) => ruleId),
    [svgNameRule],
  );
});

test('SVG naming stays uncertain when a JSX prop can render the title', () => {
  assert.deepEqual(
    jsxNameFindings('<svg role="img" dangerouslySetInnerHTML={{ __html: "<title>Orders</title>" }} />'),
    [],
  );
  assert.equal(jsxNameFindings('<svg role="img" />').length, 1);
});

test('a bare JSX aria-hidden reads as true', () => {
  assert.deepEqual(
    jsxNameFindings(
      '<svg role="img" aria-hidden focusable="false" viewBox="0 0 16 16"><path d="M0 0h16v16H0z" /></svg>',
    ),
    [],
  );
  const file = 'App.tsx';
  const sourceFile = ts.createSourceFile(
    file,
    'const view = <div aria-hidden><button>Go</button></div>;',
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TSX,
  );
  assert.deepEqual(
    checkMarkup(jsxDocument(sourceFile, file)).map(({ ruleId }) => ruleId),
    ['a11y-aria-hidden-focus'],
  );
});

test('SVG naming stays uncertain when Vue can supply markup containing a title', () => {
  const vueFindings = (markup: string) =>
    checkTemplateFile('Orders.vue', `<template>${markup}</template>`).filter(({ ruleId }) => ruleId === svgNameRule);
  assert.deepEqual(vueFindings('<svg role="img" v-html="icon"></svg>'), []);
  assert.equal(vueFindings('<svg role="img"></svg>').length, 1);
});

test('the ARIA image role is read as img by the SVG name check', () => {
  assert.equal(referenceFindings('<svg role="image"></svg>').length, 1);
  assert.equal(jsxNameFindings('<svg role="image" />').length, 1);
  assert.deepEqual(referenceFindings('<svg role="image" aria-label="Order status"></svg>'), []);
});

test('SVG display suppression applies to the image and its SVG ancestors', () => {
  for (const markup of [
    '<svg role="img" display="none"></svg>',
    '<svg><g display="none"><svg role="img"></svg></g></svg>',
    '<svg display="none"><svg role="img"></svg></svg>',
    '<svg role="img" style="color: red; DISPLAY: none !important;"></svg>',
    '<div style="display:none"><svg role="img"></svg></div>',
  ]) {
    assert.deepEqual(referenceFindings(markup), [], markup);
    assert.deepEqual(jsxNameFindings(markup), [], markup);
  }
  for (const markup of [
    '<svg role="img" display="inline"></svg>',
    '<svg role="img" style="display:inline"></svg>',
    '<svg><g display="inline"><svg role="img"></svg></g></svg>',
    '<div display="none"><svg role="img"></svg></div>',
    '<svg><foreignObject><div display="none"><svg role="img"></svg></div></foreignObject></svg>',
  ]) {
    assert.equal(referenceFindings(markup).length, 1, markup);
  }
  assert.equal(jsxNameFindings('<svg role="img" display="inline" />').length, 1);
  assert.deepEqual(jsxNameFindings('<svg role="img" style={computedStyle} />'), []);
});

test('SVG checks defer comment-bearing inline styles and inspect shared styles once', () => {
  for (const markup of [
    '<svg role="img" style="/* decoration */ display:none"></svg>',
    '<div style="display: /* decoration */ none"><svg role="img"></svg></div>',
  ])
    assert.deepEqual(referenceFindings(markup), [], markup);

  const document = templateDocument(
    'page.html',
    '<div style="display:block"><svg role="img"></svg><svg role="img"></svg></div>',
    'html',
  );
  const style = attributeNamed(document.roots[0], 'style')?.value;
  assert.ok(style?.kind === 'static');
  let reads = 0;
  const text = style.text;
  Object.defineProperty(style, 'text', {
    get() {
      reads++;
      return text;
    },
  });
  assert.deepEqual(
    checkMarkup(document).map(({ ruleId }) => ruleId),
    [svgNameRule, svgNameRule],
  );
  assert.equal(reads, 1);
});

test('ID-reference findings do not repeat review reason text from the same source line', () => {
  const nextReason = 'A second review for a different part of the document';
  const findings = referenceFindings(
    `\n<!-- loadwise-reviewed ${idReferenceRule} -- These links are known to be populated later -->\n` +
      '<p aria-describedby="first second"></p><p aria-labelledby="third"></p>\n' +
      `<p aria-labelledby="fourth"></p> <!-- loadwise-reviewed ${idReferenceRule} -- ${nextReason} -->`,
  );
  assert.deepEqual(
    findings.map(({ contextualReason }) => contextualReason),
    [
      'Reviewed in source: These links are known to be populated later',
      'Reviewed in source at line 2.',
      'Reviewed in source at line 2.',
      `Reviewed in source: ${nextReason}`,
    ],
  );
});
