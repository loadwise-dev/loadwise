package injectionmysql

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A `string` annotation is erased, so `{ "email": { "$ne": null } }` reaches the filter unless a pipe looks at it.
func TestNestTextParametersInMongoFilters(t *testing.T) {
	const bootstrap = "import { NestFactory } from '@nestjs/core';\nimport { ValidationPipe } from '@nestjs/common';\nimport { TextPipe } from './pipes';\n" +
		"export async function start(module: any) { const app = await NestFactory.create(module); app.useGlobalPipes("
	for _, test := range []struct {
		name, class, method, parameter, main string
		want                                 int
	}{
		{"body field", "", "", "@Body('email') email: string", "", 1},
		{"optional body field", "", "", "@Body('email') email?: string", "", 1},
		{"query field", "", "", "@Query('email') email: string", "", 1},
		{"route parameter", "", "", "@Param('email') email: string", "", 0},
		{"header", "", "", "@Headers('email') email: string", "", 0},
		{"pipe on the parameter", "", "", "@Body('email', TextPipe) email: string", "", 0},
		{"pipe on the method", "", "@UsePipes(TextPipe)", "@Body('email') email: string", "", 0},
		{"pipe on the controller", "@UsePipes(new TextPipe())", "", "@Body('email') email: string", "", 0},
		{"global pipe", "", "", "@Body('email') email: string", bootstrap + "new TextPipe()); }", 0},
		{"global ValidationPipe skips a primitive body field", "", "", "@Body('email') email: string", bootstrap + "new ValidationPipe({ transform: true })); }", 1},
		{"global ValidationPipe converts a query field", "", "", "@Query('email') email: string", bootstrap + "new ValidationPipe({ transform: true })); }", 0},
		{"APP_PIPE", "", "", "@Body('email') email: string", "import { APP_PIPE } from '@nestjs/core';\nimport { TextPipe } from './pipes';\nexport const provider = { provide: APP_PIPE, useClass: TextPipe };", 0},
	} {
		files := map[string]string{
			"users.ts": "import { Body, Controller, Headers, Param, Post, Query, UsePipes } from '@nestjs/common';\n" +
				"import { Model } from 'mongoose';\nimport { TextPipe } from './pipes';\n" +
				test.class + " @Controller() export class Users { constructor(private users: Model<any>) {}\n" +
				test.method + " @Post() login(" + test.parameter + ") { return this.users.findOne({ email }); } }",
			"pipes.ts": "export class TextPipe { transform(value: unknown) { if (typeof value !== 'string') throw new Error('text'); return value; } }",
		}
		if test.main != "" {
			files["main.ts"] = test.main
		}
		project := testprogram.New(t, files)
		file := project.File(t, "users.ts")
		reports := 0
		context := securityContextOf(&rule.Context{
			Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
			Reporter: func(*rule.Context, rule.Report) { reports++ },
		})
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				NosqlCheck(node, context)
			}
		})
		if reports != test.want {
			t.Errorf("%s: %d reports, want %d", test.name, reports, test.want)
		}
	}
}
