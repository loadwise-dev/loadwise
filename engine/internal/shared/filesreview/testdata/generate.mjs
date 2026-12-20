// Writes parity.json, the expected values of the Go tests, from the TypeScript in dist/: node generate.mjs <worktree>.
// Run `npm run build` first.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [worktree] = process.argv.slice(2);
const load = (name) => import(pathToFileURL(path.join(worktree, 'dist/lib/security/files', name)).href);
const { fileReviewReason } = await load('review-directive.js');
const { componentEvidence } = await load('template-url-evidence.js');
const { workflowRepositories } = await load('workflow-repository.js');

const reviewInputs = [
  ['a.ts', 'const a = 1;\n// loadwise-reviewed some-rule -- because reasons\nfoo();\nbar(); // loadwise-reviewed other -- same line\n', [[3, 'some-rule'], [3, 'other'], [4, 'other'], [1, 'some-rule'], [2, 'some-rule']]],
  ['a.js', '`\n// loadwise-reviewed some-rule -- in a template\n`;\nx();', [[3, 'some-rule'], [4, 'some-rule']]],
  ['.env', '# loadwise-reviewed secret-in-env -- local only\nKEY=abc\nOTHER=1 # loadwise-reviewed secret-in-env -- inline\nQ="a # loadwise-reviewed secret-in-env -- quoted"\r\nZ=1\r\n', [[2, 'secret-in-env'], [3, 'secret-in-env'], [4, 'secret-in-env'], [5, 'secret-in-env'], [1, 'secret-in-env']]],
  ['Dockerfile', 'FROM x\n  # loadwise-reviewed r1 -- é😀 reason  \nRUN a\nRUN b # loadwise-reviewed r1 -- two\nRUN c // loadwise-reviewed r1 -- slash\n', [[3, 'r1'], [4, 'r1'], [5, 'r1'], [3, 'r2'], [0, 'r1'], [-4, 'r1'], [99, 'r1']]],
  ['Jenkinsfile', 'stage("a") {\n  // loadwise-reviewed jr -- groovy\n  sh "x"\n  sh "y" // loadwise-reviewed jr -- inline\n  sh "q // loadwise-reviewed jr -- quoted"\n}\n', [[3, 'jr'], [4, 'jr'], [5, 'jr']]],
  ['main.tf', '# loadwise-reviewed tr -- hash\nresource "a" "b" {}\n// loadwise-reviewed tr -- slash\nresource "c" "d" {}\n', [[2, 'tr'], [4, 'tr']]],
  ['a.yml', 'a: 1\n', [[1, 'x']]],
  ['clean.ts', 'const a = 1;\n', [[1, 'x']]],
  ['a.mtsx', 'x();\n// loadwise-reviewed r -- why\ny();\n', [[3, 'r']]],
];
const reviewCases = reviewInputs.map(([file, text, lookups]) => {
  const lookup = fileReviewReason(file, text);
  return { file, text, hasLookup: lookup !== undefined, lookups: lookups.map(([line, ruleId]) => [line, ruleId, lookup ? (lookup({ line, ruleId }) ?? null) : null]) };
});

const svelte = (parts) => parts.join('\n');
const evidenceInputs = [
  ['a.svelte', svelte(['<script module>', "import { base as b2 } from '$app/paths';", '</script>', '<script>', "import { asset, resolve as r } from '$app/paths';", "import { page } from '$app/state';", "import { page as store } from '$app/stores';", "import type { x } from '$app/paths';", "import { type resolveRoute } from '$app/paths';", "import { assets } from '$app/paths';", '</script>', '<a href={r("/x")}>x</a>'])],
  ['b.svelte', svelte(['<script>', "import { base } from '$app/paths';", 'let base = 1;', 'const { asset, ...rest } = x; const [a, , b] = y;', 'function resolve() {}', 'class page {}', 'enum assets {}', '</script>', '<script context="module">', "import { base, asset, resolve } from '$app/paths';", "import { page } from '$app/stores';", '</script>'])],
  ['c.svelte', '<script src="x.ts"></script><script lang="ts">import {resolve} from "$app/paths"</script><script>import {page} from "$app/state"; import * as ns from "$app/paths";</script>'],
  ['d.svelte', '<script>const a = 1;</script> no app imports'],
  ['e.svelte', "<script>import def, { resolve } from '$app/paths'; import {" ],
  ['A.SVELTE', "<script>import { asset } from '$app/paths';</script>"],
  ['f.vue', 'const route = useRoute()\nlet r2 = useRoute( )\nvar x = useRoute(1)\nconst  r3 =  useRoute  (  )'],
  ['g.html', "const $route = useRoute(); const _x1 = useRoute();"],
];
const evidenceCases = evidenceInputs.map(([file, text]) => {
  const evidence = componentEvidence(file, text);
  return { file, text, expected: JSON.stringify({ isSvelte: evidence.isSvelte, routeNames: [...evidence.routeNames], pathHelpers: [...evidence.pathHelpers], svelteAssetNames: [...evidence.svelteAssetNames], sveltePageNames: [...evidence.sveltePageNames], svelteBaseNames: [...evidence.svelteBaseNames] }) };
});

// Repositories: each entry lists the files to create below one temp folder.
const lockText = (refs) => `dependencies:\n${refs.map(([key, ref, commit]) => `  ${key}:\n    ref: ${ref}\n    commit: ${commit}\n`).join('')}`;
const sha1 = 'sha1-' + 'a'.repeat(40);
const manifests = [
  { name: 'ssh-scp', files: [['.git/config', '[remote "origin"]\n\turl = git@github.com:Owner/repo.git\n'], ['.github/workflows/ci.yml', 'on: push\n'], ['.github/workflows/actions.lock', lockText([['actions/checkout@v4', 'v4', sha1], ['a/b@v1', 'v2', sha1], ['c/d@v1', 'v1', 'sha1-short']])], ['sub/.github/workflows/x.yml', 'on: push\n'], ['.github/workflows/nested/y.yml', 'a: 1\n'], ['.github/workflows/z.yaml', 'a: 1\n']] },
  { name: 'https', files: [['.git/config', '[core]\n\tbare = false\n[remote "origin"]\r\n\turl = https://github.com/Foo/bar\r\n[remote "other"]\n\turl = https://example.com/x/y\n'], ['.github/workflows/actions.lock', 'dependencies:\n  a/b@v1: {ref: v1, commit: ' + sha1 + '}\n  a/b@v1: {ref: v1, commit: ' + sha1 + '}\n']] },
  { name: 'gitlab', files: [['.git/config', '[remote "origin"]\n\turl = https://gitlab.com/x/y\n'], ['.github/workflows/actions.lock', 'dependencies: [1,2]\n']] },
  { name: 'ssh-url', files: [['.git/config', '[remote "origin"]\n\turl = ssh://git@github.com/Own/r.git\n']] },
  { name: 'userinfo', files: [['.git/config', '[remote "origin"]\n\turl = https://user:pw@GitHub.com:443/Zed/q\n']] },
  { name: 'suffix', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com.evil.com/x/y\n']] },
  { name: 'no-origin', files: [['.git/config', '[remote "upstream"]\n\turl = https://github.com/U/p\n']] },
  { name: 'two-urls', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com/First/a\n\turl = https://gitlab.com/Second/b\n']] },
  { name: 'scp-slash', files: [['.git/config', '[remote "origin"]\n\turl = git@github.com:/Slash/r\n']] },
  { name: 'encoded', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com/%C3%A9/r\n']] },
  { name: 'dots', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com/./a/../Dot/x\n']] },
  { name: 'bad-port', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com:99999/x/y\n']] },
  { name: 'empty-path', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com\n']] },
  { name: 'unicode', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com/Ünï/r\n']] },
  { name: 'triple-slash', files: [['.git/config', '[remote "origin"]\n\turl = https:///github.com/Triple/x\n']] },
  { name: 'signed-port', files: [['.git/config', '[remote "origin"]\n\turl = https://github.com:+80/Signed/x\n']] },
  { name: 'plain', files: [['.github/workflows/ci.yml', 'on: push\n']] },
];
const queries = [
  '.github/workflows/ci.yml',
  '.github/workflows/z.yaml',
  '.github/workflows/nested/y.yml',
  'sub/.github/workflows/x.yml',
  'apps/web/.github/workflows/w.yml',
  'src/index.ts',
];
const workflowCases = [];
for (const manifest of manifests) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lw-wf-'));
  try {
    for (const [file, text] of manifest.files) {
      fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
      fs.writeFileSync(path.join(root, file), text);
    }
    fs.mkdirSync(path.join(root, 'apps/web/.github/workflows'), { recursive: true });
    const lockPath = path.join(root, '.github', 'workflows', 'actions.lock');
    const repositories = workflowRepositories(new Map([[lockPath, lockPath]]));
    const results = queries.map((query) => {
      const absolute = path.join(root, query);
      const facts = repositories.workflow(absolute);
      return [query, repositories.relativePath(absolute, root), repositories.relativePath(absolute, path.join(root, 'apps')), facts.runsWorkflows, [...facts.lockedRefs], facts.owner ?? null];
    });
    const unlisted = workflowRepositories();
    const unlistedFacts = unlisted.workflow(path.join(root, '.github/workflows/ci.yml'));
    workflowCases.push({ name: manifest.name, files: manifest.files, results, unlisted: [[...unlistedFacts.lockedRefs], unlistedFacts.owner ?? null] });
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}

fs.writeFileSync(path.join(import.meta.dirname, 'parity.json'), JSON.stringify({ reviewCases, evidenceCases, workflowCases, queries }, null, 1));
