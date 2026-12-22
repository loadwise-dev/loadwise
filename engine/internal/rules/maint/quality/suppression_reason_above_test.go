package quality

import "testing"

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
