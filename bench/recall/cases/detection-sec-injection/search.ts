// Search routes that build regular expressions from the query string.
import express from 'express';
import escapeStringRegexp from 'escape-string-regexp';
import { escapeRegExp } from 'lodash';

const app = express();
const titles = ['Annual report', 'Quarterly report'];

app.get('/titles', (req, res) => {
  const pattern = new RegExp(String(req.query.q), 'i'); // expect: regex-from-input
  res.json(titles.filter((title) => pattern.test(title)));
});

app.get('/titles/escaped', (req, res) => {
  const pattern = new RegExp(escapeStringRegexp(String(req.query.q)), 'i'); // clean: regex-from-input
  res.json(titles.filter((title) => pattern.test(title)));
});

app.get('/titles/prefix', (req, res) => {
  const pattern = new RegExp(`^${escapeRegExp(String(req.query.q))}`); // clean: regex-from-input
  res.json(titles.filter((title) => pattern.test(title)));
});
