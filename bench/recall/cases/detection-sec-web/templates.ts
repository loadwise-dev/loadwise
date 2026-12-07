// Email and page templates: renders stored layouts with eta and liquidjs.
import express from 'express';
import { Eta } from 'eta';
import { Liquid } from 'liquidjs';

const app = express();
const pages = new Eta({ views: 'views', autoEscape: true }); // clean: template-autoescape-disabled
const snippets = new Eta({ autoEscape: false }); // expect: template-autoescape-disabled
const emails = new Liquid({ root: 'emails' }); // expect: template-autoescape-disabled
const widgets = new Liquid({ root: 'widgets', outputEscape: 'escape' }); // clean: template-autoescape-disabled

app.post('/preview', (req, res) => {
  const html = pages.renderString(req.body.layout, { title: 'Preview' }); // expect: template-injection
  const greeting = snippets.renderString('<p><%= it.name %></p>', { name: req.body.name }); // clean: template-injection
  res.json({ length: html.length + greeting.length });
});

app.post('/emails/preview', async (req, res) => {
  const body = await emails.parseAndRender(req.body.template, {}); // expect: template-injection
  const card = await widgets.parseAndRender('{{ title }}', { title: req.body.title }); // clean: template-injection
  res.json({ length: body.length + card.length });
});
