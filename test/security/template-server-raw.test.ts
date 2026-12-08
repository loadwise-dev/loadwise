import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import { checkComponentMarkup } from '../../lib/security/files/component-markup.js';
import { tempProject } from '../shared/temp-project.js';

function reportedLines(file: string, lines: readonly string[]): number[] {
  const { findings } = checkComponentMarkup(file, lines.join('\n'));
  assert.ok(
    findings.every(({ ruleId, contextualReason }) => ruleId === 'template-raw-html-binding' && contextualReason),
  );
  return findings.map(({ line }) => line);
}

test('ejs raw output is reported, while escaped output, layouts, includes and sanitizers stay quiet', () => {
  const lines = [
    '<p><%- user.bio %></p>',
    '<p><%= user.bio %></p>',
    "<%- include('partials/header', { user }) %>",
    '<%- body %>',
    '<%- DOMPurify.sanitize(user.bio) %>',
    "<%- 'static notice' %>",
    '<%# <%- user.bio %> %>',
    '<%%- user.bio %>',
    "<%- block('head').toString() %>",
    '<div><%- marked(post.text) -%></div>',
  ];
  assert.deepEqual(reportedLines('views/profile.ejs', lines), [1, 10]);
});

test('eta reports the raw prefix, not the whitespace-trim marker', () => {
  const lines = [
    '<p><%~ it.bio %></p>',
    '<p><%= it.bio %></p>',
    '<%- it.bio %>',
    '<%~ it.body %>',
    '<%~ include("./header", it) %>',
    '<%~ await includeAsync("./footer", it) %>',
    '<%_~ it.notes _%>',
    '<%/* <%~ it.bio %> */%>',
    '<%= "<%~ it.bio %>" %>',
    '<% const marker = `<%~ ${it.bio} %>` %>',
  ];
  assert.deepEqual(reportedLines('views/profile.eta', lines), [1, 7]);
});

test('Handlebars and Mustache triple-stash and ampersand tags are reported outside comments and raw blocks', () => {
  const handlebars = [
    '<p>{{{user.bio}}}</p>',
    '<p>{{user.bio}}</p>',
    '{{{body}}}',
    '{{{_sections.head}}}',
    '{{!-- {{{user.bio}}} --}}',
    '\\{{{user.bio}}}',
    '{{{{raw}}}} {{{user.bio}}} {{{{/raw}}}}',
    '<p>{{{~ markdown post.text ~}}}</p>',
    '<p>{{& user.bio}}</p>',
    '{{{sanitize user.bio}}}',
    '{{{(sanitize user.bio)}}}',
    '{{{block "head"}}}',
    `{{{"it's static"}}}`,
    '\\{{= not a delimiter change in Handlebars',
    '<p>{{{user.notes}}}</p>',
  ];
  assert.deepEqual(reportedLines('views/profile.hbs', handlebars), [1, 8, 9, 15]);
  assert.deepEqual(reportedLines('views/profile.handlebars', handlebars), [1, 8, 9, 15]);
  // Mustache has no helpers, raw blocks or backslash escapes, so these are plain raw lookups there.
  const mustache = [
    '<p>{{{bio}}}</p>',
    '<p>{{& bio}}</p>',
    '<p>{{bio}}</p>',
    '{{! {{{bio}}} }}',
    '{{{body}}}',
    '{{{sanitize}}}',
    '{{{_sections.head}}}',
    '\\{{{bio}}}',
    '{{{{bio}}}}',
    '{{=<% %>=}}',
    '<%{bio}%>',
    '{{{bio}}}',
  ];
  assert.deepEqual(reportedLines('templates/profile.mustache', mustache), [1, 2, 6, 7, 8, 9]);
});

test('Nunjucks reports the safe filter, but not layout content, sanitizing filters or raw blocks', () => {
  const lines = [
    '<p>{{ user.bio | safe }}</p>',
    '<p>{{ user.bio }}</p>',
    '{{ content | safe }}',
    '{{ user.bio | sanitize | safe }}',
    '{# {{ user.bio | safe }} #}',
    '{% raw %}{{ user.bio | safe }}{% endraw %}',
    '<p>{{- post.html | safe | truncate(200) -}}</p>',
    '{{ user.safeName }}',
    '{{ "use | safe in templates" }}',
    '{{ user.bio | sanitize | striptags(true) | safe }}',
    '{{ content | trim | safe }}',
    '{{ user.bio | escape | safe }}',
    '{{ user.bio | e | safe }}',
  ];
  assert.deepEqual(reportedLines('views/profile.njk', lines), [1, 7]);
});

test('Pug reports unescaped code and interpolation, not escaped forms, code lines or comments', () => {
  const lines = [
    'div',
    '  p!= user.bio',
    '  p= user.bio',
    '  p Hello !{user.name}',
    '  p Hello #{user.name}',
    '  p Hello \\!{user.name}',
    '  if user.role != "admin"',
    '    a(href=url, title!=label) Profile',
    '  //- p!= user.bio',
    '    p!= user.notes',
    '  -',
    '    const text = "!{user.bio}"',
    '  != body',
    "  != partial('footer')",
    '  div.card(class="x")!= card.html',
    '  a(href=linkFor(user), title="(x")!= user.bio',
    '  a(href=linkFor(user)) Hello !{user.name}',
    '  a(href=link, data-x=")")',
    '  p !{sanitize("}")} and !{user.name}',
    '  if label == "!{user.name}"',
    '  each item in ["!{x}"]',
  ];
  // Pug has no `body` layout local, so `!= body` is reviewed there.
  assert.deepEqual(reportedLines('views/profile.pug', lines), [2, 4, 13, 15, 16, 17, 19]);
  assert.deepEqual(reportedLines('views/profile.jade', lines), [2, 4, 15, 16, 17, 19]);
});

test('Handlebars reads tags in order, so comments, raw blocks and quoted helper arguments hide tag-shaped text', () => {
  const lines = [
    '{{!-- {{{{raw}}}} --}}',
    '<p>{{{user.bio}}}</p>',
    '<p>{{user.name}}</p>',
    '{{t "{{{user.bio}}}"}}',
    "{{link 'a }} b' url}}",
    '<p>{{{user.notes}}}</p>',
    '{{{format "}}}" user.html}}}',
    '{{~{user.html}~}}',
    '\\\\{{{user.html}}}',
    '{{{{raw}}}} {{{user.bio}}} {{{{/raw}}}} {{& user.bio}}',
  ];
  assert.deepEqual(reportedLines('views/page.hbs', lines), [2, 6, 7, 8, 9, 10]);
});

test('Handlebars keeps nested raw text literal and stops at a mismatched outer close', () => {
  const nested = [
    '{{{{outer}}}}',
    '  {{{{inner}}}} sample text {{{{/inner}}}}',
    '  {{{literalLabel}}}',
    '{{{{/outer}}}}',
    '{{{label}}}',
  ];
  assert.deepEqual(reportedLines('views/page.hbs', nested), [5]);
  assert.deepEqual(reportedLines('views/page.hbs', ['{{{{outer}}}} sample text {{{{/other}}}}', '{{{label}}}']), []);
});

test('Nunjucks skips statement and comment bodies and reads quoted closers as strings', () => {
  const lines = [
    '{% set note = "{{ user.bio | safe }}" %}',
    '{{ "}}" ~ user.bio | safe }}',
    '{% if user %}{{ user.bio | safe }}{% endif %}',
    '{{ user.bio | replace("}}", "") | safe }}',
    '{% verbatim %}{{ user.bio | safe }}{% endverbatim %}',
    '{#- {{ user.bio | safe }} -#}',
    '{%- raw -%}{{ user.bio | safe }}{%- endraw -%}',
  ];
  assert.deepEqual(reportedLines('views/page.njk', lines), [2, 3, 4]);
});

test('Pug follows attribute lists over lines, block expansion, text blocks and buffered comments', () => {
  const lines = [
    'div',
    '  a(',
    '    href=url,',
    '    title="x"',
    '  )!= user.bio',
    '  div(class=`a ${b ? "(" : ""}`)!= user.html',
    '  li: span: a(href=url)!= item.label',
    '  script.',
    '    p!= user.bio',
    '    var data = !{ json };',
    '  // !{literalLabel}',
    '    p!= user.bio',
    '    !{ user.bio }',
    '  //- hidden',
    '    !{ user.bio }',
    '  :markdown-it',
    '    !{ user.bio }',
    '  != body',
    '  != content',
    '  p.lead.',
    '    Hello !{user.name}',
  ];
  assert.deepEqual(reportedLines('views/page.pug', lines), [5, 6, 7, 10, 13, 18, 21]);
  // Express 2 Jade layouts rendered the page as `body`.
  assert.deepEqual(reportedLines('views/page.jade', lines), [5, 6, 7, 10, 13, 21]);
  assert.deepEqual(reportedLines('views/crlf.pug', ['div\r', '  p!= user.bio\r', '  p Hi !{user.name}\r']), [2, 3]);
});

test('malformed templates with many unclosed markers are read in linear time', { timeout: 10_000 }, () => {
  const repeated = 150_000;
  for (const [file, text] of [
    ['views/a.ejs', '<%- x '.repeat(repeated)],
    ['views/a.ejs', '<%# x '.repeat(repeated)],
    ['views/a.eta', '<%~ x '.repeat(repeated)],
    ['views/a.eta', '<%/* x '.repeat(repeated)],
    ['views/a.hbs', '{{! x '.repeat(repeated)],
    ['views/a.hbs', '{{{{raw}}}} x '.repeat(repeated)],
    ['views/a.mustache', '{{! x '.repeat(repeated)],
    ['views/a.njk', '{{ x | safe '.repeat(repeated)],
    ['views/a.njk', '{# x '.repeat(repeated)],
    ['views/a.njk', '{% raw %} x '.repeat(repeated)],
    ['views/a.pug', 'p ' + '!{ x '.repeat(repeated)],
    ['views/b.pug', 'p ' + '!{ "x '.repeat(repeated)],
    ['views/c.pug', 'a(\n' + 'p!= x\n'.repeat(repeated)],
    ['views/b.hbs', '{{t "x}} '.repeat(repeated)],
    ['views/c.hbs', '{{{ x } '.repeat(repeated)],
    ['views/b.njk', '{% if "x %} '.repeat(repeated)],
  ]) {
    assert.deepEqual(checkComponentMarkup(file, text).findings, [], file);
  }
});

test('server templates are scanned as project files with reported positions', (context) => {
  const root = tempProject(context, {
    'views/profile.ejs': '<h1>Profile</h1>\n  <p><%- user.bio %></p>\n',
    'views/layout.hbs': '<main>{{{body}}}</main>\n',
    'views/page.html': '<p>{{{bio}}}</p>\n',
  });
  const findings = scanProjectFiles([root]).findings.filter(({ ruleId }) => ruleId === 'template-raw-html-binding');
  assert.deepEqual(
    findings.map(({ file, line, column }) => [path.basename(file ?? ''), line, column]),
    [['profile.ejs', 2, 6]],
  );
});

test('an oversized server template is skipped with a template note', (context) => {
  const root = tempProject(context, { 'views/big.ejs': `<p><%- user.bio %></p>${' '.repeat(1 << 20)}` });
  const scan = scanProjectFiles([root]);
  assert.deepEqual(
    scan.skippedFiles?.map(({ reason }) => reason),
    ['Template exceeds the 1 MiB analysis limit.'],
  );
  assert.deepEqual(scan.findings, []);
});
