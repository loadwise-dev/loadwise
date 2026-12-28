import express from 'express';
import vm from 'vm';
import ejs from 'ejs';
import pug from 'pug';
import Handlebars from 'handlebars';
import _ from 'lodash';
import nunjucks from 'nunjucks';
import serialize from 'node-serialize';
import { unserialize } from 'node-serialize';
import { LdapClient } from 'x';
import { Client, createClient } from 'ldapjs';
import * as ldapts from 'ldapts';

const app = express();

app.post('/e', (req, res) => {
  eval(req.body.code);
  new Function(req.body.code);
  new Function('a', req.body.body);
  new Function(...req.body.parts);
  setTimeout(req.body.code, 10);
  setTimeout(() => 1, 10);
  window.eval(req.body.code);
  globalThis['eval'](req.query.c);
  (0, eval)(req.query.c);
  const ev = eval;
  ev(req.query.c);
  require(req.query.m);
  import(req.query.m);
  vm.runInNewContext(req.body.s);
  vm.runInThisContext(req.body.s);
  new vm.Script(req.body.s);
  vm.compileFunction(req.body.f);
  eval('1+1');
  res.send('ok');
});

app.post('/t', (req, res) => {
  ejs.render(req.body.tpl);
  ejs.render('<%= a %>', req.body);
  pug.compile(req.body.tpl);
  Handlebars.compile(req.body.t);
  _.template(req.body.t);
  nunjucks.renderString(req.body.t, {});
  serialize.unserialize(req.body.p);
  unserialize(req.query.p);
  res.send('ok');
});

function evalParam(code: string) {
  eval(code);
  new Function(code);
  new Function('x', `return ${code}`);
  setTimeout(code, 1);
}
export const f = (cb) => JSON.parse('{}', (k, v) => eval(v));

app.get('/l', (req, res) => {
  const client = new Client({ url: 'ldap://x' });
  const c2 = createClient({ url: 'ldap://y' });
  client.search('dc=x', { filter: `(uid=${req.query.u})` });
  c2.search('dc=x', { filter: req.query.f, scope: 'sub' });
  c2.search('dc=x', req.query.f);
  const options = { filter: `(cn=${req.body.cn})` };
  client.search('dc=x', options);
  client.search('dc=x', { filter: 'a', ...{ filter: req.query.zz } });
  client.search('dc=x', { filter: `(a=${req.query.q})`, ...{} });
  const lc = new ldapts.Client({ url: 'x' });
  lc.search('dc=x', { filter: req.query.u });
  res.send('ok');
});
