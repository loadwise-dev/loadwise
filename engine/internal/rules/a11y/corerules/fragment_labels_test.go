package corerules_test

import "testing"

func TestFieldOfAFragmentLabelledByItsIncluders(t *testing.T) {
	const folder = "/app/src/main/resources/templates/"
	const field = `<div th:remove="tag" th:fragment="secret(id, name)"><input th:id="${id}" th:name="${name}" type="password"></div>`
	const labelled = `<label for="password">Password</label><th:block th:replace="~{parts/input :: secret(id = 'password', name = 'password')}"></th:block>`
	for name, example := range map[string]struct {
		field, caller string
		contextual    bool
	}{
		"label at the include":      {field, labelled, true},
		"argument by position":      {field, `<label for="pin">Pin</label><div th:replace="~{parts/input :: secret('pin', 'pin')}"></div>`, true},
		"one include has no label":  {field, labelled + `<div th:replace="~{parts/input :: secret(id = 'again', name = 'again')}"></div>`, false},
		"computed argument":         {field, labelled + `<div th:replace="~{parts/input :: secret(id = ${key}, name = 'x')}"></div>`, false},
		"never included":            {field, `<p>none</p>`, false},
		"fragment of another file":  {field, `<label for="pin">Pin</label><div th:replace="~{other/input :: secret('pin', 'pin')}"></div>`, false},
		"own label, other file too": {field, labelled + `<div th:replace="~{other/input :: secret('again', 'again')}"></div>`, true},
		"computed template":         {field, labelled + `<div th:replace="~{${kind} :: secret('again', 'again')}"></div>`, false},
		"id of the model":           {`<div th:fragment="secret(name)"><input th:id="${id}" type="password"></div>`, labelled, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{
				folder + "parts/input.html": example.field,
				folder + "signup.html":      example.caller,
			}, folder+"parts/input.html", "a11y-missing-form-label", example.contextual)
		})
	}
}
