package analysismodule

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestGraphQLTypeExports(t *testing.T) {
	const helpers = `export type Maybe<T> = T | null;
export type InputMaybe<T> = Maybe<T>;
export type Exact<T extends { [key:string]: unknown }> = { [K in keyof T]: T[K] };
export type MakeOptional<T,K extends keyof T> = Omit<T,K> & {[Key in K]?: Maybe<T[Key]>};
export type MakeMaybe<T,K extends keyof T> = Omit<T,K> & {[Key in K]: Maybe<T[Key]>};
export type MakeEmpty<T,K extends keyof T> = {[_ in K]?: never};
export type Incremental<T> = T | {[P in keyof T]?: P extends " $fragmentName" | "__typename" ? T[P] : never};
/** All built-in and custom scalars, mapped to their actual values */
export type Scalars = { ID: {input:string; output:string} };
export type Query = { projects: string[]; user: string; local: string };
export type QueryProjectsArgs = {id: Scalars["ID"]["input"]};
export type QueryUserArgs = {id: string};
export type ItemFragment = { id:string };
`
	const typed = `/* eslint-disable */
import { TypedDocumentNode as DocumentNode } from '@graphql-typed-document-node/core'
` + helpers + `export const ItemFragmentDoc = {
  kind: 'Document',
  definitions: [{kind: 'FragmentDefinition'}]
} as unknown as DocumentNode<ItemFragment, unknown>
export const ReadDocument = { kind:'Document', definitions:[{kind:'OperationDefinition'}] } as unknown as DocumentNode<ReadQuery, ReadQueryVariables>
`
	const apollo = "import { gql } from '@apollo/client';\nimport * as Apollo from '@apollo/client';\n" + helpers +
		"export const ItemFragmentDoc = gql\x60fragment Item on User { id }\x60;\nexport const ReadDocument = gql\x60query Read { user }\x60;\n" +
		`export function useReadQuery(baseOptions?: Apollo.QueryHookOptions<ReadQuery, ReadQueryVariables>) {
 const options = { ...defaultOptions, ...baseOptions };
 return Apollo.useQuery<ReadQuery, ReadQueryVariables>(ReadDocument, options);
}
export type ReadQueryHookResult = ReturnType<
 typeof useReadQuery
>;
export type ReadQueryResult = Apollo.QueryResult<ReadQuery,ReadQueryVariables>;
`
	const local = `export type Local = { id:string };
export type QueryLocalArgs = {id: string};
export type LocalFragment = {id:string};
export type LocalQueryHookResult = ReturnType<typeof useLocalQuery>;
export type ReadLazyQueryHookResult = ReturnType<typeof useReadLazyQuery>;
export function useReadLazyQuery() { return "manual"; }
export function useLocalQuery() { return "manual"; }
export const customDocument = createDocument();
`
	for _, sample := range []struct {
		name, source string
		generated    bool
	}{
		{"serialized", typed, true},
		{"apollo", strings.Replace(apollo, "/** All", "const defaultOptions = {} as const;\n/** All", 1), true},
		{"other-import", strings.Replace(typed, "@graphql-typed-document-node/core", "./adapter", 1), false},
		{"no-marker", strings.Replace(typed, "All built-in", "Local", 1), false},
		{"no-documents", helpers, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			source := sample.source + local
			const file = "src/api.generated.ts"
			system := vfstest.FromMap(map[string]string{"/repo/" + file: source}, true)
			resolve := maintinputs.CreateResolver(system, "/repo", []string{file}, nil, nil)
			environment := "graphql"
			options := model.AnalysisOptions{CacheEnvironment: &environment}
			for run := range 2 {
				broken, result := AnalyzeSource(system, SourceInput{Root: "/repo", File: file, Text: &source}, resolve, options)
				if broken != nil || result == nil {
					t.Fatalf("parse failure: %v", broken)
				}
				options.CachedFacts = result.FreshFacts
				if run == 0 && options.CachedFacts == nil {
					t.Fatal("missing cold facts")
				}
				var usage model.ModuleUsage
				encoded, err := json.Marshal(result.Usage)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(encoded, &usage); err != nil {
					t.Fatal(err)
				}
				expect := map[string]bool{"MakeEmpty": sample.generated, "QueryProjectsArgs": sample.generated, "QueryUserArgs": sample.generated, "ItemFragment": sample.generated,
					"Local": false, "QueryLocalArgs": false, "LocalFragment": false, "LocalQueryHookResult": false, "useLocalQuery": false, "customDocument": false, "ReadLazyQueryHookResult": false}
				if sample.name == "apollo" {
					expect["ReadQueryHookResult"] = true
					expect["ReadQueryResult"] = true
				}
				checkGraphQLExports(t, file, usage, expect)
			}
		})
	}
}

func checkGraphQLExports(t *testing.T, file string, usage model.ModuleUsage, expected map[string]bool) {
	t.Helper()
	never := func(string) bool { return false }
	findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
		Files: []string{file}, Usages: []model.ModuleUsage{usage}, IsEntryPoint: never, IsToolingFile: never,
		IsPrivateApplication: func(string) bool { return true }, SiblingUsages: []model.ModuleImport{{To: file}},
	})
	for _, finding := range findings {
		name := finding.String("exportName")
		want, ok := expected[name]
		if !ok {
			continue
		}
		delete(expected, name)
		if got := strings.Contains(finding.String("contextualReason"), "GraphQL"); got != want {
			t.Errorf("%s generated=%v, want %v", name, got, want)
		}
		if _, fix := finding.Get("fix"); fix && want {
			t.Errorf("unexpected fix for %s", name)
		}
	}
	if len(expected) > 0 {
		t.Errorf("missing findings %v", expected)
	}
}
