package taintcall_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestRouteValidatedNumbers(t *testing.T) {
	const fastify = "import Fastify from 'fastify';\nconst app = Fastify();\n"
	const express = "import express from 'express';\nimport { body, check, param, query, validationResult } from 'express-validator';\nconst app = express();\n"
	const enforced = "if (!validationResult(req).isEmpty()) return res.sendStatus(400); "
	for _, test := range []struct {
		name, source string
		traced       bool
	}{
		{"integer path parameter", fastify + "app.get('/u/:id', { schema: { params: { type: 'object', properties: { id: { type: 'integer' } } } } }, async (request) => { sink(request.params.id); });", false},
		{"number query field", fastify + "app.get('/u', { schema: { querystring: { properties: { page: { type: 'number' } } } } }, async (request) => { const { page } = request.query as any; sink(page); });", false},
		{"schema in a const", fastify + "const schema = { body: { properties: { id: { type: 'integer' } } } };\napp.route({ method: 'POST', url: '/u', schema, handler: async (request) => { sink((request.body as any).id); } });", false},
		{"text field", fastify + "app.get('/u/:id', { schema: { params: { properties: { id: { type: 'string' } } } } }, async (request) => { sink(request.params.id); });", true},
		{"another field", fastify + "app.get('/u/:id', { schema: { params: { properties: { other: { type: 'integer' } } } } }, async (request) => { sink(request.params.id); });", true},
		{"another part", fastify + "app.get('/u/:id', { schema: { params: { properties: { id: { type: 'integer' } } } } }, async (request) => { sink((request.query as any).id); });", true},
		{"another route", fastify + "app.get('/a/:id', { schema: { params: { properties: { id: { type: 'integer' } } } } }, async () => 1);\napp.get('/u/:id', async (request) => { sink(request.params.id); });", true},
		{"spread schema", fastify + "declare const extra: any;\napp.get('/u/:id', { schema: { params: { properties: { id: { type: 'integer' }, ...extra } } } }, async (request) => { sink(request.params.id); });", true},
		{"attached error", fastify + "app.get('/u/:id', { attachValidation: true, schema: { params: { properties: { id: { type: 'integer' } } } } }, async (request) => { sink(request.params.id); });", true},
		{"replaced validator", fastify + "app.setValidatorCompiler(() => () => true);\napp.get('/u/:id', { schema: { params: { properties: { id: { type: 'integer' } } } } }, async (request) => { sink(request.params.id); });", true},
		{"hook before validation", fastify + "app.get('/u/:id', { schema: { params: { properties: { id: { type: 'integer' } } } }, preValidation: async (request) => { sink(request.params.id); } }, async () => 1);", true},

		{"enforced isInt", express + "app.get('/u/:id', param('id').isInt({ min: 1 }), (req, res) => { " + enforced + "sink(req.params.id); });", false},
		{"enforced through a const", express + "app.get('/u/:id', [param('id').isInt()], (req, res) => { const errors = validationResult(req); if (!errors.isEmpty()) { return res.sendStatus(400); } const { id } = req.params; sink(id); });", false},
		{"converted body field", express + "app.post('/u', body('id').isInt().toInt(), (req, res) => { " + enforced + "sink(req.body.id); });", false},
		{"result never read", express + "app.get('/u/:id', param('id').isInt(), (req, res) => { sink(req.params.id); });", true},
		{"result only logged", express + "app.get('/u/:id', param('id').isInt(), (req, res) => { if (!validationResult(req).isEmpty()) console.log('bad'); sink(req.params.id); });", true},
		{"inverted result", express + "app.get('/u/:id', param('id').isInt(), (req, res) => { if (validationResult(req).isEmpty()) return; sink(req.params.id); });", true},
		{"negated isInt", express + "app.get('/u/:id', param('id').not().isInt(), (req, res) => { " + enforced + "sink(req.params.id); });", true},
		{"conditional isInt", express + "app.get('/u/:id', param('id').if(param('kind').exists()).isInt(), (req, res) => { " + enforced + "sink(req.params.id); });", true},
		{"unconverted body field", express + "app.post('/u', body('id').isInt(), (req, res) => { " + enforced + "sink(req.body.id); });", true},
		{"query field", express + "app.get('/u', query('id').isInt().toInt(), (req, res) => { " + enforced + "sink(req.query.id); });", true},
		{"field checked elsewhere", express + "app.post('/u/:id', param('id').isInt().toInt(), (req, res) => { " + enforced + "sink(req.body.id); });", true},
	} {
		project := testprogram.New(t, map[string]string{"main.ts": test.source, "sink.d.ts": "declare function sink(value: unknown): void;"})
		trace := (*taintcall.CreateTaint(project.Program)).Trace(testprogram.SinkArgument(t, project.File(t, "main.ts"), "sink"), model.SinkKindSQL, nil)
		if (trace != nil) != test.traced {
			t.Errorf("%s: traced %v, want %v", test.name, trace != nil, test.traced)
		}
	}
}
