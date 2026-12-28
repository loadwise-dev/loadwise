package corerules_test

import "testing"

type projectExample struct {
	name, page, rule string
	files            map[string]string
	contextual       bool
}

func checkProjects(t *testing.T, examples []projectExample) {
	t.Helper()
	for _, example := range examples {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, example.files, example.page, example.rule, example.contextual)
		})
	}
}

func onePage(name, rule, source string, contextual bool) projectExample {
	const page = "/p/templates/page.html"
	return projectExample{name, page, rule, map[string]string{page: source}, contextual}
}

func TestTemplateEnginesSupplyAttributes(t *testing.T) {
	const alt, button, label, lang, link = "a11y-img-missing-alt", "a11y-button-missing-name",
		"a11y-missing-form-label", "a11y-html-missing-lang", "a11y-link-text-not-descriptive"
	checkProjects(t, []projectExample{
		onePage("thymeleaf attribute", alt, `<div><img th:src="${icon}" th:title="#{sort.up}"></div>`, true),
		onePage("thymeleaf pair", alt, `<div><img th:src="${icon}" th:alt-title="#{sort.up}"></div>`, true),
		onePage("thymeleaf other attribute", alt, `<div><img th:src="${icon}" th:class="${kind}"></div>`, false),
		onePage("thymeleaf list", button, `<div><button th:attr="data-tool=${tool},aria-label=#{pick}"><i class="fa"></i></button></div>`, true),
		onePage("thymeleaf list without a name", button, `<div><button th:attr="data-title=${tool},data-use=title"><i class="fa"></i></button></div>`, false),
		onePage("tal list", alt, `<div><img src="a.png" tal:attributes="src view/icon; alt view/name"></div>`, true),
		onePage("tal list of others", alt, `<div><img src="a.png" tal:attributes="src view/alt"></div>`, false),
		onePage("knockout", alt, `<div><img data-bind="attr: { src: url, 'alt': name }"></div>`, true),
		onePage("knockout without alt", alt, `<div><img data-bind="attr: { src: url }"></div>`, false),
		onePage("knockout class named alt", alt, `<div><img data-bind="css: { alt: odd }, attr: { src: url }"></div>`, false),
		onePage("expression among the attributes", alt, `<div><img src="a.png" ${size}></div>`, false),
		onePage("expression on the page tag", lang, `<html ${dir}><body><p>Hello</p></body></html>`, false),
		onePage("translated label", label, `<form><input name="q" data-i18n="[aria-label]search"></form>`, true),
		onePage("translated placeholder", label, `<form><input name="q" data-i18n="[placeholder]search"></form>`, false),
		onePage("language", lang, `<html th:lang="${locale}"><body><p>Hello</p></body></html>`, true),
		onePage("language in a list", lang, `<html th:attr="lang=${locale}"><body><p>Hello</p></body></html>`, true),
		onePage("no language", lang, `<html xmlns:th="http://www.thymeleaf.org"><body><p th:text="${name}">Hello</p></body></html>`, false),
		onePage("replaced link text", link, `<div><a href="/a" th:text="#{terms}">here</a></div>`, true),
		onePage("written link text", link, `<div><a href="/a" th:class="${kind}">here</a></div>`, false),
		onePage("replaced content", alt, `<div th:replace="~{parts :: logo}"><img src="a.png"></div>`, true),
		onePage("content after a self-closed tag", alt, `<div><div th:replace="~{parts :: logo}" /><img src="a.png"></div>`, false),
		onePage("kept content", alt, `<div th:if="${logo}"><img src="a.png"></div>`, false),
	})
}

func TestTemplateEnginesTieLabelsToFields(t *testing.T) {
	const label = "a11y-missing-form-label"
	checkProjects(t, []projectExample{
		onePage("computed ids", label, `<form><input type="checkbox" th:id="${role.id}"><label th:for="${role.id}">Role</label></form>`, true),
		onePage("computed id, written label", label, `<form><input type="checkbox" th:id="${role.id}"><label for="other">Role</label></form>`, false),
		onePage("another computed label", label, `<form><input type="checkbox" th:id="${role.id}"><label th:for="${user.id}">User</label></form>`, false),
		onePage("bound field beside a computed label", label, `<form><input th:field="*{phone}"><label th:for="${user.id}">User</label></form>`, false),
		onePage("ids in lists", label, `<form><label th:attr="for=${role.id}">Role</label><input type="checkbox" th:attr="id=${role.id}"></form>`, true),
		onePage("bound field", label, `<form><label for="email">Email</label><input th:field="*{email}"></form>`, true),
		onePage("other bound field", label, `<form><label for="email">Email</label><input th:field="*{phone}"></form>`, false),
		onePage("wicket label", label, `<form><label wicket:for="email">Email</label><input wicket:id="email"></form>`, true),
		onePage("wicket field without a label", label, `<form><label wicket:for="email">Email</label><input wicket:id="phone"></form>`, false),
	})
}

func TestWicketClassSuppliesAttributes(t *testing.T) {
	const page, alt = "/p/src/Photo.html", "a11y-img-missing-alt"
	const markup = `<wicket:panel><img wicket:id="photo"></wicket:panel>`
	checkProjects(t, []projectExample{
		{"class sets alt", page, alt, map[string]string{page: markup, "/p/src/Photo.java": `add(new Image("photo", icon).add(AttributeModifier.replace("alt", name)));`}, true},
		{"class sets the alt of another image", page, alt, map[string]string{page: markup, "/p/src/Photo.java": `add(new Image("photo", icon)); add(new Image("logo", mark).add(AttributeModifier.replace("alt", name)));`}, false},
		{"class sets no alt", page, alt, map[string]string{page: markup, "/p/src/Photo.java": `add(new Image("photo", icon)); row.add(new AttributeAppender("title", name));`}, false},
	})
}

func TestTemplateFilesWhosePageTagIsNotRendered(t *testing.T) {
	const lang = "a11y-html-missing-lang"
	const javadoc = "/p/src/main/java/org/app/package.html"
	const packageComment = `<html><body><p>Shared exceptions.</p></body></html>`
	checkProjects(t, []projectExample{
		onePage("wicket panel", lang, `<html><body><wicket:panel><p>Hi</p></wicket:panel></body></html>`, true),
		onePage("wicket panel in a comment", lang, `<html><body><!-- was <wicket:panel> --><p>Hi</p></body></html>`, false),
		onePage("wicket base page", lang, `<html><body><p>Hi</p><wicket:child/></body></html>`, false),
		onePage("fragments", lang, `<html><head th:fragment="head"><title>Hi</title></head><body><div th:fragment="menu">Menu</div></body></html>`, true),
		onePage("page whose content is a fragment", lang, `<html><head><title>Orders</title><link rel="stylesheet" href="a.css"></head><body><main th:fragment="content">Orders</main></body></html>`, false),
		onePage("fragments with a dressed head", lang, `<html><head th:fragment="head"><title>Hi</title><link rel="stylesheet" href="a.css"></head><body></body></html>`, true),
		onePage("page with a fragment", lang, `<html><body><h1>Hi</h1><div th:fragment="menu">Menu</div></body></html>`, false),
		onePage("layout fragment", lang, `<html th:fragment="layout(content)"><body><div th:fragment="menu">Menu</div></body></html>`, false),
		onePage("decorated page", lang, `<html layout:decorate="~{layout}"><body><p>Hi</p></body></html>`, true),
		onePage("server decorated element", lang, `<html rsf:id="html"><body><p>Hi</p></body></html>`, true),
		onePage("texts with languages", lang, `<html><body><div lang="en">Hi</div><div lang="fr">Salut</div></body></html>`, true),
		onePage("text beside them", lang, `<html><body>Welcome<br><div lang="fr">Salut</div></body></html>`, false),
		onePage("one text with a language", lang, `<html><body><div>Hi</div><div lang="fr">Salut</div></body></html>`, false),
		{"javadoc", javadoc, lang, map[string]string{javadoc: packageComment, "/p/src/main/java/org/app/Lost.java": "class Lost {}"}, true},
		{"page of that name", "/p/src/pages/package.html", lang, map[string]string{"/p/src/pages/package.html": packageComment}, false},
	})
}
