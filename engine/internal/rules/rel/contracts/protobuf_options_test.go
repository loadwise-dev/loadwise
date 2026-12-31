package contracts

import "testing"

// A field option can hold a message value in braces. The braces must not end the field's statement.
func TestProtobufFieldWithMessageOption(t *testing.T) {
	source := func(fieldType string) string {
		return "syntax = \"proto3\";\nmessage User {\n  " + fieldType + " id = 1 [(validate.rules).string = {min_len: 1, in: [\"a\", \"b\"]}, deprecated = true];\n" +
			"  oneof contact {\n    " + fieldType + " phone = 2 [(openapi.field) = {title: \"Phone\"}];\n  }\n}\n"
	}
	result := compareProtobuf(protoRevision{oldText: source("string"), newText: source("int64"), file: "user.proto"},
		func(string, string) (string, bool) { return "", false }, nil, nil)
	if len(result.findings) != 2 {
		t.Fatalf("got %d findings, want one for each changed field", len(result.findings))
	}
	for _, finding := range result.findings {
		if finding.RuleID() != "api-type-changed" {
			t.Errorf("got %s: %s", finding.RuleID(), finding.String("message"))
		}
	}
}

// Braces in the options of enum values, extensions, services and RPCs must not hide what follows them.
func TestProtobufOptionsOfOtherDeclarations(t *testing.T) {
	source := func(rpc string, fieldType string) string {
		return `syntax = "proto2";
enum Color { option (e) = {a: ["x"]}; RED = 0 [(x) = {a: {b: [1, 2]}}]; BLUE = 1; }
extend google.protobuf.FieldOptions { optional string note = 50000 [(x) = {a: 1}, deprecated = true]; }
service Users {
  option (s) = {title: "Users", list: [{a: 1}]};
  rpc Get (User) returns (User) { option (http) = {get: "/a", more: [{get: "/b"}]}; }
  ` + rpc + `
}
message User {
  option (m) = {a: ["x"]};
  extensions 100 to 199 [declaration = {number: 100, type: ".a.B"}];
  extend Other { optional int32 kept = 120 [(x) = {a: 1}]; }
  enum Kind { NONE = 0 [(x) = {a: 1}]; }
  optional ` + fieldType + ` id = 1;
  optional Color color = 2;
}
`
	}
	result := compareProtobuf(protoRevision{oldText: source("rpc Find (User) returns (User);", "string"), newText: source("", "Color"), file: "user.proto"},
		func(string, string) (string, bool) { return "", false }, nil, nil)
	got := ""
	for _, finding := range result.findings {
		got += finding.String("message") + "\n"
	}
	const want = "Protobuf RPC Users.Find was removed.\nProtobuf field User #1 changed from string (length-delimited) to Color (varint).\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
