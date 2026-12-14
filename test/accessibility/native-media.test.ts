import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import autoplayBuilders from '../../lib/accessibility/site-fixes/media-autoplay.js';
import { applyChosenFixes, applyFixes } from '../../lib/performance/cli/fix-cli.js';
import { attachSiteFixes, loadBuilders } from '../../lib/performance/site-fix.js';
import { enableHistory, historyReport } from '../../lib/shared/fix/fix-history.js';
import { isolateHistory } from '../shared/history-test-state.js';
import { tempDirectory } from '../shared/temp-project.js';
import { checkTemplateFile } from './check-template-file.js';

const captions = 'a11y-video-captions-review';
const autoplay = 'a11y-media-autoplay';

isolateHistory();

test('unattended accessibility fixes skip rendering reviewed autoplay previews', async (context) => {
  const source = '<audio controls src=sound.ogg autoplay></audio>';
  const directory = tempDirectory(context, 'loadwise-media-fix-');
  const file = path.join(directory, 'page.html');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(file, source);
  const [finding] = checkTemplateFile('page.html', source);
  finding.file = file;
  finding.id = 'reviewed-autoplay';
  const reported = { ...finding };
  const output = context.mock.method(console, 'log', () => {});
  assert.equal(await applyFixes([finding], { all: true, checker: 'a11y', project: null, roots: [directory] }), 0);
  assert.equal(finding.fix, undefined);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  assert.match(
    output.mock.calls.map(({ arguments: args }) => args.join(' ')).join('\n'),
    /1 fix\(es\) require individual review/,
  );

  await loadBuilders();
  attachSiteFixes([reported]);
  assert.equal(reported.fix?.requiresReview, true);
  assert.deepEqual(
    reported.fix?.changes.map(({ after }) => after),
    ['<audio controls src=sound.ogg></audio>'],
  );
  assert.equal(
    await applyChosenFixes([finding], [finding.id], {
      checker: 'a11y',
      project: null,
      roots: [directory],
      format: false,
    }),
    0,
  );
  assert.equal(fs.readFileSync(file, 'utf8'), '<audio controls src=sound.ogg></audio>');
});

test('unattended accessibility receipts keep pending autoplay findings without preview hunks', async (context) => {
  const media = '<audio controls src=sound.ogg autoplay></audio>';
  const source = Array.from({ length: 40 }, () => media).join('\n');
  const directory = tempDirectory(context, 'loadwise-media-history-');
  const file = path.join(directory, 'media.html');
  const separateFile = path.join(directory, 'separate.html');
  const before = '<p>Original</p>';
  const after = '<p>Updated</p>';
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(file, source);
  fs.writeFileSync(separateFile, before);
  enableHistory(directory);

  const findings = checkTemplateFile('media.html', source).map((finding, index) => ({
    ...finding,
    file,
    id: `review-${index + 1}`,
  }));
  const automatic = {
    id: 'separate-edit',
    ruleId: 'separate-rule',
    message: 'Update separate paragraph',
    file: separateFile,
    line: 1,
    column: 1,
    fix: { changes: [{ file: separateFile, line: 1, before, after }] },
  };
  const output = context.mock.method(console, 'log', () => {});
  const reads = context.mock.method(fs, 'readFileSync');
  assert.equal(
    await applyFixes([...findings, automatic], {
      all: true,
      checker: 'a11y',
      project: directory,
      roots: [directory],
      format: false,
    }),
    0,
  );
  assert.ok(!reads.mock.calls.some(({ arguments: [readPath] }) => readPath === file));
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  assert.equal(fs.readFileSync(separateFile, 'utf8'), after);
  assert.ok(findings.every(({ fix }) => fix === undefined));
  assert.match(
    output.mock.calls.map(({ arguments: args }) => args.join(' ')).join('\n'),
    /40 fix\(es\) require individual review/,
  );
  const [receipt] = historyReport(directory, []).runs;
  assert.deepEqual(
    receipt.applied?.map(({ id }) => id),
    [automatic.id],
  );
  assert.deepEqual(
    receipt.pendingReview?.map(({ id, fix }) => [id, fix]),
    findings.map(({ id }) => [id, undefined]),
  );
  assert.deepEqual(receipt.manual, []);
});

test('static videos with a source and controls get only a contextual caption review', () => {
  const source = '<main>\n  <video controls src="announcement.mp4"></video>\n</main>';
  const [review] = checkTemplateFile('page.html', source);
  assert.deepEqual([review.ruleId, review.line, review.column], [captions, 2, 3]);
  assert.match(review.contextualReason ?? '', /silent|speech/);
  for (const control of [
    '<video controls src="talk.mp4"><track kind="captions" src="en.vtt"></video>',
    '<video controls src="talk.mp4"><track :kind="role"></video>',
    '<video controls src="talk.mp4"><track kind="subtitles" src="en.vtt"></video>',
    '<video controls src="talk.mp4"><track src="en.vtt"></video>',
    '<video controls src="talk.mp4"><track kind="capt&#105;ons" src="en.vtt"></video>',
    '<video controls src="talk.mp4"><track kind="chapters"><track kind="CAPTIONS" src="en.vtt"></video>',
    '<video controls src="talk.mp4"><media-caption></media-caption></video>',
    '<video controls src="{{ media }}"></video>',
    '<video controls><source src=""></video>',
    '<video controls src=""><source src="talk.mp4"></video>',
    '<video controls><source src="{{ media }}"></video>',
    '<video controls><source src="talk.mp4"><track kind="captions" src="en.vtt"></video>',
    '<video controls><div><source src="talk.mp4"></div></video>',
    '<video src="talk.mp4"></video>',
    '<video controls muted src="talk.mp4"></video>',
    '<div style="display:none"><video controls src="talk.mp4"></video></div>',
    '<video controls src="talk.mp4"></video><script src="tracks.js"></script>',
  ])
    assert.deepEqual(
      checkTemplateFile('page.html', control).filter(({ ruleId }) => ruleId === captions),
      [],
      control,
    );
  assert.deepEqual(checkTemplateFile('app.component.html', source), []);
});

test('non-caption tracks do not suppress a caption review', () => {
  for (const kind of ['chapters', 'metadata', 'descriptions', '', 'other']) {
    const source = `<video controls><source src="talk.mp4"><track kind="${kind}" src="other.vtt"></video>`;
    const [review] = checkTemplateFile('page.html', source);
    assert.equal(review?.ruleId, captions);
    assert.ok(review.contextualReason);
  }
});

test('a static source child enables the same contextual review as a direct media URL', () => {
  for (const [source, rule] of [
    ['<video controls><source src="talk.mp4"></video>', captions],
    ['<audio controls autoplay><source src="talk.ogg"><source src="talk.mp3"></audio>', autoplay],
  ]) {
    const findings = checkTemplateFile('page.html', source);
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      [rule],
    );
    assert.ok(findings[0].contextualReason);
  }
});

test('controlled autoplay stays quiet with manual, muted or uncertain playback', () => {
  for (const source of [
    '<audio controls src="manual.ogg"></audio>',
    '<audio controls src="sound.ogg" autoplay muted></audio>',
    '<audio controls src="sound.ogg" autoplay onplay="update()"></audio>',
    '<audio controls src="sound.ogg" autoplay autoplay></audio>',
    '<audio controls src="sound.ogg" autoplay></audio><script src="player.js"></script>',
    '<div inert><audio controls src="sound.ogg" autoplay></audio></div>',
  ])
    assert.deepEqual(
      checkTemplateFile('page.html', source).filter(({ ruleId }) => ruleId === autoplay),
      [],
      source,
    );

  const hidden = checkTemplateFile('page.html', '<audio controls src="sound.ogg" autoplay aria-hidden="true"></audio>');
  assert.deepEqual(
    hidden.map(({ ruleId, contextualReason }) => [ruleId, contextualReason]),
    [
      ['a11y-aria-hidden-focus', undefined],
      [autoplay, undefined],
    ],
  );

  const audible = checkTemplateFile('page.html', '<audio src="sound.ogg" autoplay></audio>');
  assert.deepEqual(
    audible.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [[autoplay, 1, 1]],
  );
  assert.equal(audible[0].contextualReason, undefined);
});

test('static media reviews defer noscript content and documents with sibling handlers', () => {
  const video = '<video id="clip" controls autoplay src="talk.mp4"></video>';
  for (const source of [`<noscript>${video}</noscript>`, `${video}<button onclick="updateClip()">Update</button>`])
    assert.deepEqual(
      checkTemplateFile('page.html', source).filter(({ ruleId }) => [autoplay, captions].includes(ruleId)),
      [],
    );
  const ordinary = `<main>${video}</main><!-- <button onclick="ignored()"> -->`;
  assert.deepEqual(
    checkTemplateFile('page.html', ordinary).map(({ ruleId }) => ruleId),
    [autoplay, captions],
  );
});

test('autoplay previews preserve the unquoted source separator and recheck changed snapshots', () => {
  const source = '<audio controls src=sound.ogg autoplay/></audio>\n<audio controls src=next.ogg autoplay></audio>';
  const load = () => null;
  const findings = checkTemplateFile('page.html', source);
  assert.equal(findings.length, 2);
  for (const [index, finding] of findings.entries()) {
    const result = autoplayBuilders[autoplay]({ finding, text: source, load });
    assert.ok(result?.edits);
    const [edit] = result.edits;
    const updated = source.slice(0, edit.start) + edit.text + source.slice(edit.end);
    const sources = Array.from(updated.matchAll(/\bsrc=([^\s>]+)/g), ([, value]) => value);
    assert.deepEqual(sources, ['sound.ogg', 'next.ogg']);
    assert.ok(!updated.split('\n')[index].includes('autoplay'));
  }
  const changed = source + '<button onclick="updateClip()">Update</button>';
  assert.equal(autoplayBuilders[autoplay]({ finding: findings[0], text: changed, load }), undefined);
});

test('stylesheets defer contextual media findings and invalidate autoplay previews', () => {
  const video = '<video controls autoplay src="talk.mp4"></video>';
  const [finding] = checkTemplateFile('page.html', video);
  const load = () => null;
  assert.ok(autoplayBuilders[autoplay]({ finding, text: video, load }));
  for (const stylesheet of [
    '<style>video{display:none}</style>',
    '<link href="player.css" rel="alternate STYLESHEET">',
    '<link href="player.css" rel="style&#115;heet">',
  ]) {
    const source = video + stylesheet;
    assert.deepEqual(checkTemplateFile('page.html', source), []);
    assert.equal(autoplayBuilders[autoplay]({ finding, text: source, load }), undefined);
  }
  const ordinary = video + '<link rel="preload" href="talk.mp4"><!-- <style>video{display:none}</style> -->';
  assert.deepEqual(
    checkTemplateFile('page.html', ordinary).map(({ ruleId }) => ruleId),
    [autoplay, captions],
  );
});

test('autoplay preview removes the complete unquoted value containing NBSP', () => {
  const source = '<audio controls src=sound.ogg autoplay=autoplay\u00a0extra></audio>';
  const [finding] = checkTemplateFile('page.html', source);
  const result = autoplayBuilders[autoplay]({ finding, text: source, load: () => null });
  assert.ok(result?.edits);
  const [edit] = result.edits;
  assert.equal(
    source.slice(0, edit.start) + edit.text + source.slice(edit.end),
    '<audio controls src=sound.ogg></audio>',
  );
});

test('long lines keep contextual findings without materializing oversized autoplay previews', () => {
  const audio = '<audio controls src=sound.ogg autoplay></audio>';
  const source = audio.repeat(100) + '\n' + audio;
  const findings = checkTemplateFile('page.html', source);
  const load = () => null;
  assert.equal(findings.length, 101);
  for (const finding of findings.slice(0, -1)) {
    assert.ok(finding.contextualReason);
    assert.equal(autoplayBuilders[autoplay]({ finding, text: source, load }), undefined);
  }
  assert.ok(autoplayBuilders[autoplay]({ finding: findings[100], text: source, load })?.edits);
  const multiline = '<audio controls src=sound.ogg autoplay="\nenabled"></audio>';
  const [multilineFinding] = checkTemplateFile('page.html', multiline);
  assert.ok(autoplayBuilders[autoplay]({ finding: multilineFinding, text: multiline, load })?.edits);
  const multilineLong = multiline + audio.repeat(100);
  assert.equal(autoplayBuilders[autoplay]({ finding: multilineFinding, text: multilineLong, load }), undefined);
});
