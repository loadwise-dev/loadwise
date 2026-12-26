import express from 'express';
import { $ } from 'zx';
import * as zx from 'zx';
import { execa, $ as ex$ } from 'execa';

const app = express();
app.get('/z', async (req, res) => {
  await $`sh -c ${req.query.script}`;
  await $`ls ${req.query.dir}`;
  await $`${req.query.prog} -v`;
  await $`bash -c "echo ${req.query.x}"`;
  await $`bash -c "echo done"; ${req.query.y}`;
  await $`cmd /c dir ${req.query.d} ${req.body.e}`;
  await zx.$`sh -c ${req.body.s}`;
  await $.sync`sh -c ${req.body.s2}`;
  const sh = $;
  await sh`sh -c ${req.body.s3}`;
  await ex$`ls ${req.query.a}`;
  await ex$({ shell: true })`ls ${req.query.b} && ${req.body.c}`;
  await execa`sh -c ${req.query.q}`;
  await $`${[req.query.a, req.query.b]}`;
  res.send('ok');
});
