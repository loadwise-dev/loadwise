import assert from 'node:assert/strict';
import test from 'node:test';
import {
  hasUneditableServers,
  ownTomlTable,
  tomlBlock,
  tomlLines,
  withTomlTable,
} from '../../../lib/shared/agent/agent-toml.js';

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
