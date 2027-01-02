package queryloopsrequest

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestTimeoutMethodBindingLookups(t *testing.T) {
	const source = `
import {got as imported} from 'got';
import {request as send} from 'undici';
import * as http from 'https';
import agent from 'superagent';
import axios from 'axios';
import * as undici from 'undici';
const client = imported;
client.map(url);
client['filter'](url);
client.then(url);
client.get(url);
client.post(url);
client.put(url);
client.patch(url);
client.delete(url);
client.head(url);
client['options'](url);
agent.options(url);
agent['del'](url);
axios.create({});
axios.get(url);
http.request(url);
undici.fetch(url);
send(url);
client(url);`
	project := testprogram.New(t, map[string]string{"clients.ts": source})
	file := project.File(t, "clients.ts")
	var resolved []string
	var matched []model.HttpLibrary
	for _, call := range tsx.Preorder(file) {
		if !ast.IsCallExpression(call) {
			continue
		}
		description := DescribeTimeoutCall(call, func(identifier *ast.Node) *model.ModuleBinding {
			resolved = append(resolved, tsx.Text(file, call.Expression()))
			return coresyntaxast.ResolveImportedBinding(identifier, project.Checker, nil)
		})
		if description != nil {
			matched = append(matched, description.Library)
		}
	}
	// A supported method on the wrong module still needs a binding lookup.
	wantLookups := []string{
		"client.get", "client.post", "client.put", "client.patch", "client.delete", "client.head",
		"client['options']", "agent.options", "agent['del']", "axios.create", "axios.get",
		"http.request", "undici.fetch", "send", "client",
	}
	if !slices.Equal(resolved, wantLookups) {
		t.Errorf("resolved %q, want %q", resolved, wantLookups)
	}
	wantLibraries := []model.HttpLibrary{
		"got", "got", "got", "got", "got", "got", "superagent", "superagent",
		"axios", "http", "undici", "undici", "got",
	}
	if !slices.Equal(matched, wantLibraries) {
		t.Errorf("matched %q, want %q", matched, wantLibraries)
	}
}
