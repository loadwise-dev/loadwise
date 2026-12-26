'use strict';
const assert = require('node:assert');
class Store {
  save(rows, existing, registryKey) {
    for (const row of rows) {
      if (row.owned) {
        if (existing.length) {
          if (row.checked) {
            for (const [field, value] of Object.entries(row.identity))
              assert.equal(existing[0][field], value, `Seed ownership changed: ${registryKey}`);
          }
          row.count++;
        }
      }
    }
  }
}
module.exports = { Store };