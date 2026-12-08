// Proxy routes that fetch a caller-supplied URL through ky and superagent. Positives follow
// redirects; negatives turn them off so each hop can be checked.
import express from 'express';
import ky from 'ky';
import superagent from 'superagent';

const app = express();

app.get('/preview', async (req, res) => {
  res.send(await ky(String(req.query.url), { timeout: 5000 }).text()); // expect: ssrf-redirect-bypass
});

app.get('/preview/manual', async (req, res) => {
  res.send(await ky(String(req.query.url), { timeout: 5000, redirect: 'manual' }).text()); // clean: ssrf-redirect-bypass
});

app.get('/mirror', async (req, res) => {
  const response = await superagent.get(String(req.query.url)).timeout(5000); // expect: ssrf-redirect-bypass
  res.send(response.text);
});

app.get('/mirror/manual', async (req, res) => {
  const response = await superagent.get(String(req.query.url)).timeout(5000).redirects(0); // clean: ssrf-redirect-bypass
  res.send(response.text);
});
