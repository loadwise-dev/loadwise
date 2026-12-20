package datastoresevidence

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func sessionSource(source string) *ast.SourceFile {
	const fileName = "/session.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

func TestMeansNonProduction(t *testing.T) {
	for _, test := range []struct {
		condition string
		want      core.Tristate
	}{
		{"!!isDev", core.TSTrue},
		{"!isProduction", core.TSTrue},
		{"!unknown", core.TSUnknown},
		{"import.meta.env.DEV", core.TSTrue},
		{"isdev", core.TSUnknown},
		{"isDev && other", core.TSTrue},
		{"other && isProd", core.TSFalse},
		{"isDev && isProd", core.TSUnknown},
		{"isDev || other", core.TSUnknown},
		{"isDev || isTest", core.TSTrue},
		{"process.env.NODE_ENV !== 'production'", core.TSTrue},
		{"'production' == import.meta.env.MODE", core.TSFalse},
		{"'test' != process.env.NODE_ENV", core.TSFalse},
		{"'staging' === someMODE", core.TSTrue},
		{"MODE === `production`", core.TSFalse},
		{"process.env.ENV === 'local'", core.TSUnknown},
		{"process.env.NODE_ENV === ('production')", core.TSUnknown},
	} {
		condition := sessionSource(test.condition).Statements.Nodes[0].Expression()
		if got := meansNonProduction(condition); got != test.want {
			t.Errorf("%s gave %v, want %v", test.condition, got, test.want)
		}
	}
}

func TestSessionBranchPositions(t *testing.T) {
	file := sessionSource(`
		if (isProd) run(); else run();
		isTest ? run() : run();
		isDev && run();
		isProd || run();
		isDev || run();
		if (unknown) run();
	`)
	var branches []bool
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			branches = append(branches, isNonProductionBranch(node))
		}
	}
	want := []bool{false, true, true, false, true, true, false, false}
	if !slices.Equal(branches, want) {
		t.Errorf("non-production branches %v, want %v", branches, want)
	}
}

func TestSessionImportsAndRequires(t *testing.T) {
	file := sessionSource(`
		import session from 'express-session';
		import {session as plugin} from '@fastify/session';
		import * as sessions from 'package';
		import fastify = require('@fastify/session');
		const required = (require('express-session') as any);
		const dynamic = require(name);
		const property = modules.require('express-session');
	`)
	var modules []string
	for _, node := range tsx.Preorder(file) {
		switch node.Kind {
		case ast.KindImportClause:
			if node.Name() == nil {
				continue
			}
		case ast.KindImportSpecifier, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration, ast.KindVariableDeclaration:
		default:
			continue
		}
		modules = append(modules, moduleOfDeclaration(node))
	}
	want := []string{expressSession, fastifySession, "package", fastifySession, expressSession, "", ""}
	if !slices.Equal(modules, want) {
		t.Errorf("session imports %q, want %q", modules, want)
	}
}

func TestSessionPrototypeKeys(t *testing.T) {
	for _, test := range []struct {
		expression string
		want       bool
	}{
		{"{...extras, __proto__: options}", true},
		{"{'__proto__': value}", true},
		{"{['__proto__']: value}", false},
		{"{...options, __proto: value}", false},
	} {
		call := sessionSource("session(" + test.expression + ")").Statements.Nodes[0].Expression()
		if got := hasPrototypeProperty(tsx.Arguments(call)[0]); got != test.want {
			t.Errorf("%s gave %v, want %v", test.expression, got, test.want)
		}
	}
}
