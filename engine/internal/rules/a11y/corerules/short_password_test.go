package corerules_test

import "testing"

func TestShortenedPasswordPageAsksTheVisitor(t *testing.T) {
	const rule = "a11y-input-missing-autocomplete"
	const markup = `<form><label for="email">Email</label><input type="email" id="email" required></form>`
	page := func(name, file string, contextual bool) projectExample {
		return projectExample{name, file, rule, map[string]string{file: markup, "/p/package.json": "{}"}, contextual}
	}
	checkProjects(t, []projectExample{
		page("password reset page", "/p/src/reset-psw/reset-psw.component.html", false),
		page("page that says nothing", "/p/src/entry/entry.component.html", true),
	})
}
