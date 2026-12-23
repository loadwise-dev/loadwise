package quality

import "testing"

func TestMissingInputForTypeCheckingExplainsImport(t *testing.T) {
	const note = "// catalog.json is generated locally, so the build\n// has no file to type-check against.\n"
	const suppression = "// @ts-ignore\n"
	const statement = "import records from './data/catalog.json';"
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		note + suppression + statement:                                                    {},
		note + suppression + "import records from './other.json';":                        {3},
		note + suppression + "read('catalog.json');":                                      {3},
		note + "\n" + suppression + statement:                                             {4},
		"// TODO: type-check catalog.json\n" + suppression + statement:                    {2},
		"// catalog.json is generated\n" + suppression + statement:                        {2},
		"// catalog.json\n\n// No file to type-check against\n" + suppression + statement: {4},
	})
}

func TestTaskNamesUntypedImport(t *testing.T) {
	const directive = "// @ts-ignore\n"
	const task = "// @todo make __routes__ typeable\n"
	const statement = "import { routes } from './__routes__/index';"
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		task + directive + statement: {},
		"// TODO: schema is untyped\n// @ts-expect-error\nimport data from 'schema';": {},
		task + directive + "import { __routes__ } from 'app';":                        {2},
		task + directive + "import routes from './__routes__old/index';":              {2},
		task + directive + "load('./__routes__/index');":                              {2},
		task + directive + "run();\n" + statement:                                     {2},
		task + "\n" + directive + statement:                                           {3},
		"// TODO: generate __routes__\n" + directive + statement:                      {2},
		"// TODO: make index typeable\n// @ts-nocheck\n" + statement:                  {2},
	})
}

func TestOnlySpecificTasksAboveASuppressionExplainIt(t *testing.T) {
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		"// TODO: name and kind appear to be missing.\n// @ts-ignore\nuse(node.kind);":                    {},
		"// FIXME: Check why the event is not supported.\n// @ts-ignore\non('click', save);":              {},
		"// TODO: field type needs to be changed to Date\n// @ts-expect-error\nrow.created = new Date();": {},
		"// TODO: Update to follow convention\n// @ts-ignore\nrun();":                                     {2},
		"// TODO: Check why the server is not supported.\n// @ts-ignore\nrun();":                          {2},
		"// TODO: icons appear to be missing.\n// @ts-ignore\nrun();":                                     {2},
		"// TODO: icons appear to be missing.\n// @ts-ignore\nuse(item.icon);":                            {2},
		"// TODO: icons are missing\n// @ts-ignore\nuse('file.icons');":                                   {2},
		"// TODO: icons are missing\n// @ts-ignore\nuse(item); // file.icons":                             {2},
		"// TODO: icons are missing\n// @ts-ignore\nuse(item /* file.icons */);":                          {2},
		"// TODO: icons are missing\n// @ts-ignore\nuse(file\n  .icons);":                                 {2},
		"// TODO: icons are missing\n// @ts-ignore\nuse(file?.icons);":                                    {},
		"// TODO: icons appear to be missing.\n// @ts-ignore\nrun();\nuse(item.icons);":                   {2},
		"// TODO: icons appear to be missing.\n// @ts-ignore":                                             {2},
		"// TODO: the event is not supported\n// unrelated\n// @ts-ignore\nrun();":                        {3},
		"// TODO: the event is not supported\n// @ts-nocheck\nrun();":                                     {2},
	})
}

func TestACommentAboutTypesAboveASuppressionIsItsReason(t *testing.T) {
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		"// eslint-disable-next-line @typescript-eslint/ban-ts-comment\n// @ts-ignore\ncall();":                                       {2},
		"/* eslint-disable @typescript-eslint/ban-ts-comment */\n// @ts-nocheck\ncall();":                                             {2},
		"// FIXME: typings doesn't include createConnection\n// @ts-expect-error\nconnect();":                                         {},
		"// The type definition is wrong here\n// eslint-disable-next-line @typescript-eslint/ban-ts-comment\n// @ts-ignore\ncall();": {},
		"/* TypeScript cannot follow this */\n// @ts-ignore\ncall();":                                                                 {},
		"// note: seatUid is only on attendees\n// @ts-expect-error\ndelete expected.seatUid;":                                        {2},
		"// The type definition is wrong here\n\n// @ts-ignore\ncall();":                                                              {3},
		"call(); // unknown type error\n// @ts-ignore\ncall();":                                                                       {2},
		"// The type definition is wrong here\n// @ts-ignore\n// @ts-ignore\ncall();":                                                 {3},
		"// if (dead) {\n//   // @ts-ignore\n// }\n// @ts-ignore\ncall();":                                                            {4},
		"// ts-ignore: the library ships none\n// @ts-ignore\ncall();":                                                                {},
		"// The type definition is wrong here\ncall();\n// @ts-ignore\ncall();":                                                       {3},
	})
}
