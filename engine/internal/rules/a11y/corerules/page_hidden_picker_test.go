package corerules_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPageHiddenFilePicker(t *testing.T) {
	const page = "/app/html/client.html"
	for name, tc := range map[string]struct {
		files      map[string]string
		contextual bool
	}{
		"hidden by linked stylesheet and clicked by linked script": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<button type=\"button\" id=\"pickBtn\" aria-label=\"Send file\"></button>\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); const pickBtn = document.getElementById('pickBtn'); pickBtn.onclick = () => chatFileInput.click();`,
			},
			contextual: true,
		},
		"shown again by script stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<button type=\"button\" id=\"pickBtn\" aria-label=\"Send file\"></button>\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.click(); chatFileInput.style.display = 'block';`,
			},
			contextual: false,
		},
		"no script clicks it stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); console.log(chatFileInput);`,
			},
			contextual: false,
		},
		"stylesheet shows it back stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; } .active #chatFileInput { display: block; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.click();`,
			},
			contextual: false,
		},
		"hidden only inside media query stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `@media (max-width: 600px) { #chatFileInput { display: none; } }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.click();`,
			},
			contextual: false,
		},
		"script removes class stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.removeClass('hidden'); chatFileInput.click();`,
			},
			contextual: false,
		},
		"script toggles classList stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.classList.toggle('hidden'); chatFileInput.click();`,
			},
			contextual: false,
		},
		"script clears hidden property stays visible": {
			files: map[string]string{
				page:                "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<title>Chat</title>\n<link rel=\"stylesheet\" href=\"../css/chat.css\" />\n<script defer src=\"../js/chat.js\"></script>\n</head>\n<body>\n<label for=\"msg\">Message</label><input id=\"msg\" type=\"text\" />\n<input type=\"file\" id=\"chatFileInput\" />\n</body>\n</html>\n",
				"/app/css/chat.css": `#chatFileInput { display: none; }`,
				"/app/js/chat.js":   `const chatFileInput = document.getElementById('chatFileInput'); chatFileInput.hidden = false; chatFileInput.click();`,
			},
			contextual: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mapped := map[string]any{}
			for file, source := range tc.files {
				mapped[file] = source
			}
			project := vfstest.FromMap(mapped, true)
			document := coreautofocustemplate.MarkupDocument(project, page, tc.files[page], nil)
			document.StandaloneHtml = true
			all := corerules.CheckMarkupInFileSystem(project, document)
			findings := slices.DeleteFunc(slices.Clone(all), func(finding *rule.Finding) bool {
				return finding.RuleID() != "a11y-missing-form-label"
			})
			if len(findings) != 1 {
				bodyTags := ""
				for _, c := range document.Roots[0].Children {
					bodyTags += c.TagName + "("
					for _, gc := range c.Children {
						bodyTags += gc.TagName + ","
					}
					bodyTags += ") "
				}
				t.Fatalf("%s: got %d findings (all=%d, tree=%s), want 1", name, len(findings), len(all), bodyTags)
			}
			if got := findings[0].String("contextualReason") != ""; got != tc.contextual {
				t.Fatalf("%s: contextual = %v, want %v (%s)", name, got, tc.contextual, findings[0].String("contextualReason"))
			}
		})
	}
}
