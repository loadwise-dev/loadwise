// PHP templates mix inline HTML with code. The PHP-only grammar rejects the HTML, so the compatibility retry reads the
// template as plain PHP with every line and byte offset kept.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { analyzePolyglot } from '../../lib/maintainability/polyglot.js';
import { maskPhpTemplate } from '../../lib/shared/analysis/polyglot-compatibility.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { tempDirectory } from '../shared/temp-project.js';

function mask(source: string): string | undefined {
  const masked = maskPhpTemplate(Buffer.from(source, 'latin1'));
  if (masked) assert.equal(masked.length, Buffer.byteLength(source, 'latin1'));
  return masked?.toString('latin1');
}

test('inline HTML and open tags become spaces and ?> ends the statement', () => {
  assert.equal(
    mask('<div>\n  <?php settings_fields("a"); ?>\n  <input value="<?= esc_attr($v) ?>">\n</div>\n'),
    '     \n        settings_fields("a"); ; \n                    esc_attr($v) ;   \n      \n',
  );
});

test('alternative syntax keeps its blocks as empty statements', () => {
  assert.equal(
    mask('<?php if ($a): ?>\n<p>a</p>\n<?php else: ?>\n<p>b</p>\n<?php endif; ?>\n'),
    '      if ($a): ; \n        \n      else: ; \n        \n      endif; ; \n',
  );
});

test('?> inside strings, block comments and heredocs stays code', () => {
  const code = [
    "<?php $a = 'x ?> y';",
    '$b = "say \\"?>\\" now";',
    '/* ?> */',
    '$c = <<<EOT',
    '  ?> <p>',
    '  EOT;',
    "$d = <<<'RAW'",
    '?>',
    'RAW;',
    '?>',
    '<p>tail</p>',
    '',
  ].join('\n');
  assert.equal(
    mask(code),
    [
      "      $a = 'x ?> y';",
      '$b = "say \\"?>\\" now";',
      '/* ?> */',
      '$c = <<<EOT',
      '  ?> <p>',
      '  EOT;',
      "$d = <<<'RAW'",
      '?>',
      'RAW;',
      '; ',
      '           ',
      '',
    ].join('\n'),
  );
});

test('?> closes a line comment and its terminator stays outside the comment', () => {
  assert.equal(mask('<?php echo 1 // note ?><b>x</b>\n'), '      echo 1         ;         \n');
  assert.equal(mask('<?php echo 1 # note ?>x\n'), '      echo 1        ;  \n');
  assert.equal(mask('<?php #[Attr] function f() {} ?>x\n'), '      #[Attr] function f() {} ;  \n');
});

test('a file that is plain PHP has nothing to mask', () => {
  assert.equal(mask('<?php\necho 1;\n'), undefined);
});

test('only <?php and <?= open PHP mode', () => {
  assert.equal(mask('<?xml version="1.0"?>\n<?phpx ?>\n'), ' '.repeat(21) + '\n' + ' '.repeat(9) + '\n');
});

test('a PHP template parses cleanly and keeps the lines of its findings', nativeOnly, async (context) => {
  const root = tempDirectory(context, 'maintainability-php-template-');
  const template = [
    '<div class="wrap">',
    '  <form method="post" action="options.php">',
    "    <?php settings_fields('typebot'); ?>",
    "    <input value=\"<?php echo esc_attr(get_option('v') ?: '?>'); ?>\" />",
    '    <?php if ($show): ?>',
    '      <p>Shown</p>',
    '    <?php endif; ?>',
    '    <?php function inspect($a) {',
    '      if ($a) {',
    '        if ($a) {',
    '          if ($a) {',
    '            if ($a) {',
    '              return 1;',
    '            }',
    '          }',
    '        }',
    '      }',
    '    } // done ?>',
    '  </form>',
    '</div>',
    '',
  ].join('\n');
  fs.writeFileSync(path.join(root, 'display.php'), template);
  fs.writeFileSync(path.join(root, 'broken.php'), '<p>x</p>\n<?php $a = 1 +* 2; ?>\n');
  const { findings, unparsable } = await analyzePolyglot({ root, files: ['display.php', 'broken.php'] });
  assert.deepEqual(
    unparsable.map(({ file }) => file),
    ['broken.php'],
  );
  assert.deepEqual(
    findings.filter(({ file }) => file === 'display.php').map(({ ruleId, line }) => [ruleId, line]),
    [['deep-control-flow', 12]],
  );
});
