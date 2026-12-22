package queryloopsguard

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// The validator and request-data cases of test/shared/analysis/function-summaries.test.ts. The model summary does not
// carry those two, so they are read where the rules read them.

func internalSummaries(t *testing.T, source string) (*functionSummaries, func(name string) *ast.Node) {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"main.ts":                          source,
		"node_modules/mongoose/index.d.ts": "export function isValidObjectId(value: unknown): boolean;",
	})
	sourceFile := project.File(t, "main.ts")
	return functionSummariesOf(project.Program), func(name string) *ast.Node {
		t.Helper()
		declaration := testprogram.Find(sourceFile, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) && node.Body() != nil && node.Name() != nil && node.Name().Text() == name
		})
		if declaration == nil {
			t.Fatalf("no function %s", name)
		}
		return declaration
	}
}

// The native TypeScript engine never ran the validator and request-data helpers, so these are the TypeScript engine's.
func TestSummariesDescribeValidators(t *testing.T) {
	reader, named := internalSummaries(t, `import path from 'node:path';
import { isValidObjectId } from 'mongoose';
const ALLOWED = ['/home', '/account'];
const HOSTS = ['example.com'];
const ROOT = '/srv/uploads';
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
function assertAllowed(next: string) { if (!ALLOWED.includes(next)) throw new Error('bad'); }
function isAllowedHost(raw: string) { const url = new URL(raw); return HOSTS.includes(url.hostname); }
function safeRedirect(next: string) { return ALLOWED.includes(next) ? next : '/'; }
function insideRoot(name: string) {
  const resolved = path.resolve(ROOT, name);
  if (!resolved.startsWith(ROOT + path.sep)) throw new Error('outside');
  return resolved;
}
function isInside(name: string) { const resolved = path.resolve(ROOT, name); return resolved.startsWith(ROOT + path.sep); }
function isUuid(id: string) { return UUID.test(id); }
function assertObjectId(id: string) { if (!isValidObjectId(id)) throw new Error('bad id'); }
function checkThroughHelper(next: string) { assertAllowed(next); return true; }
function guardedByHelper(next: string) { if (!isAllowedHost(next)) return false; return true; }
function notAValidator(next: string) { if (next.length > 3) return true; return false; }
function earlyReturn(next: string) { if (!next.length) return; assertAllowed(next); }
function unresolved(input: string) { return isValidObjectId(other); }`)
	validations := func(name string, onlyURL bool) string {
		texts := []string{}
		for _, validation := range reader.validationsOf(named(name)) {
			if !onlyURL || validation.Kind == model.ValidationKindURL {
				texts = append(texts, fmt.Sprintf("%d %s %s", validation.ParameterIndex, validation.Kind, validation.Mode))
			}
		}
		return strings.Join(texts, "; ")
	}
	for _, test := range []struct {
		name    string
		onlyURL bool
		want    string
	}{
		{"assertAllowed", false, "0 url throws; 0 id throws"},
		{"isAllowedHost", false, "0 url boolean"},
		{"safeRedirect", true, "0 url returns"},
		{"insideRoot", false, "0 path returns"},
		{"isInside", false, "0 path boolean"},
		{"isUuid", false, "0 id boolean"},
		{"assertObjectId", false, "0 id throws"},
		{"checkThroughHelper", true, "0 url throws"},
		{"guardedByHelper", false, "0 url boolean"},
		{"notAValidator", false, ""},
		{"earlyReturn", false, ""},
		{"unresolved", false, ""},
	} {
		if got := validations(test.name, test.onlyURL); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}

func TestSummariesFollowReturnedRequestData(t *testing.T) {
	reader, named := internalSummaries(t, `function readNext(req: any) { return req.query.next; }
function aliased(request: any) { const value = request.body.url; return value; }
function forwarded(req: any) { return readNext(req); }
function serverData(req: any) { return req.user.id; }
function notRequest(options: any) { return options.query.next; }`)
	for name, path := range map[string]string{"readNext": "query.next", "aliased": "body.url", "forwarded": "query.next", "serverData": "", "notRequest": ""} {
		data := reader.requestReader.requestReturnOf(named(name))
		if path == "" && data != nil || path != "" && (data == nil || *data != model.RequestData{ParameterIndex: 0, Path: path}) {
			t.Errorf("%s: %+v", name, data)
		}
	}
}
