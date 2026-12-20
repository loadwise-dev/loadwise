// Port of lib/performance/datastores/search-clients.ts.
package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type searchClient struct {
	owner    string
	packages []string
}

var searchClients = []searchClient{
	{owner: "Elasticsearch", packages: []string{"@elastic/elasticsearch"}},
	{owner: "OpenSearch", packages: []string{"@opensearch-project/opensearch"}},
}

// SearchClientOwner is searchClientOwner; ok is false where TypeScript returns undefined.
func SearchClientOwner(access *ast.Node, context *model.PerformanceRuleContext) (owner string, ok bool) {
	for _, client := range searchClients {
		if declaredInPackage(context.Context, access, client.packages) &&
			isPackageType(context.Context, access.Expression(), client.packages, []string{"Client"}) {
			return client.owner, true
		}
	}
	return "", false
}
