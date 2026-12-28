package analysismodule

// dashboardManifest is the file that declares a plugin to Kibana or to OpenSearch Dashboards.
func dashboardManifest(name string) bool {
	return name == "kibana.json" || name == "kibana.jsonc" || name == "opensearch_dashboards.json"
}

// dashboardPluginEntries are the modules that the host loads for the parts a plugin manifest switches on. The newer
// manifest nests the switches under "plugin" and calls the browser part "browser".
func dashboardPluginEntries(manifest jsonObject) []string {
	switches := manifest
	if nested, isObject := asJSONObject(valueOf(manifest, "plugin")); isObject {
		switches = nested
	}
	if _, isText := valueOf(switches, "id").(string); !isText {
		return nil
	}
	var entries []string
	if valueOf(switches, "server") == true {
		entries = append(entries, "server/index")
	}
	if valueOf(switches, "ui") == true || valueOf(switches, "browser") == true {
		entries = append(entries, "public/index")
	}
	return entries
}
