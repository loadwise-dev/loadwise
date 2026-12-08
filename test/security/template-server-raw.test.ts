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
    '  a(href=link,',
    '  p !{sanitize("}")} and !{user.name}',
    '  if label == "!{user.name}"',
    '  each item in ["!{x}"]',
  ];
  assert.deepEqual(reportedLines('views/profile.pug', lines), [2, 4, 15, 16, 17, 19]);
  assert.deepEqual(reportedLines('views/profile.jade', lines), [2, 4, 15, 16, 17, 19]);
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
