package corerules_test

import (
	"strings"
	"testing"
)

func TestSomebodyElsesField(t *testing.T) {
	const email = `<input type="email" name="email">`
	const bound = `export const F = () => <form onSubmit={save}><input type="email" value={%} onChange={write} /></form>`
	for _, example := range []struct {
		file, source string
		contextual   bool
	}{
		// Nothing says whose address it is: still reported.
		{"page.html", email, false},
		{"Reminder.tsx", `export const F = () => <input type="tel" />`, false},
		{"admin/accounts.html", email, true},
		{"crew/TeamRoster.html", email, true},
		{"SmtpSetup.html", email, true},
		{"SearchBox.html", `<input type="email">`, true},
		{"page.html", `<input type="email" name="customerEmail">`, true},
		{"page.html", `<input type="email" id="device-address">`, true},
		{"page.html", `<form action="/staff/new">` + email + `</form>`, true},
		{"page.html", `<h2>Add a user</h2>` + email, true},
		{"page.html", `<form><label>Recipient</label>` + email + `</form>`, true},
		{"page.html", `<form>` + email + `<button>Send invite</button></form>`, true},
		{"page.html", `<form><p>Server settings</p>` + email + `</form>`, true},
		{"Guests.tsx", strings.Replace(bound, "%", "selectedGuest.email", 1), true},
		{"Guests.tsx", strings.Replace(bound, "%", "guestEmail", 1), false},
		{"page.html", `<input type="email" placeholder="recipient@example.com">`, false},
		// Accepting an invitation asks for the visitor's own details.
		{"page.html", `<form><h1>Accept your invitation</h1>` + email + `<input type="password"></form>`, false},
		// Sign-in and self-service pages outrank the section they live in.
		{"admin/login.html", email, false},
		{"page.html", `<form action="/admin/forgot">` + email + `</form>`, false},
		{"user-settings/change-email.html", email, false},
		// The field itself addresses the visitor.
		{"account/settings/sync.html", `<input type="email" placeholder="Enter your email">`, false},
		{"page.html", `<h2>New user</h2><form><input type="email" name="email"><input type="password"></form>`, false},
		{"page.html", `<h3>Team</h3><input type="email" placeholder="Your email">`, false},
		// Words inside translation keys or longer words say nothing.
		{"page.html", `<label>{{ t("users.form.email") }}</label>` + email, false},
		{"Administration.html", email, false},
	} {
		checkAddressPurpose(t, example.file, example.source, example.contextual)
	}
}

func TestVisitorOwnedPages(t *testing.T) {
	const email = `<input type="email" name="email">`
	const form = `export const F = () => <form onSubmit={save}><input type="email" name="email" /></form>`
	for _, example := range []struct {
		file, source string
		contextual   bool
	}{
		// On a storefront the customer is the visitor.
		{"shop/customer/register.html", email, false},
		{"shop/checkout/CustomerDetails.tsx", form, false},
		{"customer/account/edit.tsx", form, false},
		{"page.html", `<form id="customer-registration">` + email + `</form>`, false},
		// An administrator's editors are about other people.
		{"admin/customers/edit.tsx", form, true},
		{"admin/customers/account.tsx", form, true},
		{"admin/members/profile.tsx", form, true},
		{"admin/customers/Editor.tsx", form, true},
		// First-run setup creates the installer's own administrator account.
		{"setup/create-admin.tsx", form, false},
		{"page.html", `<h1>Set up your shop</h1><h2>Admin account</h2>` + email, false},
		{"onboarding/TeamOwner.tsx", form, false},
		{"setup/DeviceForm.tsx", form, true},
		// Own profile and account pages.
		{"settings/Profile.tsx", form, false},
		{"settings/account/index.tsx", form, false},
		{"users/profile.tsx", form, false},
		{"admin/profile.tsx", form, false},
		// Settings alone are one's own; a server's or SMTP's are not.
		{"settings.html", `<input id="email">`, false},
		{"settings/Notifications.tsx", form, false},
		{"settings/Server.tsx", form, true},
		{"settings/Smtp.tsx", form, true},
		{"settings/team/index.tsx", form, true},
		{"server/views/page.html", email, false},
	} {
		checkAddressPurpose(t, example.file, example.source, example.contextual)
	}
}

func TestChoiceOfWordingIsNotEvidence(t *testing.T) {
	const field = `const card = <div><input type="email" value={draft.email} onInput={update} placeholder={props.editingColleague ? texts.theirs : texts.own} /></div>`
	checkAddressPurpose(t, "src/user/Details.tsx", field, false)
	checkAddressPurpose(t, "src/user/Details.tsx", strings.Replace(field, "draft.email", "editing.email", 1), true)
}
