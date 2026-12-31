package schemadrizzle

import (
	"maps"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// An index or constraint this reader cannot see may exist, so the model must not count as fully read.
func TestSequelizeUnreadableOptionsLeaveTheTableIncomplete(t *testing.T) {
	stubs := map[string]string{
		"node_modules/sequelize/package.json": `{"name":"sequelize","version":"6.0.0","types":"index.d.ts"}`,
		"node_modules/sequelize/index.d.ts": `export class Model { static init(attributes: any, options: any): any }
export class Sequelize { define(name: string, attributes: any, options?: any): any }
export const DataTypes: any;`,
		"node_modules/sequelize-typescript/package.json": `{"name":"sequelize-typescript","version":"2.0.0","types":"index.d.ts"}`,
		"node_modules/sequelize-typescript/index.d.ts": `export class Model {}
export function Table(options?: any): any;
export function Column(options?: any): any;`,
	}
	const imports = `import { Model, DataTypes, Sequelize } from 'sequelize';
import { Model as DecoratedModel, Table, Column } from 'sequelize-typescript';
declare const shared: any; declare const sequelize: Sequelize;
`
	for name, test := range map[string]struct {
		source   string
		complete bool
	}{
		"decorated unique object":   {`@Table class User extends DecoratedModel { @Column({ unique: { name: 'u', msg: 'taken' } }) email!: string }`, false},
		"decorated unique variable": {`@Table class User extends DecoratedModel { @Column({ unique: shared.unique }) email!: string }`, false},
		"decorated column spread":   {`@Table class User extends DecoratedModel { @Column({ ...shared }) email!: string }`, false},
		"decorated column variable": {`@Table class User extends DecoratedModel { @Column(shared) email!: string }`, false},
		"decorated table variable":  {`@Table(shared) class User extends DecoratedModel { @Column email!: string }`, false},
		"decorated table spread":    {`@Table({ ...shared }) class User extends DecoratedModel { @Column email!: string }`, false},
		"init options variable":     {`class User extends Model {} User.init({ email: { type: DataTypes.STRING } }, shared);`, false},
		"init options spread":       {`class User extends Model {} User.init({ email: { type: DataTypes.STRING } }, { ...shared, sequelize });`, false},
		"define options variable":   {`const User = sequelize.define('User', { email: DataTypes.STRING }, shared);`, false},

		"decorated type":        {`@Table class User extends DecoratedModel { @Column(DataTypes.STRING) email!: string }`, true},
		"decorated type call":   {`@Table({}) class User extends DecoratedModel { @Column(DataTypes.STRING(20)) email!: string }`, true},
		"decorated type name":   {`@Table class User extends DecoratedModel { @Column(DataTypes) email!: string }`, true},
		"decorated not unique":  {`@Table class User extends DecoratedModel { @Column({ unique: false }) email!: string }`, true},
		"init constant spread":  {`const base = { timestamps: false }; class User extends Model {} User.init({ email: { type: DataTypes.STRING } }, { ...base, sequelize });`, true},
		"init without indexes":  {`class User extends Model {} User.init({ email: { type: DataTypes.STRING } }, { sequelize });`, true},
		"spread before indexes": {`class User extends Model {} User.init({ email: { type: DataTypes.STRING } }, { ...shared, indexes: [] });`, true},
		"define no options":     {`const User = sequelize.define('User', { email: DataTypes.STRING });`, true},
	} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(stubs)
			files["main.ts"] = imports + test.source + "\nconst reference = User;"
			project := testprogram.New(t, files)
			reference := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
				return ast.IsVariableDeclaration(node) && node.Name().Text() == "reference"
			})
			table := SequelizeTableOf(reference.Initializer(), project.Checker)
			if table == nil || table.Complete == nil {
				t.Fatal("no table")
			}
			if *table.Complete != test.complete {
				t.Errorf("complete = %v, want %v", *table.Complete, test.complete)
			}
		})
	}
}
