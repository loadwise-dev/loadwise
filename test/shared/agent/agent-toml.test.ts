import assert from 'node:assert/strict';
import test from 'node:test';
import {
  hasUneditableServers,
  ownTomlTable,
  tomlBlock,
  tomlLines,
  withTomlTable,
} from '../../../lib/shared/agent/agent-toml.js';

test('an unmatched closing bracket does not hide a later managed table', () => {
  const lines = tomlLines('broken = ]\n[mcp_servers.loadwise]\ncommand = "node"\n');
  assert.ok(ownTomlTable(lines, 'loadwise'));
});

test('ownTomlTable escapes regex metacharacters in server names', () => {
  const lines = tomlLines('[mcp_servers.fooxbar]\ncommand = "wrong"\n[mcp_servers.foo.bar]\ncommand = "right"\n');
  const table = ownTomlTable(lines, 'foo.bar');
  assert.equal(table?.header, '[mcp_servers.foo.bar]');
  assert.equal(ownTomlTable(tomlLines('[mcp_servers.fooxbar]\ncommand = "wrong"\n'), 'foo.bar'), undefined);
});

test('escaped Codex server root keys prevent a second definition without matching ordinary strings', () => {
  for (const text of [
    '"mcp\\u005fservers" = { loadwise = { command = "mine" } }',
    '"mcp\\U0000005Fservers".loadwise.command = "mine"',
    '[other]\n["mcp\\u005fservers"]\nloadwise.command = "mine"',
    '["\\u006dcp_servers".loadwise]\ncommand = "mine"',
  ]) {
    assert.equal(hasUneditableServers(tomlLines(text), undefined), true, text);
  }
  const ordinary = '# "mcp\\u005fservers" = {}\n"other\\u005fkey" = "mcp\\u005fservers.loadwise"';
  assert.equal(hasUneditableServers(tomlLines(ordinary), undefined), false);
});

test('TOML headers respect quoted endings, comments and nested multiline arrays', () => {
  for (const quote of ['"', "'"]) {
    for (const count of [4, 5]) {
      const triple = quote.repeat(3);
      const prefix = `# [mcp_servers.loadwise]\nmessages = [${triple}\ncontent${quote.repeat(count)}, ${triple}\nmessage${triple}]\n`;
      const header = '[mcp_servers.loadwise] # keep this comment';
      const body = 'args = [ # ]\n  ["]"],\n  [\n    ["["],\n  ],\n]\ncommand = "old"\n';
      const suffix = '[mcp_servers.other]\ncommand = "other"\n';
      const text = prefix + header + '\n' + body + suffix;
      const lines = tomlLines(text);
      const table = ownTomlTable(lines, 'loadwise');
      assert.ok(table);
      assert.equal(hasUneditableServers(lines, table), false);
      const block = tomlBlock({ command: 'new' }, 'loadwise', table.header);
      assert.equal(withTomlTable(text, table, block), prefix + header + '\ncommand = "new"\n\n' + suffix);
    }
  }
});
