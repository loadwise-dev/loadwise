package integrity

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestJSONParseWrappedNextRouteContext(t *testing.T) {
	const route = "src/app/api/items/route.ts"
	const handler = `async function handle(request: Request, res: RouteContext<'/api/items'>) {
  const body = await request.text();
  const payload = JSON.parse(body);
  return Response.json(payload);
}`
	for _, sample := range []struct{ name, text string }{
		{"wrapped", "export const POST = withErrors(" + handler + ");"},
		{"alias", handler + "\nexport { handle as POST };"},
		{"destructured", "export const { POST } = createHandlers(" + handler + ");"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := sourcetest.NewProject(t, Builders(), map[string]string{route: sample.text})
			if fix := project.Build(t, "json-parse-unguarded", route, "JSON.parse"); fix != nil {
				t.Fatal("route context cannot send an Express error response")
			}
		})
	}
}

func TestJSONParseKeepsResponseHandlers(t *testing.T) {
	const handler = `function handle(req, res) {
  const payload = JSON.parse(req.body);
  return res.json(payload);
}`
	for _, sample := range []struct{ name, path, text string }{
		{"express", "app/api/route.ts", handler + "\nrouter.post('/items', handle);"},
		{"pages API", "app/pages/api/route.ts", "export default " + handler},
		{"type export", "app/route.ts", handler + "\nexport type { Payload as POST };"},
		{"outside app", "server/route.ts", handler + "\nexport { handle as POST };"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := sourcetest.NewProject(t, Builders(), map[string]string{sample.path: sample.text})
			fix := project.Build(t, "json-parse-unguarded", sample.path, "JSON.parse")
			if fix == nil || !fix.RequiresReview || !strings.Contains(applied(sample.text, fix.Edits), "res.status(400).json(") {
				t.Fatal("expected a review-required response edit")
			}
		})
	}
}
