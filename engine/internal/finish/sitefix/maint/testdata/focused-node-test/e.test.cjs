const test = require('node:test');

test.describe.only('x', () => {
  test.it('y', () => {});
});
