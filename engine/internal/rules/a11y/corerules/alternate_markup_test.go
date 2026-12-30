package corerules_test

import (
	"strings"
	"testing"
)

func TestLanguageOfAlternateDocument(t *testing.T) {
	const page = "/site/app/layout.tsx"
	layout := func(body string) string {
		return `export default function Layout({children}) {
            if (disabled) return <html>` + body + `</html>
            return <html lang="fr"><body>{children}</body></html>
        }`
	}
	expectExamples(t, "a11y-html-missing-lang", []contextExample{
		{"disabled layout", page, layout(`<body> </body>`), true},
		{"self-closing body", page, layout(`<body />`), true},
		{"rendered content", page, layout(`<body>{children}</body>`), false},
		{"text message", page, layout(`<body>Closed</body>`), false},
		{"dynamic body", page, layout(`<body {...props} />`), false},
		{"regular shell", page, `export default function Layout() { return <html><body /></html> }`, false},
	})
}

func TestTextRoleWhenTheElementIsAlreadyNamed(t *testing.T) {
	const page = "/site/title.tsx"
	expectExamples(t, "a11y-invalid-aria", []contextExample{
		{"named", page, `const Title = () => <span role="text" aria-label="Home"><Icon />Home</span>`, false},
		{"computed label", page, `const Title = ({label}) => <span role="text" aria-label={label}>{label}</span>`, false},
		{"empty label", page, `const Title = () => <span role="text" aria-label=""><Icon />Home</span>`, true},
		{"split phrase", page, `const Title = () => <span role="text">Loading <em>now</em></span>`, true},
	})
}

func TestClickDifferentFromNestedChoice(t *testing.T) {
	const page = "/site/Card.vue"
	const card = `<template>
        <div class="header" @click="togglePreview(item.id)">
            <VCheckbox :model-value="selection.includes(item.id)" @update:model-value="toggleSelection(item.id)" />
            <VText :text="item.title" />
        </div>
    </template>`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"different toggle", page, card, false},
		{"same toggle", page, strings.Replace(card, "togglePreview", "toggleSelection", 1), true},
	})
}
