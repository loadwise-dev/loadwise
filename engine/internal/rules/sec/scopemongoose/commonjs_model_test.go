package scopemongoose

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

var commonJsImports = map[string]string{
	"whole module":       `const Invoice = require("./model"); Invoice.METHOD();`,
	"named export":       `const { Invoice } = require("./model"); Invoice.METHOD();`,
	"member of a module": `const models = require("./model"); models.Invoice.METHOD();`,
}

var commonJsExports = map[string]struct {
	whole bool
	code  string
}{
	"module.exports":   {true, `module.exports = COMPILE;`},
	"exports member":   {false, `exports.Invoice = COMPILE;`},
	"module member":    {false, `module.exports.Invoice = COMPILE;`},
	"exported literal": {false, `const Invoice = COMPILE; module.exports = { Invoice };`},
}

func commonJsProject(t *testing.T, packageName string, stub string, compile string, exported string, use string) *testprogram.Project {
	t.Helper()
	return testprogram.New(t, map[string]string{
		"node_modules/" + packageName + "/index.d.ts":   stub,
		"node_modules/" + packageName + "/package.json": `{"name":"` + packageName + `","types":"index.d.ts"}`,
		"node_modules/@types/node/index.d.ts":           `declare var require: (id: string) => any; declare var module: { exports: any }; declare var exports: any;`,
		"node_modules/@types/node/package.json":         `{"name":"@types/node","types":"index.d.ts"}`,
		"model.js":                                      compile + exported,
		"use.js":                                        use,
	})
}

func TestModelTargetOfACommonJsExport(t *testing.T) {
	const stub = `declare const mongoose: { model(name: string, schema?: unknown): { find(filter?: unknown): unknown } }; export = mongoose;`
	for exportName, export := range commonJsExports {
		for importName, use := range commonJsImports {
			if export.whole != (importName == "whole module") {
				continue
			}
			t.Run(exportName+"/"+importName, func(t *testing.T) {
				project := commonJsProject(t, "mongoose", stub, "const mongoose = require(\"mongoose\");\n",
					strings.ReplaceAll(export.code, "COMPILE", `mongoose.model("Invoice", {})`), strings.ReplaceAll(use, "METHOD", "find"))
				target := modelTarget(project.FS, findReceiver(t, project.File(t, "use.js"), "find"), project.Checker)
				if target == nil || target.name != "Invoice" {
					t.Fatalf("target = %+v", target)
				}
			})
		}
	}
}

func TestSequelizeModelTargetOfACommonJsExport(t *testing.T) {
	const stub = `export declare class Sequelize { define(name: string, attributes: object, options?: object): { findAll(options?: object): void }; }`
	for exportName, export := range commonJsExports {
		for importName, use := range commonJsImports {
			if export.whole != (importName == "whole module") {
				continue
			}
			t.Run(exportName+"/"+importName, func(t *testing.T) {
				project := commonJsProject(t, "sequelize", stub,
					"const { Sequelize } = require(\"sequelize\");\nconst sequelize = new Sequelize();\n",
					strings.ReplaceAll(export.code, "COMPILE", `sequelize.define("Invoice", {})`), strings.ReplaceAll(use, "METHOD", "findAll"))
				target := sequelizePolicyModelTarget(findReceiver(t, project.File(t, "use.js"), "findAll"), project.Checker)
				if target == nil || target.name != "Invoice" {
					t.Fatalf("target = %+v", target)
				}
			})
		}
	}
}
