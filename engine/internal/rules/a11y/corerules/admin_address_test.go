package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestAdminAddressPurpose(t *testing.T) {
	const invitation = `<form id="other"></form><form method="post" action="/invites/new">
		<div><label for="email">Recipient Email</label><div><input name="email" type="text"></div></div>
		<div><input type="submit" value="Send Invitation"></div></form>`
	const delivery = `<fieldset><legend>To email</legend>
		<input type="email" x-model="testEmail">
		<button type="button" @click.prevent="doSMTPTest(server, index)">Send test</button></fieldset>`
	const account = `<form method="post">
		<input name="username" autocomplete="off" x-model="user.username">
		<label>Email<input type="email" name="email" x-model="user.email"></label>
		<select name="status" x-model="user.status"><option value="enabled">Enabled</option><option value="disabled">Disabled</option></select>
		<select name="role" x-model="user.role"></select>
	</form>`
	translatedDelivery := strings.Replace(delivery, "To email", `{{ tr "mail.toEmail" }}`, 1)
	translatedAccount := strings.NewReplacer("<label>Email", `<label>{{ tr "fields.email" }}`, "user.role", "user.roleId").Replace(account)
	check := func(t *testing.T, view string, contextual bool) {
		t.Helper()
		document := template.TemplateDocument("form.html", view, template.DialectHTML, nil)
		requireControlContext(t, document, "a11y-input-missing-autocomplete", contextual)
	}
	for _, view := range []string{invitation, delivery, account, translatedDelivery, translatedAccount} {
		check(t, view, true)
	}
	for _, example := range []struct {
		page, before, after string
	}{
		{invitation, "Recipient Email", "Your email"},
		{invitation, "Send Invitation", "Accept invitation"},
		{invitation, "/invites/new", "/register"},
		{invitation, "name=", `form="other" name=`},
		{invitation, "name=", `id="sender" name=`},
		{invitation, "name=", `aria-label="Your email" name=`},
		{delivery, "testEmail", "user.email"},
		{delivery, "doSMTPTest", "saveProfile"},
		{delivery, "To email", "Your email"},
		{delivery, "<button", `<button form="other"`},
		{delivery, "<input", `<input aria-label="Your email"`},
		{delivery, "<input", `<input placeholder="Your email"`},
		{translatedDelivery, "mail.toEmail", "profile.myEmail"},
		{translatedAccount, "fields.email", "profile.myEmail"},
		{account, "user.email", "profile.email"},
		{account, "disabled", "pending"},
		{account, "enabled", "other"},
		{account, "user.username", "profile.username"},
		{account, "user.role", "user.favoriteColor"},
		{account, "user.role", "profile.role"},
		{account, "user.status", "another.status"},
		{account, "<label>Email", "<label>Your email"},
		{account, "<label>Email<input", `<label>Email<input aria-label="Your email"`},
		{account, `name="status"`, `name="status" form="other"`},
		{account, `name="role"`, `name="role" form="other"`},
		{account, `<select name="role"`, `</form><form><select name="role"`},
	} {
		t.Run(example.before, func(t *testing.T) {
			check(t, strings.Replace(example.page, example.before, example.after, 1), false)
		})
	}
}
