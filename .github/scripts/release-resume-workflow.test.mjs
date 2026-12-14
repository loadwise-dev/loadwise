import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { parse } from 'yaml';

const repository = fileURLToPath(new URL('../..', import.meta.url));
const workflow = fs.readFileSync(new URL('../workflows/release.yml', import.meta.url), 'utf8');
const sentryWorkflow = fs.readFileSync(new URL('../workflows/sentry-release.yml', import.meta.url), 'utf8');
const version = '0.7.0';
const commit = 'a'.repeat(40);

function shellStep(name) {
  const lines = workflow.split(/\r?\n/);
  const nameIndex = lines.indexOf(`      - name: ${name}`);
  assert.ok(nameIndex >= 0, `Missing workflow step: ${name}`);
  const lineIndex = lines.indexOf('        run: |', nameIndex + 1);
  assert.ok(lineIndex >= 0 && !lines.slice(nameIndex + 1, lineIndex).some((line) => line.startsWith('      - ')));
  const endIndex = lines.findIndex((line, index) => index > lineIndex && line && !line.startsWith('          '));
  return lines
    .slice(lineIndex + 1, endIndex)
    .map((line) => line.slice(10))
    .join('\n');
}

function runStep(name, stubs, env, expectedStatus = 0) {
  const bash = process.env.LOADWISE_TEST_BASH || 'bash';
  const result = spawnSync(bash, ['--noprofile', '--norc', '-e', '-c', `${stubs}\n${shellStep(name)}`], {
    cwd: repository,
    env: { ...process.env, GITHUB_OUTPUT: '', RELEASE_TAG: `v${version}`, ...env },
    encoding: 'utf8',
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedStatus, result.stderr || result.stdout);
  return result;
}

function withFixture(context) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-release-resume-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function workflowJob(source, name) {
  const lines = source.split(/\r?\n/);
  const start = lines.indexOf(`  ${name}:`);
  assert.ok(start >= 0, `Missing workflow job: ${name}`);
  const end = lines.findIndex((line, index) => index > start && /^ {2}\S.*:$/.test(line));
  return lines.slice(start, end < 0 ? undefined : end).join('\n');
}

test('tag release retains release verification and gates on main CI instead of repeating test shards', () => {
  const { jobs } = parse(workflow);
  assert.equal(jobs.test, undefined);
  assert.equal(jobs['main-ci-green'].if, "github.event_name == 'push'");
  assert.equal(jobs.verify.if, "github.event_name == 'push'");
  assert.equal(jobs.verify['continue-on-error'], undefined);
  for (const command of [
    'npm ci --ignore-scripts',
    'npm run format:check',
    'npm run lint',
    'npm run build',
    'npm run bench:recall',
  ]) {
    const step = jobs.verify.steps.find((candidate) => candidate.run === command);
    assert.ok(step, `Missing release command: ${command}`);
    assert.equal(step.if, undefined, `Conditional release command: ${command}`);
    assert.equal(step['continue-on-error'], undefined, `Optional release command: ${command}`);
  }
  assert.ok(jobs.verify.steps.every((step) => !['npm run check', 'npm test'].includes(step.run)));
  assert.deepEqual(jobs.release.needs, ['pack-smoke', 'editor-package', 'verify', 'main-ci-green']);
});

test('manual release resumption requires the exact default branch before verifying the original run', () => {
  const step = 'Require the default branch for manual resumption';
  const verifier = workflowJob(workflow, 'resume-verification');
  assert.match(verifier, /DEFAULT_BRANCH: \$\{\{ github\.event\.repository\.default_branch \}\}/);
  const guard = verifier.indexOf(`- name: ${step}`);
  assert.ok(guard >= 0 && guard < verifier.indexOf('- name: Verify the original run'));
  const finalizer = workflowJob(workflow, 'github-release');
  assert.match(finalizer, /needs\.resume-verification\.result == 'success'/);
  runStep(step, '', { DEFAULT_BRANCH: 'release/main', GITHUB_REF: 'refs/heads/release/main' });
  for (const ref of ['refs/heads/topic', 'refs/heads/release/Main', 'refs/tags/release/main'])
    runStep(step, '', { DEFAULT_BRANCH: 'release/main', GITHUB_REF: ref }, 1);
});

test('release resumption passes the original run query and filters as separate arguments', (context) => {
  const runner = withFixture(context);
  const output = path.join(runner, 'output');
  runStep(
    'Verify the original run',
    `gh() {
      if [[ $# == 2 && $1 == api && $2 == /repos/test/loadwise/actions/runs/42 ]]; then
        echo '{}'
      elif [[ $# == 5 && $1 == api && $2 == '/repos/test/loadwise/actions/runs/42/jobs?filter=all' && $3 == --paginate && $4 == --jq && $5 == .jobs* ]]; then
        echo '11'
      else
        echo 'Unexpected gh arguments' >&2; return 1
      fi
    }
    jq() {
      if [[ $# == 5 && $1 == -e && $2 == --arg && $3 == tag && $4 == v${version} && $5 == .event* ]]; then
        echo true
      elif [[ $# == 2 && $1 == -er && $2 == .head_sha* ]]; then
        echo '${commit}'
      else
        echo 'Unexpected jq arguments' >&2; return 1
      fi
    }`,
    { SOURCE_RUN_ID: '42', GITHUB_REPOSITORY: 'test/loadwise', GITHUB_OUTPUT: output, RUNNER_TEMP: runner },
  );
  assert.equal(fs.readFileSync(output, 'utf8').trim(), `commit=${commit}`);
});

test('release resumption verifies a published tarball without npm gitHead', (context) => {
  const runner = withFixture(context);
  const packageDirectory = path.join(runner, 'release-package');
  const approvalOutput = path.join(runner, 'approval-output');
  const artifact = Buffer.from('verified package fixture');
  const integrity = 'sha512-' + createHash('sha512').update(artifact).digest('base64');
  fs.mkdirSync(packageDirectory);
  fs.writeFileSync(path.join(packageDirectory, `loadwise-${version}.tgz`), artifact);
  const metadata = JSON.stringify({ name: 'loadwise', version, dist: { integrity } });
  runStep(
    'Match the approved registry version to the verified tarball',
    `npm() {
      if [[ $# != 3 || $1 != view || $2 != loadwise@${version} || $3 != --json ]]; then return 1; fi
      echo '${metadata}'
    }`,
    { VERIFIED_COMMIT: commit, RUNNER_TEMP: runner, GITHUB_OUTPUT: approvalOutput },
  );
  assert.equal(fs.readFileSync(approvalOutput, 'utf8'), `commit=${commit}\nintegrity=${integrity}\n`);
});

test('tag checkout is verified against the successful approval job before writing a release', (context) => {
  const output = path.join(withFixture(context), 'output');
  const finalizer = workflowJob(workflow, 'github-release');
  const guard = finalizer.indexOf('- name: Recheck the verified commit before finalizing');
  const download = finalizer.indexOf('- name: Download the verified editor packages');
  assert.ok(guard >= 0 && guard < download);
  assert.match(
    finalizer.slice(guard, download),
    /VERIFIED_REF: \$\{\{ needs\.push-verification\.outputs\.commit \|\| needs\.resume-verification\.outputs\.commit \}\}/,
  );
  const pushedTagObject = 'b'.repeat(40);
  const otherCommit = 'c'.repeat(40);
  const stubs = `git() {
    if [[ $# == 6 && $1 == fetch && $2 == --quiet && $3 == --force && $4 == --depth=1 && $5 == origin && $6 == refs/tags/v${version} ]]; then
      return 0
    elif [[ $# == 2 && $1 == rev-parse && $2 == 'FETCH_HEAD^{commit}' ]]; then
      echo "$LATEST_TAG"
    elif [[ $# == 2 && $1 == rev-parse && $2 == HEAD ]]; then
      echo "$CHECKED_OUT_HEAD"
    elif [[ $# == 5 && $1 == rev-parse && $2 == --verify && $3 == --quiet && $4 == --end-of-options ]]; then
      case "$5" in
        '${pushedTagObject}^{commit}'|'${commit}^{commit}') echo '${commit}' ;;
        *) return 1 ;;
      esac
    else
      return 1
    fi
  }`;
  for (const verifiedRef of [pushedTagObject, commit]) {
    const env = { VERIFIED_REF: verifiedRef, CHECKED_OUT_HEAD: commit, LATEST_TAG: commit, GITHUB_OUTPUT: output };
    runStep('Recheck the verified commit before finalizing', stubs, env);
    runStep('Recheck the verified commit before finalizing', stubs, { ...env, CHECKED_OUT_HEAD: otherCommit }, 1);
    runStep('Recheck the verified commit before finalizing', stubs, { ...env, LATEST_TAG: otherCommit }, 1);
  }
  assert.equal(fs.readFileSync(output, 'utf8'), `commit=${commit}\ncommit=${commit}\n`);
});

test('tag pushes require exact registry bytes before GitHub release finalization', (context) => {
  const runner = withFixture(context);
  const packageDirectory = path.join(runner, 'release-package');
  const tarball = path.join(packageDirectory, `loadwise-${version}.tgz`);
  const approvalOutput = path.join(runner, 'approval-output');
  const artifact = Buffer.from('verified push package fixture');
  fs.mkdirSync(packageDirectory);
  fs.writeFileSync(tarball, artifact);
  const integrity = 'sha512-' + createHash('sha512').update(artifact).digest('base64');
  const metadata = JSON.stringify({ name: 'loadwise', version, dist: { integrity } });
  const stubs = `npm() { echo '${metadata}'; }
    git() { if [[ $# == 2 && $1 == rev-parse && $2 == HEAD ]]; then echo '${commit}'; else return 1; fi; }`;
  const step = 'Verify the approved push package before finalizing';
  const verifier = workflowJob(workflow, 'push-verification');
  const finalizer = workflowJob(workflow, 'github-release');
  assert.match(verifier, /needs: release\n/);
  assert.match(verifier, /permissions:\n      contents: read\n/);
  assert.match(verifier, /persist-credentials: false/);
  assert.ok(verifier.indexOf(`- name: ${step}`) > verifier.indexOf('- name: Wait for the npm approval'));
  assert.match(finalizer, /needs: \[push-verification, resume-verification\]/);
  assert.match(finalizer, /needs\.push-verification\.result == 'success'/);
  assert.match(finalizer, /needs\.resume-verification\.result == 'success'/);
  assert.doesNotMatch(finalizer, /npm view|verify-npm-release\.mjs/);
  const env = { RUNNER_TEMP: runner, GITHUB_OUTPUT: approvalOutput };
  runStep(step, stubs, env);
  fs.writeFileSync(tarball, 'different published bytes');
  runStep(step, stubs, env, 1);
  assert.equal(fs.readFileSync(approvalOutput, 'utf8'), `commit=${commit}\nintegrity=${integrity}\n`);
});

test('map preparation stays outside npm staging and resumes only from the original tag run', () => {
  const maps = workflowJob(workflow, 'sentry-maps');
  assert.match(maps, /if: github\.event_name == 'push'/);
  assert.match(maps, /needs: \[verify\]/);
  assert.match(maps, /permissions:\n      contents: read/);
  assert.match(maps, /persist-credentials: false/);
  assert.match(maps, /npm run build:sentry/);
  assert.doesNotMatch(maps, /continue-on-error|inputs\.source-run-id/);
  assert.match(maps, /name: release-sentry-maps-\$\{\{ steps\.sourcemaps\.outputs\.commit \}\}/);
  assert.doesNotMatch(workflowJob(workflow, 'verify'), /build:sentry|release-sentry-maps/);
  assert.doesNotMatch(workflowJob(workflow, 'release'), /^    needs: .*sentry-maps/m);
  const sentryRelease = workflowJob(workflow, 'sentry-release');
  assert.match(sentryRelease, /needs: \[github-release, sentry-maps\]/);
  assert.match(sentryRelease, /if: >-\n      !cancelled\(\) && needs\.github-release\.result == 'success'/);
  assert.match(sentryRelease, /source-run-id: \$\{\{ inputs\.source-run-id \|\| github\.run_id \}\}/);
  assert.match(sentryRelease, /verified-commit: \$\{\{ needs\.github-release\.outputs\.commit \}\}/);
  assert.match(sentryRelease, /verified-package-integrity: \$\{\{ needs\.github-release\.outputs\.integrity \}\}/);
  assert.doesNotMatch(sentryWorkflow, /npm run build:sentry|npm ci/);
  assert.doesNotMatch(sentryWorkflow.split('  workflow_dispatch:')[1].split('permissions:')[0], /source-run-id/);
  const associate = workflowJob(sentryWorkflow, 'associate');
  assert.match(associate, /if: inputs\.source-run-id != '' && needs\.verify\.outputs\.maps == 'true'/);
  assert.match(associate, /name: release-sentry-maps-\$\{\{ needs\.verify\.outputs\.commit \}\}/);
  assert.match(associate, /run-id: \$\{\{ inputs\.source-run-id \}\}/);
  assert.match(associate, /id: symbols\n        continue-on-error: true/);
  assert.match(associate, /if: steps\.symbols\.outcome == 'failure'/);
  assert.match(associate, /sourcemaps: \$\{\{ steps\.symbols\.outcome == 'success' && 'symbols' \|\| '' \}\}/);
});

test('release finalization accepts editor assets only when their digests match the selected run', (context) => {
  const runner = withFixture(context);
  const editorAssets = path.join(runner, 'editor-assets');
  fs.mkdirSync(editorAssets);
  const assets = ['linux', 'darwin', 'win32'].flatMap((platform) =>
    ['x64', 'arm64'].map((arch) => {
      const name = `loadwise-${version}-${platform}-${arch}.vsix`;
      const contents = `editor build fixture for ${platform} ${arch}`;
      fs.writeFileSync(path.join(editorAssets, name), contents);
      const digest = 'sha256:' + createHash('sha256').update(contents).digest('hex');
      return name + '\t' + digest;
    }),
  );
  const [first, ...remaining] = assets;
  const mismatch = first.replace(/sha256:[0-9a-f]+$/, 'sha256:' + 'b'.repeat(64));
  const mutations = path.join(runner, 'mutations');
  const stubs = `gh() {
    if [[ $1 == release && $2 == view && $5 == isDraft,author ]]; then
      echo draft
    elif [[ $1 == release && $2 == view && $5 == assets ]]; then
      rows="$REMOTE_ASSETS"
      if [[ -f "$MUTATIONS" ]]; then rows="$REFRESHED_ASSETS"; fi
      if [[ $7 == *digest* ]]; then printf '%s\\n' "$rows"; else cut -f1 <<< "$rows"; fi
    elif [[ $1 == release && $2 == view && $5 == isDraft ]]; then
      echo true
    elif [[ $1 == release && ($2 == edit || $2 == upload) ]]; then
      echo "$2" >> "$MUTATIONS"
    else
      echo 'Unexpected gh arguments' >&2; return 9
    fi
  }`;
  const attestationBundle = path.join(runner, 'attestation.jsonl');
  const statement = {
    _type: 'https://in-toto.io/Statement/v1',
    subject: [{ name: `loadwise-${version}-linux-x64.vsix`, digest: { sha256: 'c'.repeat(64) } }],
    predicateType: 'https://slsa.dev/provenance/v1',
    predicate: {},
  };
  const envelope = {
    payload: Buffer.from(JSON.stringify(statement)).toString('base64'),
    payloadType: 'application/vnd.in-toto+json',
    signatures: [{ sig: 'c2lnbmF0dXJl' }],
  };
  fs.writeFileSync(
    attestationBundle,
    JSON.stringify({ mediaType: 'application/vnd.dev.sigstore.bundle.v0.3+json', dsseEnvelope: envelope }) + '\n',
  );
  const bundleRow = `loadwise-${version}.sigstore.json\tsha256:${'d'.repeat(64)}`;
  const provenanceRow = `loadwise-${version}.intoto.jsonl\tsha256:${'e'.repeat(64)}`;
  const signed = [...assets, bundleRow, provenanceRow].join('\n');
  const base = {
    RUNNER_TEMP: runner,
    MUTATIONS: mutations,
    ATTESTATION_BUNDLE: attestationBundle,
    REFRESHED_ASSETS: signed,
  };
  runStep('Create GitHub Release', stubs, { ...base, REMOTE_ASSETS: signed });
  assert.equal(fs.readFileSync(mutations, 'utf8').trim(), 'edit');
  fs.rmSync(mutations);
  runStep('Create GitHub Release', stubs, { ...base, REMOTE_ASSETS: assets.join('\n') });
  assert.equal(fs.readFileSync(mutations, 'utf8').trim(), 'upload\nupload\nedit');
  assert.deepEqual(
    fs
      .readFileSync(path.join(runner, `loadwise-${version}.intoto.jsonl`), 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line)),
    [envelope],
  );
  fs.rmSync(mutations);
  const withoutProvenance = runStep(
    'Create GitHub Release',
    stubs,
    { ...base, REMOTE_ASSETS: assets.join('\n'), REFRESHED_ASSETS: [...assets, bundleRow].join('\n') },
    1,
  );
  assert.match(withoutProvenance.stderr, /could not verify the uploaded attestation file .*\.intoto\.jsonl/i);
  fs.rmSync(mutations);
  runStep('Create GitHub Release', stubs, {
    ...base,
    ATTESTATION_BUNDLE: '',
    REMOTE_ASSETS: [...assets, bundleRow].join('\n'),
    REFRESHED_ASSETS: [...assets, bundleRow].join('\n'),
  });
  assert.equal(fs.readFileSync(mutations, 'utf8').trim(), 'edit');
  fs.rmSync(mutations);
  const missingRelease = runStep(
    'Create GitHub Release',
    `gh() {
      if [[ $1 == release && $2 == view ]]; then return 1; fi
      echo "$2" >> "$MUTATIONS"
    }`,
    { ...base, ATTESTATION_BUNDLE: '' },
    1,
  );
  assert.match(missingRelease.stderr, /original tagged run/);
  assert.equal(fs.existsSync(mutations), false);
  for (const existing of [
    '',
    `loadwise-${version}.sigstore.json\tincomplete`,
    `loadwise-${version}.sigstore.json\tunverified`,
    `loadwise-${version}.sigstore.json\tsha256:invalid`,
  ]) {
    const repair = runStep(
      'Create GitHub Release',
      stubs,
      { ...base, ATTESTATION_BUNDLE: '', REMOTE_ASSETS: existing },
      1,
    );
    assert.match(repair.stderr, /original tagged run/);
    assert.equal(fs.existsSync(mutations), false);
  }
  for (const row of [bundleRow, provenanceRow]) {
    const [name] = row.split('\t');
    const unverified = runStep(
      'Create GitHub Release',
      stubs,
      {
        ...base,
        REMOTE_ASSETS: assets.join('\n'),
        REFRESHED_ASSETS: signed.replace(row, name + '\tunverified'),
      },
      1,
    );
    assert.ok(unverified.stderr.includes(`Could not verify the uploaded attestation file ${name}.`));
    assert.equal(fs.readFileSync(mutations, 'utf8').trim(), 'upload\nupload');
    fs.rmSync(mutations);
  }
  const unsigned = runStep(
    'Create GitHub Release',
    stubs,
    { ...base, REMOTE_ASSETS: assets.join('\n'), REFRESHED_ASSETS: assets.join('\n') },
    1,
  );
  assert.match(unsigned.stderr, /could not verify the uploaded attestation file .*\.sigstore\.json/i);
  fs.rmSync(mutations);
  const conflicting = [mismatch, ...remaining].join('\n');
  const conflict = runStep('Create GitHub Release', stubs, { ...base, REMOTE_ASSETS: conflicting }, 1);
  assert.match(conflict.stderr, /does not match the selected run/);
  assert.equal(fs.existsSync(mutations), false);
  const incorrectUpload = runStep(
    'Create GitHub Release',
    stubs,
    { ...base, REMOTE_ASSETS: [...remaining, bundleRow, provenanceRow].join('\n'), REFRESHED_ASSETS: conflicting },
    1,
  );
  assert.match(incorrectUpload.stderr, /could not verify the uploaded asset/i);
  assert.equal(fs.readFileSync(mutations, 'utf8').trim(), 'upload');
});
