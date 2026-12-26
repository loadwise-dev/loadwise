import express from 'express';
import * as cp from 'child_process';
import * as util from 'util';
import { spawn, spawnSync } from 'node:child_process';
import { $ } from 'zx';
import { execa } from 'execa';
import * as ldapjs from 'ldapjs';
import vm from 'node:vm';

const app = express();
const pexec = util.promisify(cp.exec);
const crossSpawn = require('cross-spawn').spawn;
const lib = require('cross-spawn');

app.get('/m', async (req, res) => {
  await pexec(`rm ${req.query.p}`);
  crossSpawn('sh', ['-c', req.query.c]);
  lib.sync(req.query.exe, []);
  const options: any = { cwd: '/' };
  options.shell = true;
  spawn('ls', [req.query.a], options);
  const later: any = {};
  spawn('ls', [req.query.a], later);
  later.shell = true;
  function inner() {
    const o: any = { shell: false };
    helper(o);
    spawn('ls', [req.query.b], o);
  }
  function helper(o: any) {
    o.shell = true;
  }
  const o5: any = { shell: true };
  o5.shell = false;
  spawn('ls', [req.query.a], o5);
  const o6: any = { shell: false };
  o6['shell'] = true;
  spawn('ls', [req.query.a], o6);
  const o7: any = { shell: false };
  o7[req.query.key] = true;
  spawn('ls', [req.query.a], o7);
  spawnSync('powershell', ['-Command', req.query.ps]);
  spawnSync('pwsh', ['-NoProfile', '-enc', req.query.ps2]);
  spawnSync('/bin/zsh', ['-xc', req.query.z]);
  spawnSync('C:\\Windows\\cmd.exe', ['/k', 'echo', req.query.k1, req.query.k2]);
  execa('node', ['x.js', req.query.n], { shell: 'bash' });
  execa('node', ['x.js', req.query.n], { shell: '' });
  execa('node', [req.query.n], { shell: req.query.sh });
  await $`bash -c "echo ${req.query.a} ${req.query.b}" ${req.query.c}`;
  await $`sh -c 'echo ${req.query.a}'; ${req.query.d}`;
  await $`bash -c "echo \"${req.query.q}\"; ls"`;
  await $`sh -c ${req.query.s1} ${req.query.s2}`;
  await $`powershell -Command ${req.query.p1} ${req.query.p2}`;
  await $`ls ${req.query.a}${req.query.b} x${req.query.c}`;
  res.send('ok');
});

app.get('/n', (req, res) => {
  const me = (a: string) => a;
  const c1 = ldapjs.createClient({ url: 'x' });
  const base: any = { filter: `(a=${req.query.a})` };
  const mid: any = { ...base, scope: 'sub' };
  const top: any = { ...mid, ...base };
  c1.search('b', top);
  const cyc: any = { ...cyc2 };
  const cyc2: any = { ...cyc };
  c1.search('b', cyc);
  c1.search('b', { filter, scope: 1 });
  const filter = req.query.f;
  const ev = eval;
  const ev2 = ev;
  ev2(req.query.alias);
  const w: any = window;
  (w as any).eval(req.query.w);
  global.setInterval(req.query.t, 3);
  self['setTimeout'](req.query.t2);
  vm.runInContext(req.query.rc, {});
  new Function(`return ${req.query.fn}`);
  eval(...['1', req.query.x]);
  eval(...[req.query.y, '2']);
  eval(`${req.query.z}`);
  eval(req.query.q as string);
  eval(req.query.q2!);
  eval?.(req.query.opt);
  const { eval: e3 } = globalThis;
  e3(req.query.destructured);
  res.send('ok');
});
