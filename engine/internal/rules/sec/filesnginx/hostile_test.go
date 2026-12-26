package filesnginx

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func checkVueText(text string) []model.FileFinding {
	files := vfstest.FromMap(map[string]string{"/a.vue": text}, true)
	return CheckTemplateUrlBindings(files, "/a.vue", text, nil)
}

// The expected places are the output of the TypeScript checks for the same text.
func TestPlacesAndHostReasons(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		check func(text string) []model.FileFinding
		text  string
		want  []string
	}{
		{
			"the host reason belongs to each server block", CheckWebServerConfig,
			"server {\n server_name a.b;\n location / { proxy_pass http://$host; }\n location /b { proxy_pass http://$host; }\n}\nserver {\n listen 80 default_server;\n server_name a.b;\n proxy_pass http://$host;\n}\nserver {\n server_name *.b;\n proxy_pass http://$host;\n}\n",
			[]string{"3:15 contextual", "4:16 contextual", "9:2", "13:2"},
		},
		{
			"columns count UTF-16 units", checkVueText,
			"<template>\n<p>é😀</p><a title=\"😀\" :href=\"$route.query.next\">é</a>😀<a :href=\"$route.query.next\">b</a>\n</template>\n",
			[]string{"2:25", "2:61"},
		},
	} {
		got := []string{}
		for _, finding := range testCase.check(testCase.text) {
			reason := ""
			if finding.String("contextualReason") != "" {
				reason = " contextual"
			}
			got = append(got, fmt.Sprintf("%d:%d%s", finding.Line(), finding.Column(), reason))
		}
		if !slices.Equal(got, testCase.want) {
			t.Errorf("%s:\n  want %q\n  got  %q", testCase.name, testCase.want, got)
		}
	}
}

// Each proxy_pass read every server name again, and each element its whole line.
func TestLargeFilesAreReadOnce(t *testing.T) {
	const count = 20_000
	for _, testCase := range []struct {
		name  string
		check func(text string) []model.FileFinding
		text  string
	}{
		{"nginx", CheckWebServerConfig, "server {\nserver_name" + strings.Repeat(" a.b", count) + ";\n" + strings.Repeat("proxy_pass http://$host;\n", count) + "}"},
		{"vue", checkVueText, "<template>" + strings.Repeat(`<a :href="$route.query.x"></a>`, count) + "</template>"},
	} {
		start := time.Now()
		if findings := testCase.check(testCase.text); len(findings) != count {
			t.Errorf("%s: %d findings, want %d", testCase.name, len(findings), count)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("%s took %v", testCase.name, elapsed)
		}
	}
}
