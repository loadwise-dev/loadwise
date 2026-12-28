package corerules_test

import (
	"strings"
	"testing"
)

func TestAutocompleteEmailPasswordScope(t *testing.T) {
	const page = "/p/panel.html"
	const email = `<input type="email">`
	const password = `<input type="password">`
	const otherEmail = `<input type="email" autocomplete="email">`
	const sender = `<select name="from"></select>`
	const composer = `<section>` + email + `<textarea></textarea><button>Compose email</button>` + sender + `</section>`
	const other = `<section>` + password + `</section>`
	const smtp = `<form>` + email + `<input id="smtp-host"><input id="smtp-port"><input type="password" id="smtp-password"></form>`
	const transport = `<form [formGroup]="settings"><input type="email" formControlName="user">
	<input formControlName="host" [placeholder]="secure ? 'smtp.example.org' : ''"><input formControlName="port">
	<input type="password" formControlName="password"><input type="password" formControlName="clientSecret">
	<input type="password" formControlName="refreshToken"></form>`
	for _, example := range []struct {
		source     string
		contextual bool
	}{
		{composer + other, true},
		{strings.Replace(composer, sender, `<label><span>From</span><select id="draft-from"></select></label>`, 1) + other, true},
		{strings.Replace(composer, sender, `<select name="travelFrom"></select>`, 1) + other, false},
		{strings.Replace(composer, sender, `<select name="valid-from"></select>`, 1) + other, false},
		{strings.Replace(composer, sender, `<select form="different" name="from"></select>`, 1) + other, false},
		{strings.Replace(composer, email, `<input type="email" name="fromEmail">`, 1) + other, false},
		{strings.Replace(composer, email, `<input type="email" name="senderEmail">`, 1) + other, false},
		{strings.Replace(composer, email, `<input type="email" aria-label="Personal email">`, 1) + other, false},
		{`<section><input autocomplete="name" name="name">` + email + sender + `<textarea name="message"></textarea><button>Compose email</button></section>` + other, false},
		{strings.Replace(composer, sender, "", 1) + other, false},
		{strings.Replace(composer, "Compose email", "Sign in", 1) + other, false},
		{strings.Replace(composer, email, email+password, 1), false},
		{strings.Replace(composer, email, email+otherEmail, 1) + other, false},
		{strings.Replace(composer, email, `<input type="email" name="from">`, 1) + other, false},
		{strings.Replace(composer, email, `<input type="email" aria-label="Your email">`, 1) + other, false},
		{smtp, true},
		{strings.Replace(smtp, email, email+`<p-password formControlName="currentPassword" autocomplete="current-password"></p-password>`, 1), false},
		{strings.Replace(smtp, "smtp-password\"", `smtp-password" autocomplete="section-user current-password"`, 1), false},
		{strings.Replace(smtp, "smtp-password\"", `smtp-password" autocomplete="new-password"`, 1), false},
		{strings.Replace(smtp, "smtp-password", "account-password", 1), false},
		{strings.Replace(smtp, email, email+password, 1), false},
		{strings.Replace(smtp, email, email+otherEmail, 1), false},
		{strings.Replace(smtp, email, `<input type="email" form="profile">`, 1) + `<form id="profile"></form>`, false},
		{transport, true},
		{strings.Replace(transport, `<input type="password" formControlName="password">`, `<label for="pw">Current password</label><input type="password" id="pw" formControlName="password">`, 1), false},
		{strings.Replace(transport, `formControlName="password"`, `formControlName="password" id="account-password" aria-label="Current password"`, 1), false},
		{strings.Replace(transport, `formControlName="password"`, `formControlName="password" autocomplete="current-password"`, 1), false},
		{strings.Replace(transport, "smtp.example.org", "example.org", 1), false},
		{strings.Replace(transport, "smtp.example.org", "notsmtp.example.org", 1), false},
		{strings.Replace(transport, `formControlName="refreshToken"`, `formControlName="loginSecret"`, 1), false},
		{strings.Replace(transport, `formControlName="user"`, `formControlName="email"`, 1), false},
	} {
		expectContext(t, map[string]string{page: example.source}, page, "a11y-input-missing-autocomplete", example.contextual)
	}
}
