import type { Plugin } from 'vite';
export function buildLogger(): Plugin {
  return {
    name: 'x',
    apply: 'build',
    buildStart() {
      console.log('start');
    },
    transform() {
      console.log('t');
    },
  };
}
export function other(): Plugin {
  return {
    name: 'y',
    apply: 'serve',
    buildEnd() {
      console.log('no');
    },
  };
}
function helper() {
  console.log('helper');
}
export function third(): Plugin {
  return {
    name: 'z',
    apply: 'build',
    writeBundle() {
      helper();
    },
  };
}
