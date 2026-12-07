// Media and backup routes that run shell tools through cross-spawn, execa and zx.
import express from 'express';
import spawn from 'cross-spawn';
import { $ } from 'execa';
import { $ as zx } from 'zx';

export const commands = express.Router();

commands.post('/thumbnails', (req, res) => {
  spawn('sh', ['-c', `convert ${req.body.file} thumb.png`]); // expect: command-injection
  res.json({ ok: true });
});

commands.post('/archives', async (req, res) => {
  await $`sh -c ${req.body.script}`; // expect: command-injection
  res.json({ ok: true });
});

commands.get('/listing', async (req, res) => {
  const { stdout } = await $({ shell: true })`ls ${req.query.dir}`; // expect: command-injection
  res.send(stdout);
});

commands.post('/restore', async (req, res) => {
  await zx`bash -c ${req.body.command}`; // expect: command-injection
  res.json({ ok: true });
});

commands.get('/files', async (req, res) => {
  const { stdout } = await $`ls ${req.query.dir}`; // clean: command-injection
  res.send(stdout);
});

commands.get('/sizes', async (req, res) => {
  const { stdout } = await zx`du -sh ${req.query.dir}`; // clean: command-injection
  res.send(stdout);
});

commands.post('/logs', (req, res) => {
  spawn('git', ['log', String(req.body.ref)]); // clean: command-injection
  res.json({ ok: true });
});
