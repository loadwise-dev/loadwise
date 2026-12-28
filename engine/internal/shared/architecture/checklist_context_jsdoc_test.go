package architecture

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// `/** @type {any} */ return routes` casts the returned expression in typescript-go's tree only.
func TestRouteTableReturnedThroughAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"view.jsx": `import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
function useRoutes() {
  const { t } = useTranslation();
  const routes = useMemo(() => [...(allowed ? [{ label: t('a'), to: '/a' }] : [])], [t, allowed]);
  /** @type {any} */ return routes;
}
`,
	})
	table := testprogram.Find(project.File(t, "view.jsx"), ast.IsArrayLiteralExpression)
	if _, ok := RouteTableContext(table, 2); !ok {
		t.Error("route table not recognised")
	}
}
