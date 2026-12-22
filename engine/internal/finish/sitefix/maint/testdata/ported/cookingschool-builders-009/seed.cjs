'use strict';
const assert = require('node:assert');
class Store {
  save(rows, existing, registryKey) {
    for (const row of rows) {
      if (row.owned) {
        if (existing.length) {
          if (row.checked) {
            for (const [field, value] of Object.entries(row.identity))
              existing[0][field] = value;
          }
          row.count++;
        }
      }
    }
  }
}
module.exports = { Store };