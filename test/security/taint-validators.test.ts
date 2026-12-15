// Runtime validation as a sanitizer: Nest parsing pipes, class-validator DTOs behind
// ValidationPipe, and zod, joi, yup and valibot schemas. Every case is checked with and without the
// installed types.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, withContext, sinkArgument, localFiles, stubs } from './helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { withProgram } from '../performance/helpers.js';
import type { SourceFile } from 'typescript';
import type { SecurityRuleContext, SinkKind } from '../../lib/shared/types.js';

// The trace label at sink(), or null when clean; asserts that the run without types traces nothing
// extra.
function tracedLabel(source: string, files: Record<string, string>, sinkKind: SinkKind = 'sql') {
  const labelWith = (programFiles: Record<string, string>) =>
    withContext(
      source,
      programFiles,
      (context: SecurityRuleContext, sourceFile: SourceFile) =>
        context.taint.trace(sinkArgument(sourceFile), sinkKind)?.label ?? null,
    );
  const typed = labelWith(files);
  const untyped = labelWith(localFiles(files));
  assert.ok(untyped === null || untyped === typed, 'traced only without types');
  return typed;
}

const nestFiles = { ...stubs.nest, ...stubs.classValidator };

test('Nest parsing pipes on @Param and @Query sanitize the value', () => {
  const controller = (parameter: string) =>
    [
      "import { Controller, Get, Param, Query, ParseIntPipe, ParseFloatPipe, ParseBoolPipe, ParseUUIDPipe, ParseEnumPipe } from '@nestjs/common';",
      'declare function sink(value: unknown): void;',
      'enum Sort { Asc = "asc" }',
      `@Controller() class Items { @Get() find(${parameter}) { sink(\`\${value}\`); } }`,
    ].join('\n');
  for (const pipe of [
    'ParseIntPipe',
    'ParseFloatPipe',
    'ParseBoolPipe',
    'new ParseUUIDPipe()',
    'new ParseEnumPipe(Sort)',
  ]) {
    assert.equal(tracedLabel(controller(`@Param('id', ${pipe}) value: string`), stubs.nest), null, pipe);
    assert.equal(tracedLabel(controller(`@Query('id', ${pipe}) value: string`), stubs.nest), null, pipe);
  }
  assert.equal(tracedLabel(controller("@Query('id') value: string"), stubs.nest), "@Query('id') value");
});

interface DtoControllerOptions {
  globalPipe?: boolean;
  methodPipe?: boolean;
  dtoName?: string;
  field: string;
  extra?: string;
}

function dtoController({
  globalPipe = true,
  methodPipe = false,
  dtoName = 'CreateDto',
  field,
  extra = '',
}: DtoControllerOptions) {
  return [
    "import { Body, Controller, Post, UsePipes, ValidationPipe } from '@nestjs/common';",
    "import { PartialType } from '@nestjs/mapped-types';",
    "import { IsEmail, IsInt, IsString, IsUUID, Matches, ValidateIf } from 'class-validator';",
    'declare function sink(value: unknown): void;',
    'declare const app: { useGlobalPipes(...pipes: unknown[]): void };',
    globalPipe ? 'app.useGlobalPipes(new ValidationPipe({ whitelist: true }));' : '',
    'class CreateDto {',
    '  @IsInt() count!: string;',
    '  @IsUUID() id!: string;',
    '  @IsString() name!: string;',
    '  @IsEmail() email!: string;',
    '  @Matches(/^[a-z]+$/) slug!: string;',
    '  @ValidateIf((dto: CreateDto) => !!dto.name) @IsUUID() parentId!: string;',
    '}',
    'class UpdateDto extends PartialType(CreateDto) {}',
    extra,
    `@Controller() class Items { ${methodPipe ? '@UsePipes(new ValidationPipe())' : ''} @Post() save(@Body() dto: ${dtoName}) { sink(dto.${field}); } }`,
  ].join('\n');
}

test('class-validator fields are clean only for the sinks their validator closes', () => {
  assert.equal(tracedLabel(dtoController({ field: 'id' }), nestFiles), null);
  assert.equal(tracedLabel(dtoController({ field: 'count' }), nestFiles), null);
  assert.equal(tracedLabel(dtoController({ field: 'slug' }), nestFiles), null);
  assert.equal(tracedLabel(dtoController({ field: 'name' }), nestFiles), '@Body() dto.name');
  assert.equal(tracedLabel(dtoController({ field: 'email' }), nestFiles), '@Body() dto.email');
  assert.equal(tracedLabel(dtoController({ field: 'email' }), nestFiles, 'html'), null);
  assert.equal(tracedLabel(dtoController({ field: 'parentId' }), nestFiles), '@Body() dto.parentId');
  assert.equal(tracedLabel(dtoController({ field: 'id', dtoName: 'UpdateDto' }), nestFiles), null);
});

test('class-validator only sanitizes when ValidationPipe runs', () => {
  assert.equal(tracedLabel(dtoController({ field: 'id', globalPipe: false }), nestFiles), '@Body() dto.id');
  assert.equal(tracedLabel(dtoController({ field: 'id', globalPipe: false, methodPipe: true }), nestFiles), null);
  const provider =
    'const providers = [{ provide: APP_PIPE, useClass: ValidationPipe }]; declare const APP_PIPE: symbol;';
  assert.equal(tracedLabel(dtoController({ field: 'id', globalPipe: false, extra: provider }), nestFiles), null);
});

function expressRoute(preamble: string, body: string) {
  return [
    "import express from 'express';",
    "import { z } from 'zod';",
    "import Joi from 'joi';",
    "import * as yup from 'yup';",
    "import * as v from 'valibot';",
    'declare function sink(value: unknown): void;',
    preamble,
    'const app = express();',
    `app.post('/items', async (req, res) => { ${body} });`,
  ].join('\n');
}

const schemaFiles = { ...stubs.express, ...stubs.schemas };

function redirectLocation(source: string) {
  const lines = source.split('\n');
  const route = lines.at(-1);
  assert.ok(route);
  return { ruleId: 'open-redirect', line: lines.length, column: route.indexOf('res.redirect') + 1 };
}

test('Superstruct string and finite enum controls produce different redirect findings', () => {
  const imports = "import { create, enums, string } from 'superstruct';";
  const files = {
    ...schemaFiles,
    'node_modules/superstruct/index.d.ts': [
      'export declare function create(value: string, schema: unknown): string;',
      'export declare function enums(values: readonly string[]): unknown;',
      'export declare function string(): unknown;',
    ].join('\n'),
  };
  const open = expressRoute(imports, 'res.redirect(create(req.query.next, string()));');
  const closed = expressRoute(imports, 'res.redirect(create(req.query.next, enums(["/catalog", "/account"])));');
  const openReports = lintBothWays(open, files);
  const closedReports = lintBothWays(closed, files);
  for (const mode of ['typed', 'untyped'] as const) {
    assert.deepEqual(
      openReports[mode]
        .filter(({ ruleId }) => ruleId === 'open-redirect')
        .map(({ ruleId, line, column }) => ({ ruleId, line, column })),
      [redirectLocation(open)],
    );
    assert.ok(!closedReports[mode].some(({ ruleId }) => ruleId === 'open-redirect'));
  }
});

test('a project implementation resolved for Superstruct keeps its own return flow', () => {
  const fixtures = {
    ...schemaFiles,
    'local-superstruct.ts': [
      'export function create(value: string, _shape: unknown): string { return value; }',
      'export function enums(_values: readonly string[]): unknown { return {}; }',
    ].join('\n'),
  };
  const options = { paths: { superstruct: [packagePath('test/performance/virtual-project/local-superstruct.ts')] } };
  for (const [imports, expression] of [
    ["import { create, enums } from 'superstruct';", 'create(req.query.next, enums(["/catalog"]))'],
    ["import * as structs from 'superstruct';", 'structs.create(req.query.next, structs.enums(["/catalog"]))'],
  ]) {
    const source = expressRoute(imports, `res.redirect(${expression});`);
    const findings = withProgram(source, fixtures, analyzeFile, options);
    assert.deepEqual(
      findings
        .filter(({ ruleId }) => ruleId === 'open-redirect')
        .map(({ ruleId, line, column }) => ({ ruleId, line, column })),
      [redirectLocation(source)],
    );
  }
});

test('Superstruct preserves request provenance unless a verified output schema closes it', () => {
  const preamble = [
    "import { create as checkShape, integer, enums } from 'superstruct';",
    "import * as structs from 'superstruct';",
    'declare const dynamicChoices: string[];',
    'const shape = structs.object({ page: integer(), query: structs.string(), order: enums(["latest", "oldest"]) });',
    'const openShape = structs.type({ page: integer() });',
  ].join('\n');
  const trace = (argument: string, sinkKind: SinkKind = 'sql') =>
    tracedLabel(expressRoute(preamble, `sink(${argument});`), schemaFiles, sinkKind);
  assert.equal(trace('checkShape(req.query.q, structs.string())'), 'req.query.q');
  assert.equal(trace('checkShape(req.query.q, enums(dynamicChoices))'), 'req.query.q');
  assert.equal(trace('checkShape(req.query.q, structs.refine(structs.string(), "custom", () => true))'), 'req.query.q');
  assert.equal(trace('checkShape(req.query.q, integer())'), null);
  assert.equal(trace('checkShape(req.query.order, enums(["latest", "oldest"]))'), null);
  assert.equal(trace('structs.mask(req.query, shape).page'), null);
  assert.equal(trace('structs.mask(req.query, shape).query', 'url'), 'req.query');
  assert.equal(trace('structs.mask(req.query, shape).order'), null);
  assert.equal(trace('structs.mask(req.query, openShape).unknown'), 'req.query');
  const shadowed = expressRoute(preamble, 'const integer = structs.string; sink(checkShape(req.query.q, integer()));');
  assert.equal(tracedLabel(shadowed, schemaFiles), 'req.query.q');
});

const zodQuery = [
  'const Query = z.object({',
  '  id: z.string().uuid(), page: z.coerce.number(), sort: z.enum(["asc", "desc"]),',
  '  slug: z.string().regex(/^[a-z-]+$/), q: z.string().trim().min(1), any: z.string().regex(/^a/),',
  '});',
].join('\n');

test('zod output is clean for numeric, enum, uuid and closed-regex fields and tainted for plain strings', () => {
  for (const field of ['id', 'page', 'sort', 'slug']) {
    assert.equal(
      tracedLabel(expressRoute(zodQuery, `sink(Query.parse(req.query).${field});`), schemaFiles),
      null,
      field,
    );
  }
  assert.equal(tracedLabel(expressRoute(zodQuery, 'sink(Query.parse(req.query).q);'), schemaFiles), 'req.query');
  assert.equal(tracedLabel(expressRoute(zodQuery, 'sink(Query.parse(req.query).any);'), schemaFiles), 'req.query');
  assert.equal(tracedLabel(expressRoute('', 'sink(z.string().parse(req.query.q));'), schemaFiles), 'req.query.q');
  assert.equal(tracedLabel(expressRoute('', 'sink(z.string().uuid().parse(req.query.q));'), schemaFiles), null);
  const safe = (field: string) =>
    `const result = Query.safeParse(req.query); if (result.success) sink(result.data.${field});`;
  assert.equal(tracedLabel(expressRoute(zodQuery, safe('q')), schemaFiles), 'req.query');
  assert.equal(tracedLabel(expressRoute(zodQuery, safe('id')), schemaFiles), null);
});

test('recognized parsers retain unconstrained outputs and distinguish known fields from extra fields', () => {
  const parse = (schema: string, access = '') =>
    tracedLabel(expressRoute('', `sink(${schema}.parse(req.body)${access});`), schemaFiles);
  assert.equal(parse('z.string().transform(text => text.trim())'), 'req.body');
  assert.equal(parse('z.number().transform(value => String(value))'), 'req.body');
  assert.equal(parse('z.number().positive().multipleOf(2)'), null);
  for (const schema of ['z.looseObject({ count: z.number() })', 'z.object({ count: z.number() }).passthrough()']) {
    assert.equal(parse(schema, '.label'), 'req.body');
    assert.equal(parse(schema, '.count'), null);
  }
  assert.equal(parse("z.looseObject({ ['count']: z.number() })", '.count'), null);
  const yupOutput = (modifier: string) =>
    tracedLabel(
      expressRoute('', `sink(yup.string().transform(value => value.trim())${modifier}.validateSync(req.body.id));`),
      schemaFiles,
    );
  assert.equal(yupOutput('.uuid()'), null);
  assert.equal(yupOutput(''), 'req.body.id');
  assert.equal(parse('z.object({ count: z.number() })', '.label'), null);
  const joiResult = (value: string) =>
    tracedLabel(
      expressRoute(
        `const schema = Joi.object({ unsafe: Joi.string(), value: ${value} });`,
        'sink(schema.validate(req.body).value.value);',
      ),
      schemaFiles,
    );
  const referenced = "Joi.number().allow(Joi.ref('unsafe')).positive()";
  assert.equal(joiResult(referenced), 'req.body');
  for (const modifier of ['.strip()', '.strip(true)', '.strip().positive()'])
    assert.equal(joiResult(referenced + modifier), null, modifier);
  for (const modifier of ['.strip(false)', '.strip().strip(false)'])
    assert.equal(joiResult(referenced + modifier), 'req.body', modifier);
  for (const literal of ['null', 'true', 'false'])
    assert.equal(joiResult(`Joi.number().allow(${literal}).positive()`), null, literal);
  for (const modifier of ['.strip().raw()', ".result('raw')", ".strip().result('raw')"])
    assert.equal(joiResult('Joi.number()' + modifier), 'req.body', modifier);
  for (const modifier of ['.raw().strip()', ".result('strip')", '.strip().raw(false)'])
    assert.equal(joiResult('Joi.number()' + modifier), null, modifier);
  assert.equal(joiResult('Joi.string().strip().raw(false)'), 'req.body');
  const extraJoiField = (setting: string, suffix = '') =>
    tracedLabel(
      expressRoute(
        `const schema = Joi.object({ count: Joi.number() }).unknown(${setting})${suffix};`,
        'sink(schema.validate(req.body).value.label);',
      ),
      schemaFiles,
    );
  for (const setting of ['', 'true']) assert.equal(extraJoiField(setting), 'req.body');
  assert.equal(extraJoiField('false'), null);
  assert.equal(extraJoiField('true', '.strict()'), 'req.body');
  assert.equal(extraJoiField('false', '.strict()'), null);
  const transformed = 'z.string().transform(text => text.trim()).safeParse(req.body.label)';
  assert.equal(tracedLabel(expressRoute('', `sink(${transformed}.data);`), schemaFiles), 'req.body.label');
  assert.equal(tracedLabel(expressRoute('', `sink(${transformed}.success);`), schemaFiles), null);
});

test('schema output metadata is independent of payload fields and raw numeric validation respects strict mode', () => {
  const parsed = 'z.object({ success: z.string() }).transform(item => item).safeParse({success: req.body.success})';
  const trace = (body: string) => tracedLabel(expressRoute('', body), schemaFiles);
  assert.equal(trace(`sink(${parsed}.success);`), null);
  assert.equal(trace(`sink(${parsed}.data.success);`), 'req.body.success');
  assert.equal(trace(`const {success} = ${parsed}; sink(success);`), null);
  assert.equal(trace(`const {data: { success }} = ${parsed}; sink(success);`), 'req.body.success');
  const namedRaw = (modifier: string) =>
    tracedLabel(
      expressRoute(
        `const amount = Joi.number(); const schema = Joi.object({ value: amount${modifier}.raw() });`,
        'sink(schema.validate(req.body).value.value);',
      ),
      schemaFiles,
    );
  assert.equal(namedRaw(''), 'req.body');
  assert.equal(namedRaw('.strict()'), null);
  assert.equal(trace('sink(await Joi.number().strict().raw().validateAsync(req.body.count));'), null);
  assert.equal(trace('sink(await Joi.number().raw().validateAsync(req.body.count));'), 'req.body.count');
});

test('closed schema checks do not cover dynamic fallbacks, transforms or unrestricted prototype keys', () => {
  const label = (expression: string, kind: SinkKind = 'sql') =>
    tracedLabel(expressRoute('', `sink(${expression});`), schemaFiles, kind);
  assert.ok(label('await Joi.string().alphanum().validateAsync(req.body.key)', 'proto-key'));
  assert.equal(label('await Joi.string().alphanum().validateAsync(req.body.key)'), null);
  assert.ok(label('z.literal(req.body.allowed).parse(req.body.value)'));
  assert.equal(label('z.literal("fixed").parse(req.body.value)'), null);
  assert.ok(label('z.number().catch(req.body.fallback).parse(req.body.value)'));
  assert.equal(label('z.number().catch(req.body.fallback).parse("invalid")'), 'req.body.fallback');
  assert.equal(label('z.string().default(req.body.fallback).parse(undefined)'), 'req.body.fallback');
  assert.ok(label('z.string().uuid().default(req.body.fallback).parse(req.body.value)'));
  assert.equal(label('z.number().catch(0).parse(req.body.value)'), null);
  assert.ok(
    label('v.parse(v.pipe(v.string(), v.uuid(), v.transform(value => value + req.body.tail)), req.body.value)'),
  );
  assert.equal(label('v.parse(v.pipe(v.string(), v.transform(value => value), v.uuid()), req.body.value)'), null);
});

test('a rule reports the location of a request value preserved by a schema transform', () => {
  const check = (schema: string) =>
    lintBothWays(
      expressRoute("import { exec } from 'node:child_process';", `exec(${schema}.parse(req.body.label));`),
      schemaFiles,
    )
      .typed.filter(({ ruleId }) => ruleId === 'command-injection')
      .map(({ ruleId, line }) => [ruleId, line]);
  assert.deepEqual(check('z.string().transform(value => value.trim())'), [['command-injection', 9]]);
  assert.deepEqual(check('z.number()'), []);
});

test('a schema imported from a project file is read the same way', () => {
  const source = expressRoute(
    "import { Query } from './schemas';",
    'const { q, id } = Query.parse(req.query); sink(q);',
  );
  const files = { ...schemaFiles, 'schemas.ts': `import { z } from 'zod';\nexport ${zodQuery}` };
  assert.equal(tracedLabel(source, files), 'req.query');
  assert.equal(tracedLabel(source.replace('sink(q)', 'sink(id)'), files), null);
});

test('joi, yup and valibot schemas narrow the same way', () => {
  const joi =
    'const schema = Joi.object({ id: Joi.string().guid(), q: Joi.string(), kind: Joi.string().valid("a", "b") });';
  const joiBody = (field: string) => `const { value } = schema.validate(req.body); sink(value.${field});`;
  assert.equal(tracedLabel(expressRoute(joi, joiBody('q')), schemaFiles), 'req.body');
  assert.equal(tracedLabel(expressRoute(joi, joiBody('id')), schemaFiles), null);
  assert.equal(tracedLabel(expressRoute(joi, joiBody('kind')), schemaFiles), null);
  const yupSchema = 'const schema = yup.object({ n: yup.number(), q: yup.string() });';
  const yupBody = (field: string) => `const value = await schema.validate(req.body); sink(value.${field});`;
  assert.equal(tracedLabel(expressRoute(yupSchema, yupBody('q')), schemaFiles), 'req.body');
  assert.equal(tracedLabel(expressRoute(yupSchema, yupBody('n')), schemaFiles), null);
  const valibot = 'const Schema = v.object({ id: v.pipe(v.string(), v.uuid()), q: v.string() });';
  const valibotBody = (field: string) => `const output = v.parse(Schema, req.body); sink(output.${field});`;
  assert.equal(tracedLabel(expressRoute(valibot, valibotBody('q')), schemaFiles), 'req.body');
  assert.equal(tracedLabel(expressRoute(valibot, valibotBody('id')), schemaFiles), null);
});
test('schema field projections distinguish dynamic keys and dynamic choices from literal checks', () => {
  const schema = 'const parser = z.object({id:z.number(), q:z.string()}); declare const key:string;';
  assert.equal(tracedLabel(expressRoute(schema, 'sink(parser.parse(req.body)[key]);'), schemaFiles), 'req.body');
  assert.equal(tracedLabel(expressRoute(schema, 'sink(parser.parse(req.body).id);'), schemaFiles), null);
  assert.equal(
    tracedLabel(expressRoute('declare const choices:string[];', 'sink(z.enum(choices).parse(req.body));'), schemaFiles),
    'req.body',
  );
  const imports = "import {parse as decode, pipe, uuid, string} from 'valibot';";
  assert.equal(tracedLabel(expressRoute(imports, 'sink(decode(string(),req.body));'), schemaFiles), 'req.body');
  assert.equal(tracedLabel(expressRoute(imports, 'sink(decode(pipe(string(),uuid()),req.body));'), schemaFiles), null);
});
