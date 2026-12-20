// Writes the expected values of the Go tests from the TypeScript in dist/: node generate.mjs <worktree> <corpus>.
// Run `npm run build` first. parity.json holds hand-written inputs with their results; corpus.json holds the results for
// files of the corpus repositories, keyed by their path below the corpus folder (the Go test skips them without it).
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [worktree, corpus] = process.argv.slice(2);
const load = (name) => import(pathToFileURL(path.join(worktree, 'dist/lib/security/files', name)).href);
const { parseHcl } = await load('hcl.js');
const { parseJsonValue } = await load('json-nodes.js');
const { checkServerTemplateMarkup, isServerTemplateFile } = await load('server-template-markup.js');
const secret = await load('secret-values.js');
const dynamic = await load('dockerfile-dynamic-base.js');
const project = await load('project-files.js');

// `end` is a stray key of the TS blocks (the spread of the parsed body), not part of the HclBlock interface.
const canonical = (value) =>
  JSON.stringify(value, (key, member) => {
    if (key === 'end' && typeof member === 'number') return undefined;
    if (typeof member === 'number' && Number.isNaN(member)) return 'NaN';
    if (member instanceof Map) return [...member.entries()];
    if (member && typeof member === 'object' && !Array.isArray(member))
      return Object.fromEntries(Object.entries(member).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
    return member;
  });
const plain = (value) => {
  const text = JSON.stringify(value, (key, member) => (member instanceof Map ? [...member.entries()] : member));
  return text === undefined ? null : text;
};

const hclInputs = [
  'resource "aws_s3_bucket" "b" {\n  bucket = "name"\n  acl = "public-read"\n  versioning { enabled = true }\n}\n',
  'locals {\n  é = "ünï"  # 😀 comment\n  list = ["a", "b${var.x}", var.y, 1, -2.5, true]\n}\n',
  'resource "x" "y" {\r\n  policy = <<-EOT\r\n  {"a": "${var.b}"}\r\n  EOT\r\n  other = <<EOF\nplain\nEOF\n  after = "q\\"uote\\n\\u00e9"\n}\r\n',
  'resource "a" "b" {\n  name = "a$${b}c%%{d}"\n  t = "x${"nested ${"deep"}"}y"\n  u = "unterminated\n  v = 1e\n  w = 1.2.3\n}\n',
  '/* block\n comment */ resource "a" {\n a = [\n "x", # c\n "y",\n]\n b = [f(1), var.x ? 1 : 2, "z"]\n c = [[1,2],[3]]\n}\n// tail',
  'a { b { c { d = 1 } } }\nx = y\nbad line here\n}\n}\nresource "r" { k = 1 }',
  'resource "r" "n" { a = "é😀" \n b = <<EOT\nline é\nEOT\n c = "😀x" }\n',
  'a = <<EOT\nno end',
  'a = <<EOT   \r\nbody\r\nEOT\r\nb = <<-X\n  y\n  X\nc = <<1x\n',
  'x = [1,\n',
  'y = [',
  `${'a {'.repeat(40)}${'}'.repeat(40)}`,
  `x = ${'['.repeat(40)}1${']'.repeat(40)}\n`,
  'block "l1" "l2" l3 { a = true\n a = false }\n',
];
const hclCases = hclInputs.map((input) => ({ input, expected: canonical(parseHcl(input)) }));

const jsonInputs = [
  '{"a": "x", "b": ["y", {"c": "z"}], "d": 1, "e": null}',
  '{\n  // comment\n  "a": "é😀", /* c */ "b": \'single\',\n  "a": "dup"\n}\n',
  '[1, "two", {"three": "3"}]',
  '"just a string"',
  '',
  '{"a": ',
  '{"a" "b"}',
  '{a: "ident", "b": true}',
  '{"x": {"y": {"z": "deep"}}} trailing',
  `${'['.repeat(70)}${']'.repeat(70)}`,
  `${'['.repeat(60)}"s"${']'.repeat(60)}`,
  '{"// not a comment": "// still not", "k": "/* x */"}',
  '{"a": "line\\nbreak", "b": "\\u00e9"}',
  '\ufeff{"a": "bom"}',
  '{"é": "x", "k":\r\n"crlf"}',
  '{"a": "\u2028", "b": "after"}',
];
const jsonCases = jsonInputs.map((input) => ({ input, expected: canonical(parseJsonValue('x.json', input)) }));

const templateInputs = [
  ['a.ejs', 'Hello <%- user.name %> and <%= safe %> <%# <%- hidden %> %> <%- body %> <%- include("x") %> <%-"lit"%>'],
  ['a.ejs', 'é <%-  é  -%>\n😀 <%- a;%>\n<%- unclosed'],
  ['a.eta', '<%~ it.x %> <%~ it.body %> <%= it.y %> <%/* <%~ c %> */%> <%~ "a%>b" %> <%~ sanitize(x) %>'],
  ['a.eta', 'é <%~ foo _%>\n<%~ unterminated "string'],
  ['a.hbs', '{{{raw}}} {{& amp }} {{{ body }}} {{!-- {{{c}}} --}} {{! {{{d}}} }} \\{{{esc}}} {{{{raw}}}} {{{x}}} {{{{/raw}}}} {{{ (sanitize v) }}} {{{ "q" }}}'],
  ['a.handlebars', '{{{a}}}\n é {{~{b}~}} {{~& c ~}} {{{partial "x"}}} {{{{r}}}} unclosed {{{x}'],
  ['a.hbs', '{{{{a}}}} {{{{b}}}} {{{{/b}}}} {{{{/a}}}} {{{z}}} {{{ h "}}}" }}}'],
  ['a.mustache', '{{{raw}}} {{&amp}} {{! {{{c}}} }} {{{body}}} {{=<% %>=}} {{{later}}}'],
  ['a.njk', '{{ a | safe }} {{ b | sanitize | safe }} {{ "x" | safe }} {# {{ c | safe }} #} {% raw %}{{ d | safe }}{% endraw %} {{ e|escape|safe }} {{ f }} {{ "a|b" | safe }} {{ g | safe '],
  ['a.nunjucks', '{% verbatim %}{{ a | safe }}{% endverbatim %} {{ é | safe }} {% if "}}" %}{{ x | safe }}{% endif %} {% raw %} unclosed'],
  ['a.pug', 'div!= foo\np text !{bar} and !{baz}\n  span!= nested\n// comment !{c}\n//- hidden !{h}\ntag: span!= block\n- code !{x}\nscript.\n  var a = !{b}\nli(a="!{x}")!= y\nbody!= body\nif !{x}\n'],
  ['a.jade', 'p!= content\ndiv(class="a",\n  title="b")!= multi\n| plain !{x}\ndiv. \n  !{inside}\n  é !{é}\n'],
  ['a.pug', 'p!= \np!=  é😀 \np(unclosed'],
  ['a.txt', '<%- not a template %>'],
  ['.ejs', '<%- x %>'],
  ['A.EJS', '<%- x %>'],
];
const templateCases = templateInputs.map(([file, input]) => ({
  file,
  input,
  isTemplate: isServerTemplateFile(file),
  expected: plain(checkServerTemplateMarkup('template-raw-html-binding', file, input)),
}));

const keys = ['SECRET', 'jwt_secret2', 'NEXT_PUBLIC_API_KEY', 'API_KEY', 'api-key-name', 'MY_PASS', 'DB_PASSWORD_FILE', 'TOKEN_TTL', 'PRIVATE_KEY', 'KEY_PRIVATE', 'x', '', 'PASS_', 'ß_TOKEN', 'APIKEY', 'db.password', 'ACCESS_KEY_ID', 'VITE_SECRET'];
const values = ['changeme', 'password', 'abcdefgh', 'Zx9$kP2mQ7vLw4Rt', 'aB3dE5gH7jK9mN1pQ3rS5tU7vW9xY1z', '${SECRET}', 'op://vault/item', '/etc/ssl/key.pem', '/a+b=', 'x'.repeat(30), 'abcdefghijklmnopqrstuvwxyz', '0123456789abcdef0123456789abcdef', 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6', 'test1234', 'devpass', 'DEMOxxx', 'xxxxxxxx12345', '', '        ', 'ghp_aB3dE5gH7jK9mN1pQ3rS5tU7vW9xY1zA2B3C', 'AKIAIOSFODNN7EXAMPLE', 'é😀éééééééé', 'my_key', 'MY-KEY-value', 'your-key-here', 'sk_' + 'live_' + 'abcdefghijklmnopqrstuvwx', 'TODO replace me', 'Qw3rTy9uIo5pAs7dFg1hJk3lZx5cVb7nM9', '<token>', 'readable text value here'];
const urls = ['postgres://user:pass@localhost:5432/db', 'postgres://postgres:postgres@db/x', 'redis://:x@h', 'https://u:Zx9kP2mQ7vLw4RtAbc@example.com/p', 'mysql://root:root@127.0.0.1/db', 'http://user:${PASS}@host', 'amqp://a:a@[::1]:5672', 'not a url', 'postgres://u:S3cr3tS3cr3tS3cr3tS3cr3t@remote', 'ftp://anon:anon@LOCALHOST/x', ' https://a:b@c.d '];
const secretCases = {
  isSecretKey: keys.map((key) => [key, secret.isSecretKey(key)]),
  isDefaultPassword: values.map((value) => [value, secret.isDefaultPassword(value)]),
  isPlaceholderValue: values.flatMap((value) => ['', 'my_key', 'MY-KEY'].map((key) => [value, key, secret.isPlaceholderValue(value, key)])),
  isStrongTemplateSecret: values.flatMap((value) => ['', 'my_key'].map((key) => [value, key, secret.isStrongTemplateSecret(value, key)])),
  urlCredentials: urls.flatMap((url) => [false, true].map((strong) => [url, strong, plain(secret.urlCredentials(url, strong))])),
  redactedValueNote: values.map((value) => [value, secret.redactedValueNote(value)]),
  withheldPrefix: secret.withheldPrefix,
};

const instructions = [
  { line: 1, name: 'ARG', args: 'SCOPE=prod VERSION="1.2" TAG=\'x y\' EMPTY= PLAIN' },
  { line: 2, name: 'FROM', args: 'node' },
  { line: 3, name: 'ARG', args: 'SCOPE=staging' },
  { line: 9, name: 'ARG', args: 'LATE=1' },
  { line: 4, name: 'ARG', args: 'a.b=1 -c=2 é=3 NAME=é' },
];
const stages = [{ alias: 'release-prod' }, { alias: 'Release-STAGING' }, { alias: undefined }, { alias: 'base' }, { alias: 'release-' }, { alias: 'x.y' }];
const dockerCases = {
  defaults: [3, 5, 10].map((line) => [line, [...dynamic.argumentDefaults(instructions, line).entries()]]),
  stages: ['release-${SCOPE}', '$SCOPE', '${UNSET}', 'release-$UNSET', '${SCOPE:-x}', '${VERSION:+y}-', 'plain', 'x.${EMPTY}', '$', '${UNKNOWN}-base', 'release-${SCOPE', '$LATE', 'x\\.y'].map((image) => [
    image,
    [3, 5].map((line) => dynamic.candidateBaseStages(image, stages, dynamic.argumentDefaults(instructions, line)).map((stage) => stages.indexOf(stage))),
  ]),
};
const envNames = ['.env', '.ENV', '.env.local', '.env.', '.envrc', 'env', 'x.env', '.env.production.local', '.env\n', '.envé'].map((name) => [name, project.isEnvFileName(name)]);

// Mutants of the inputs above (deterministic): characters inserted, deleted or swapped at random places.
let seed = 12345;
const random = (limit) => {
  seed = (seed * 1103515245 + 12345) % 2147483648;
  return seed % limit;
};
const pieces = ['{', '}', '[', ']', '"', "'", '\n', '\r\n', '<%', '%>', '<%-', '<%~', '{{', '}}', '{{{', '}}}', '{{!', '--', '|', ' safe', '!=', '!{', '(', ')', '\\', '$', '${', '%{', '<<EOT', 'é', '😀', '#', '//', '/*', '*/', ':', '.', ' ', '\t', '=', ',', '~', '&'];
const mutate = (text) => {
  let result = text;
  for (let round = 0; round < 1 + random(3); round++) {
    const position = random(result.length + 1);
    const kind = random(3);
    if (kind === 0) result = result.slice(0, position) + pieces[random(pieces.length)] + result.slice(position);
    else if (kind === 1) result = result.slice(0, position) + result.slice(position + 1 + random(4));
    else result = result.slice(0, position) + result.slice(Math.max(0, position - random(8)));
  }
  return result;
};
const fuzzCases = { hcl: [], json: [], template: [] };
for (let round = 0; round < 12; round++) {
  for (const input of hclInputs) {
    const mutant = mutate(input);
    fuzzCases.hcl.push({ input: mutant, expected: canonical(parseHcl(mutant)) });
  }
  for (const input of jsonInputs) {
    const mutant = mutate(input);
    fuzzCases.json.push({ input: mutant, expected: canonical(parseJsonValue('x.json', mutant)) });
  }
  for (const [file, input] of templateInputs) {
    const mutant = mutate(input);
    fuzzCases.template.push({ file, input: mutant, expected: plain(checkServerTemplateMarkup('template-raw-html-binding', file, mutant)) });
  }
}

// The directory walk outside Git: a folder tree with ignored, skipped and build output folders.
const walkFiles = ['a.txt', '.env', '.env.local', 'sub/b.json', 'sub/.envrc', 'node_modules/x/y.js', 'package.json', 'dist/out.js', 'pkg/package.json', 'pkg/build/z.js', 'other/build/q.js', '.next/c.js', 'skipme/d.txt', 'keep/e.ignored', 'keep/f.txt', 'é/😀.txt'];
const walkRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'lw-walk-'));
let walkCase;
try {
  for (const file of walkFiles) {
    fs.mkdirSync(path.dirname(path.join(walkRoot, file)), { recursive: true });
    fs.writeFileSync(path.join(walkRoot, file), 'x');
  }
  // Ignored: any folder named skipme and any file ending in .ignored.
  const isIgnored = (absolute, subtree) => (subtree ? path.basename(absolute) === 'skipme' : absolute.endsWith('.ignored'));
  const listed = project.listProjectFiles(walkRoot, isIgnored);
  walkCase = {
    files: walkFiles,
    expected: listed.files.map((file) => path.relative(walkRoot, file).replaceAll('\\', '/')).sort(),
    tracked: listed.tracked,
    topLevelFiles: listed.topLevelFiles.length,
  };
} finally {
  fs.rmSync(walkRoot, { recursive: true, force: true });
}

fs.writeFileSync(
  path.join(import.meta.dirname, 'parity.json'),
  JSON.stringify({ hclCases, jsonCases, templateCases, secretCases, dockerCases, envNames, walkCase, fuzzCases }, null, 1),
);

function* walk(directory, extensions, found = { count: 0 }) {
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === '.git') continue;
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) yield* walk(absolute, extensions, found);
    else if (entry.isFile() && extensions.some((extension) => entry.name.toLowerCase().endsWith(extension))) yield absolute;
  }
}
if (corpus) {
  const entries = {};
  const limits = { '.tf': 60, '.ejs': 10, '.hbs': 80, '.handlebars': 20, '.pug': 10, '.mustache': 10, '.eta': 20, '.json': 60 };
  const counts = {};
  const repositories = fs.readdirSync(corpus).filter((name) => name !== 'twenty' && name !== 'actual');
  for (const repository of repositories) {
    for (const file of walk(path.join(corpus, repository), Object.keys(limits))) {
      const extension = Object.keys(limits).find((candidate) => file.toLowerCase().endsWith(candidate));
      if (extension === '.json' && !/(?:vercel|package|tsconfig|composer)\.json$/.test(file)) continue;
      if ((counts[extension] = (counts[extension] ?? 0) + 1) > limits[extension]) continue;
      const text = fs.readFileSync(file, 'utf8');
      if (text.length > 400_000) continue;
      const key = path.relative(corpus, file).replaceAll('\\', '/');
      if (extension === '.tf') entries[key] = { kind: 'hcl', expected: canonical(parseHcl(text)) };
      else if (extension === '.json') entries[key] = { kind: 'json', expected: canonical(parseJsonValue(file, text)) };
      else entries[key] = { kind: 'template', expected: plain(checkServerTemplateMarkup('template-raw-html-binding', file, text)) };
    }
  }
  fs.writeFileSync(path.join(import.meta.dirname, 'corpus.json'), JSON.stringify(entries, null, 1));
  console.log(Object.keys(entries).length, 'corpus files', counts);
}
