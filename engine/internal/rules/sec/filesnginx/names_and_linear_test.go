package filesnginx

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestServerConfigsAndManifestsAreRecognisedByName(t *testing.T) {
	for _, test := range []struct {
		recognise func(string) bool
		yes, no   []string
	}{
		{IsWebServerConfig,
			[]string{"nginx.conf", "deploy/nginx.prod.conf", "docker/nginx/default.conf", "etc/nginx/conf.d/app.conf.template",
				`conf.d\site.conf`, "sites-available/app.conf", "httpd.conf", "apache2.conf", "public/.htaccess"},
			[]string{"app.conf", "config/redis.conf", "nginx.md", "docs/nginx.conf.md", "htaccess.txt"}},
		{IsPackageManifest,
			[]string{"package.json", `packages\a\package.json`},
			[]string{"package-lock.json", "my-package.json"}},
	} {
		for _, file := range test.yes {
			if !test.recognise(file) {
				t.Errorf("%s is not recognised", file)
			}
		}
		for _, file := range test.no {
			if test.recognise(file) {
				t.Errorf("%s is recognised", file)
			}
		}
	}
}

func TestHostileServerConfigsAreReadInLinearTime(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("{", 800_000) + strings.Repeat(`"`, 1001) + strings.Repeat("${", 400_000) + strings.Repeat(" a", 400_000),
		strings.Repeat("Header set ", 200_000) + strings.Repeat("\n<", 200_000) + strings.Repeat("\n</x>", 200_000),
		strings.Repeat("if ($http_origin) {", 20_000) + strings.Repeat("add_header a b; proxy_pass http://$host;", 20_000),
	} {
		jsretest.FinishesSoon(t, func() { CheckWebServerConfig(text) })
	}
}

func TestHostileManifestsAreReadInLinearTime(t *testing.T) {
	postinstall := func(script string) string {
		text, err := json.MarshalIndent(map[string]any{"name": "app", "scripts": map[string]string{"postinstall": script}}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	for _, text := range []string{
		postinstall(strings.Repeat("curl ", 400_000) + strings.Repeat("| x", 200_000)),
		postinstall(strings.Repeat("-e $(", 400_000) + strings.Repeat(" npm run a", 80_000)),
		`{"scripts":` + strings.Repeat("[", 400_000),
		postinstall(strings.Repeat("echo $(x);", 80_000) + strings.Repeat("echo a>b;", 80_000)),
	} {
		jsretest.FinishesSoon(t, func() { CheckPackageScripts("package.json", text) })
	}
}
