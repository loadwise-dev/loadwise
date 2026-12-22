// PHP templates mix inline HTML with code, which the PHP grammar rejects, so the scan retries them as plain PHP
// with every line kept.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { tempDirectory } from '../shared/temp-project.js';
import { scanPolyglotFolder } from './polyglot-cli.js';

test('a PHP template parses cleanly and keeps the lines of its findings', nativeOnly, (context) => {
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
  const { findings, skipped } = scanPolyglotFolder(root);
  assert.deepEqual(
    skipped.map(({ file }) => file),
    ['broken.php'],
  );
  assert.deepEqual(
    findings.filter(({ file }) => file === 'display.php').map(({ ruleId, line }) => [ruleId, line]),
    [['deep-control-flow', 12]],
  );
});
