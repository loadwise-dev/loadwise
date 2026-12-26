import express from 'express';
import { exec, execSync, spawn, execFile } from 'child_process';
import * as cp from 'child_process';
import { promisify } from 'util';
import shell from 'shelljs';
import { execa, execaCommand } from 'execa';
import crossSpawn from 'cross-spawn';

const app = express();
const run = promisify(exec);

app.get('/a', (req, res) => {
  exec(req.query.cmd);
  exec(`ls ${req.query.dir}`);
  execSync('ls ' + req.query.dir);
  cp.exec(req.body.command, { shell: true });
  run(`echo ${req.query.word}`);
  shell.exec(req.query.cmd);
  execaCommand(req.query.cmd);
  res.send('ok');
});

app.get('/b', (req, res) => {
  spawn('sh', ['-c', req.query.script]);
  spawn('bash', ['-lc', `echo ${req.query.x}`]);
  spawn('cmd.exe', ['/c', 'dir', req.query.d]);
  spawn('ls', [req.query.d]);
  spawn('ls', [req.query.d], { shell: true });
  spawn(req.query.prog, ['-v']);
  spawn(req.query.prog, ['-v'], { shell: true });
  execFile(req.body.file);
  execFile('git', ['log', req.query.ref], { shell: true });
  execa(req.query.bin, ['x']);
  execa('ls', [req.query.arg], { shell: '/bin/bash' });
  crossSpawn(req.query.cmd, ['a']);
  crossSpawn.spawn('sh', ['-c', req.query.s]);
  res.send('ok');
});

app.get('/c', (req, res) => {
  const opts = { shell: true };
  spawn('ls', [req.query.d], opts);
  const o2: any = {};
  o2.shell = true;
  spawn('ls', [req.query.d], o2);
  const o3 = { shell: true, ...req.body };
  spawn('ls', [req.query.d], o3);
  const o4 = { ...{ shell: true }, shell: false };
  spawn('ls', [req.query.d], o4);
  exec(...[req.query.cmd]);
  exec(...req.query.cmds);
  const token = String(req.query.kind);
  const [first] = String(req.query.cmdline).split(' ');
  if (/^(?:ls|pwd)$/.test(first)) exec(`echo ${first}`);
  if (/^(?:ls|pwd)$/.test(first)) exec(`echo ${first}`, { shell: true });
  exec(`printf ${first}`);
  if (/^(?:start|stop)$/.test(token)) {
    exec(`echo ${token}`);
  }
  exec(`echo ${req.query.k}`, {});
  res.send('ok');
});

function parameterised(name: string, dir) {
  exec(`ls ${name}`);
  exec('cat ' + dir);
}
export function never(x: string) {
  spawn('sh', ['-c', `echo ${x}`]);
}
