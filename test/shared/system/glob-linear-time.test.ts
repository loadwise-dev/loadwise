import assert from 'node:assert/strict';
import test from 'node:test';
import { globExpression } from '../../../lib/shared/system/glob.js';
import { assertLinearTime } from '../linear-time.js';

const fullPathLength = 12_800;
const repetitions = 200;

// A regular expression of eight `*` backtracks through every split of a near-miss path, which grows with the eighth
// power of its length.
test('patterns of many wildcards match in time linear in the path', () => {
  const pattern = '*a'.repeat(8) + 'b';
  const expression = globExpression(pattern);
  assert.equal(expression.test('a'.repeat(fullPathLength)), false);
  assert.equal(expression.test('a'.repeat(fullPathLength) + 'b'), true);
  assertLinearTime((scale) => {
    const path = 'a'.repeat(fullPathLength * scale);
    for (let repetition = 0; repetition < repetitions; repetition++) {
      expression.test(path);
    }
  }, 'many-wildcard glob');
});

// Many alternatives of separate wildcards reach many distinct state sets. Past the cache limits the matcher keeps
// computing steps without retaining them, and still answers correctly.
test('a pattern past the step cache limits still matches correctly', () => {
  const pattern = '{' + '*,'.repeat(1999) + '*}' + '{*a*b*c*d*e*f*g*h,*A*B*C*D*E*F*G*H,*0*1*2*3*4*5*6*7}';
  const expression = globExpression(pattern);
  const alphabets = ['abcdefgh', 'ABCDEFGH', '01234567'];
  let seed = 1;
  const next = (bound: number) => {
    seed = (seed * 1_103_515_245 + 12_345) % 2_147_483_648;
    return seed % bound;
  };
  for (let round = 0; round < 200; round++) {
    const positions = [0, 0, 0];
    let path = '';
    while (path.length < 24) {
      const alphabet = next(3);
      path += alphabets[alphabet][positions[alphabet]++ % 8];
    }
    expression.test(path);
  }
  assert.equal(expression.test('xaxbxcxdxexfxgxh'), true);
  assert.equal(expression.test('xaxbxcxdxexfxgx'), false);
});

test('the linear matcher keeps the glob dialect', () => {
  assert.equal(globExpression('src/*.ts').test('src/a.ts'), true);
  assert.equal(globExpression('src/*.ts').test('src/a/b.ts'), false);
  assert.equal(globExpression('src/**/*.ts').test('src/a.ts'), true);
  assert.equal(globExpression('src/**/*.ts').test('src/a/b/c.ts'), true);
  assert.equal(globExpression('**').test('a\nb'), false);
  assert.equal(globExpression('*').test('a\nb'), true);
  // Without the m flag, a JavaScript `$` matches only at the very end, so the earlier compiled patterns rejected a
  // final line terminator too.
  assert.equal(/^a$/.test('a\n'), false);
  assert.equal(globExpression('a').test('a\n'), false);
  assert.equal(globExpression('a?c').test('abc'), true);
  assert.equal(globExpression('a?c').test('a/c'), false);
  assert.equal(globExpression('{src,lib}/*.{ts,js}').test('lib/a.js'), true);
  assert.equal(globExpression('{src,lib}/*.{ts,js}').test('test/a.js'), false);
  assert.equal(globExpression('a.b').test('axb'), false);
  assert.equal(globExpression('').test(''), true);
});

test('long chains of optional groups and very wide brace groups compile and match', () => {
  const optionalChain = globExpression('{,a}'.repeat(5000) + 'b');
  assert.equal(optionalChain.test('a'.repeat(100) + 'b'), true);
  assert.equal(optionalChain.test('a'.repeat(100) + 'c'), false);
  const wide = globExpression('{' + Array.from({ length: 200_000 }, (_, index) => `x${index}`).join(',') + '}');
  assert.equal(wide.test('x199999'), true);
  assert.equal(wide.test('y1'), false);
});
