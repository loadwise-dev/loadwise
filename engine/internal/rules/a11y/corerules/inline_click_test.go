package corerules_test

import "testing"

func TestInlineClickActionsNeedKeyboardSupport(t *testing.T) {
	const jsx, vue = "/app/Actions.tsx", "/app/Actions.vue"
	const ruleID = "a11y-clickable-non-interactive"
	for _, example := range []struct {
		page, markup string
		want         int
	}{
		{jsx, `<div><svg onClick={() => removeColumn(id)}><path d="M0 0h8" /></svg></div>`, 1},
		{jsx, `<button type="button" aria-label="Remove" onClick={() => removeColumn(id)}><svg><path d="M0 0h8" /></svg></button>`, 0},
		{jsx, `<div onClick={() => removeColumn(id)}><svg><path d="M0 0h8" /></svg></div>`, 1},
		{jsx, `<svg role="button" tabIndex={0} onClick={removeColumn} onKeyDown={activate}><path /></svg>`, 0},
		{jsx, `<svg onClick={event => event.stopPropagation()}><path /></svg>`, 0},
		{jsx, `<code className="sha" onClick={() => openCommit(hash)}>{hash}</code>`, 1},
		{jsx, `<a href={url}><code>{hash}</code></a>`, 0},
		{jsx, `<code {...props} onClick={() => openCommit(hash)}>{hash}</code>`, 0},
		{jsx, `<strong onClick={jumpToField}>Email</strong>`, 1},
		{jsx, `<Strong onClick={jumpToField}>Email</Strong>`, 0},
		{vue, `<strong class="field" @click="$emit('scroll-to-field', field)">Email</strong>`, 1},
		{vue, `<button type="button" @click="$emit('scroll-to-field', field)"><strong>Email</strong></button>`, 0},
		{vue, `<strong v-bind="attrs" @click="jumpToField">Email</strong>`, 0},
		{vue, `<code @click="openCommit(hash)">{{ hash }}</code>`, 1},
		{vue, `<code>{{ hash }}</code>`, 0},
		{vue, `<svg @click="downloadBarcode"><path /></svg>`, 1},
		{vue, `<svg aria-hidden="true" @click="downloadBarcode"><path /></svg>`, 0},
	} {
		source := "const Action = () => " + example.markup
		if example.page == vue {
			source = "<template>" + example.markup + "</template>"
		}
		findings := projectFindings(map[string]string{example.page: source}, example.page, ruleID)
		if len(findings) != example.want {
			t.Errorf("%s: got %d findings, want %d", example.markup, len(findings), example.want)
		}
	}
}
