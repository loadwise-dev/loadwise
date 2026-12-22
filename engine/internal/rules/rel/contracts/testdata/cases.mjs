// Hand-written projects for the recorded contract cases: each is a base commit and the working tree after it.
const bom = '\uFEFF';
const crlf = (text) => text.replaceAll('\n', '\r\n');

const controller = `import { Body, Controller, Get, Post } from '@nestjs/common';
import { CreateDto, UserDto } from './dto';
@Controller('users')
export class UsersController {
  @Get() list(): Promise<UserDto[]> { return null; }
  @Post() create(@Body() body: CreateDto): Promise<UserDto> { return null; }
}
`;
const dtoBefore = `export class UserDto { 'né': string; kind: 'a' | 'b'; gone?: number; /* 😀 */ age: string; }
export class CreateDto { name?: string; role: 'admin' | 'user'; }
`;
const dtoAfter = `export class UserDto { kind: 'a' | 'b' | 'c'; /* 😀 */ age: number | null; }
export class CreateDto { name: string; role: 'admin'; extra: boolean; }
`;
const pipe = 'app.useGlobalPipes(new ValidationPipe({ whitelist: true, forbidNonWhitelisted: true }));\n';

const factory = "import { initTRPC } from '@trpc/server';\nexport const t = initTRPC.create();\n";
const routerBefore = `import { z } from 'zod';
import { t } from './factory.js';
export const appRouter = t.router({
  'é😀': t.procedure.query(() => null),
  get: t.procedure.input(z.object({ id: z.string() })).query(() => null),
  old: t.procedure.query(() => null),
});
`;
const routerAfter = `import { z } from 'zod';
import { t } from './factory.js';
export const appRouter = t.router({
  'é😀': t.procedure.mutation(() => null),
  get: t.procedure.input(z.object({ id: z.string().min(3), more: z.number() })).query(() => null),
});
`;

const types = 'syntax = "proto3";\npackage shop;\nmessage Money { int64 units = 1; }\n';
const protoBefore = `syntax = "proto3";
package shop;
import "types.proto";
// é😀
service Orders { rpc Get (Order) returns (Order); rpc Drop (Order) returns (Order); }
message Order { string id = 1; Money price = 2; map<string, int32> counts = 3; }
`;
const protoAfter = `syntax = "proto3";
package shop;
import "types.proto";
// é😀
service Orders { rpc Get (Order) returns (Order); }
message Order { int32 id = 1; string price = 2; map<string, string> counts = 3; }
`;

const yamlBefore = `openapi: 3.0.0
paths:
  /é:
    get:
      responses:
        "200":
          content:
            application/json:
              schema: {type: object, properties: {"😀": {type: string}, keep: &k {type: string}, other: *k}}
  /gone:
    get: {responses: {"200": {description: ok}}}
`;
const yamlAfter = `openapi: 3.0.0
paths:
  /é:
    get:
      responses:
        "200":
          content:
            application/json:
              schema: {type: object, properties: {keep: &k {type: integer}, other: *k}}
`;

const json = (paths) => JSON.stringify({ openapi: '3.0.0', paths }, null, 2) + '\n';
const operation = { get: { responses: { 200: { description: 'ok' } } } };
const openapi = json({ '/a': operation });

const project = (name, before, after, directory = '') => ({ name, directory, before, after });

export default [
  project('dto properties', { 'src/users.controller.ts': controller, 'src/dto.ts': dtoBefore, 'src/main.ts': pipe }, { 'src/users.controller.ts': controller, 'src/dto.ts': dtoAfter, 'src/main.ts': pipe }),
  project('dto with CRLF and byte order mark', { 'src/users.controller.ts': bom + crlf(controller), 'src/dto.ts': bom + crlf(dtoBefore) }, { 'src/users.controller.ts': bom + crlf(controller), 'src/dto.ts': bom + crlf(dtoAfter) }),
  project('dto file removed and controller added', { 'src/dto.ts': dtoBefore }, { 'src/users.controller.ts': controller }),
  project('dto with broken syntax', { 'src/users.controller.ts': controller, 'src/dto.ts': dtoBefore }, { 'src/users.controller.ts': controller, 'src/dto.ts': 'export class UserDto { kind: ; age\nexport class CreateDto {' }),
  project('trpc routes', { 'src/factory.ts': factory, 'src/router.ts': routerBefore }, { 'src/factory.ts': factory, 'src/router.ts': routerAfter }),
  project('trpc with CRLF and byte order mark', { 'src/factory.ts': bom + crlf(factory), 'src/router.ts': bom + crlf(routerBefore) }, { 'src/factory.ts': bom + crlf(factory), 'src/router.ts': bom + crlf(routerAfter) }),
  project('trpc router removed and added', { 'src/factory.ts': factory, 'src/router.ts': routerBefore }, { 'src/factory.ts': factory, 'src/other.ts': 'export const value = 1;\n' }),
  project('trpc broken factory', { 'src/factory.ts': factory, 'src/router.ts': routerBefore }, { 'src/factory.ts': 'export const t = ;', 'src/router.ts': routerBefore + ' ' }),
  project('trpc broken router', { 'src/factory.ts': factory, 'src/router.ts': routerBefore }, { 'src/factory.ts': factory, 'src/router.ts': 'export const appRouter = t.router({' }),
  project('protobuf changes', { 'api/shop.proto': protoBefore, 'api/types.proto': types }, { 'api/shop.proto': protoAfter, 'api/types.proto': types }),
  project('protobuf with CRLF and byte order mark', { 'api/shop.proto': bom + crlf(protoBefore), 'api/types.proto': bom + crlf(types) }, { 'api/shop.proto': bom + crlf(protoAfter), 'api/types.proto': bom + crlf(types) }),
  project('protobuf removed, added and import missing', { 'api/shop.proto': protoBefore, 'api/types.proto': types }, { 'api/types.proto': types, 'api/new.proto': 'import "nowhere.proto";\n' }),
  project('protobuf broken', { 'api/shop.proto': protoBefore }, { 'api/shop.proto': 'service Orders { rpc Get (' }),
  project('yaml changes', { 'openapi.yaml': yamlBefore }, { 'openapi.yaml': yamlAfter }),
  project('yaml with CRLF and byte order mark', { 'openapi.yml': bom + crlf(yamlBefore) }, { 'openapi.yml': bom + crlf(yamlAfter) }),
  project('yaml broken', { 'openapi.yaml': yamlBefore }, { 'openapi.yaml': 'openapi: 3.0.0\npaths: [\n' }),
  project('yaml duplicate key', { 'swagger.yaml': yamlBefore }, { 'swagger.yaml': 'a: 1\na: 2\n' }),
  project('yaml recursive alias', { 'openapi.yaml': yamlBefore }, { 'openapi.yaml': 'item: &item { child: *item }\n' }),
  project('yaml base broken', { 'openapi.yaml': 'a: [' }, { 'openapi.yaml': yamlAfter }),
  project('json broken', { 'openapi.json': openapi }, { 'openapi.json': '{"openapi": "3.0.0",\n  "paths": {,}}\n' }),
  project('json truncated', { 'openapi.json': openapi }, { 'openapi.json': '{"openapi": "3.0.0"' }),
  project('json byte order mark', { 'openapi.json': openapi }, { 'openapi.json': bom + openapi }),
  project('json non-ASCII error', { 'openapi.json': openapi }, { 'openapi.json': '{"title": "é😀é😀é😀é😀é😀é😀", x}' }),
  project('json empty', { 'openapi.json': openapi }, { 'openapi.json': '' }),
  project('json base broken', { 'openapi.json': '{]' }, { 'openapi.json': openapi }),
  project('json not a document', { 'openapi.json': openapi }, { 'openapi.json': '[1]' }),
  project('json parameters not a list', { 'openapi.json': openapi }, { 'openapi.json': json({ '/a': { get: { parameters: {}, responses: {} } } }) }),
  project('missing reference', { 'openapi.json': json({ '/a': { $ref: './gone.json#/A' } }), 'gone.json': '{"A":{}}' }, { 'openapi.json': json({ '/a': { $ref: './gone.json#/A' } }) }),
  project('broken referenced file', { 'openapi.json': json({ '/a': { $ref: './other.json#/A' } }), 'other.json': '{"A":{}}' }, { 'openapi.json': json({ '/a': { $ref: './other.json#/A' } }), 'other.json': '{' }),
  project('dependency-only change with a malformed entry', { 'openapi.json': '{', 'shared.json': '{"type":"number"}' }, { 'openapi.json': '{', 'shared.json': '{"type":"integer"}' }),
  project('unsupported schema base', { 'openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $id: 'models/base.json', $ref: 'order.json' } } } } } } } }), 'models/order.json': '{"type":"integer"}' }, { 'openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $id: 'models/base.json', $ref: 'order.json' } } } } } } } }), 'models/order.json': '{"type":"string"}' }),
  project('unchanged external reference', { 'openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: 'https://example.invalid/model' } } } } } } } }), 'shared.json': '{}' }, { 'openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: 'https://example.invalid/model' } } } } } } } }), 'shared.json': '{"type":"string"}' }),
  project('newly added entry', { 'shared.json': '{"type":"number"}' }, { 'shared.json': '{"type":"number"}', 'openapi.json': openapi }),
  project('entries sharing a reference', { 'first/openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: '../shared.json' } } } } } } } }), 'second/openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: '../shared.json' } } } } } } } }), 'shared.json': '{"type":"integer"}' }, { 'first/openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: '../shared.json' } } } } } } } }), 'second/openapi.json': json({ '/orders': { get: { responses: { 200: { content: { 'application/json': { schema: { $ref: '../shared.json' } } } } } } } }), 'shared.json': '{ "type": "integer" }' }),
  project('a folder of a repository', { 'app/openapi.json': openapi, 'app/api.proto': protoBefore }, { 'app/openapi.json': json({}), 'app/api.proto': protoAfter }, 'app'),
];
