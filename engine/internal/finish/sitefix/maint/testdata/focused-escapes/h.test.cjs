const test = require('node:test');
const { describe } = test;
test.describe = wrap;

describe.only('x', () => {});
