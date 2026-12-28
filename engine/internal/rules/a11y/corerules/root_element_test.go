package corerules_test

import "testing"

func TestLanguageSetOnTheRootReachedFromHead(t *testing.T) {
	const page = `<html><head><title>Board</title><script src="code.js"></script></head><body><p>Ready</p></body></html>`
	script := func(write string) []string {
		return []string{"/p/package.json", `{}`, "/p/code.js", `function init() { ` + write + ` } init();`}
	}
	inline := func(write string) string {
		return `<html><head><script>` + write + `</script></head><body><p>Ready</p></body></html>`
	}
	checkProjects(t, []projectExample{
		repositoryPage("parent of the head", "/p/index.html", langRule, page, true, script(`document.head.parentElement.setAttribute('lang', chosen);`)...),
		repositoryPage("parent node of the body", "/p/index.html", langRule, page, true, script(`document.body.parentNode.lang = chosen;`)...),
		repositoryPage("another attribute", "/p/index.html", langRule, page, false, script(`document.head.parentElement.setAttribute('dir', 'ltr');`)...),
		repositoryPage("parent of another element", "/p/index.html", langRule, page, false, script(`panel.parentElement.setAttribute('lang', chosen);`)...),
		repositoryPage("head of a frame", "/p/index.html", langRule, page, false, script(`preview.contentWindow.document.head.parentElement.lang = chosen;`)...),
		repositoryPage("window named", "/p/index.html", langRule, page, true, script(`window.document.head.parentElement.lang = chosen;`)...),
		repositoryPage("write switched off", "/p/index.html", langRule, page, false, script("\n// document.head.parentElement.lang = chosen;\n")...),
		repositoryPage("inline body before it exists", "/p/index.html", langRule, inline(`document.body.parentElement.lang = "en";`), false),
		repositoryPage("inline empty language", "/p/index.html", langRule, inline(`document.head.parentElement.lang = "";`), false),
		repositoryPage("inline condition", "/p/index.html", langRule, inline(`if (saved) { document.head.parentElement.lang = "en"; }`), false),
		repositoryPage("inline query of the root", "/p/index.html", langRule, inline(`document.querySelector("html").lang = "en";`), true),
		repositoryPage("inline tag list", "/p/index.html", langRule, inline(`document.getElementsByTagName("html")[0].setAttribute("lang", "en");`), true),
		repositoryPage("inline head parent", "/p/index.html", langRule, inline(`document.head.parentNode.lang = "en";`), true),
		repositoryPage("inline query of the body", "/p/index.html", langRule, inline(`document.querySelector("body").lang = "en";`), false),
		repositoryPage("inline later tag", "/p/index.html", langRule, inline(`document.getElementsByTagName("html")[1].lang = "en";`), false),
	})
}
