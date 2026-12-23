package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestAddressListEntry(t *testing.T) {
	const field = `<input type="email" value={address} onChange={update} />`
	const add = `<button type="button" onClick={addSender}>Add</button>`
	for _, example := range []struct {
		view       string
		contextual bool
	}{
		{field + add, true},
		{field + `<button onClick={blockSender}>Block</button>`, true},
		{field + `<button onClick={saveEmail}>Save</button>`, false},
		{field + `<button onClick={addSenderProfile}>Add</button>`, false},
		{field + `<button onClick={submit}>Add sender</button>`, false},
		{field + `<input type="password" />` + add, false},
		{field + add + field, false},
		{field + `<div>` + add + `</div>`, false},
	} {
		checkAddressPurpose(t, "entry.tsx", "export const Entry = () => <div>"+example.view+"</div>", example.contextual)
	}
}

func TestThirdPartyContact(t *testing.T) {
	const address = `<input type="email" value={email} onChange={write} onKeyDown={commit} onBlur={() => email && commit()} />`
	const send = `<button onClick={() => recipients.length > 0 && sendMessage()}>Send</button>`
	const validate = `<input type="email" value={email} onChange={write} onKeyDown={validate} onBlur={() => revalidate()} />`
	const phone = `<input type="text" name="phone" value={person.phone} onChange={write} />`
	const role = `<div><select name="role" value={person.role} onChange={changeRole} /></div>`
	const editor = `const Record = () => <form onSubmit={save}><div>` + phone + `</div>`
	const contact = `const update = {contactId: contact.id, phone: person.phone};`
	for _, example := range []struct {
		file, source string
		contextual   bool
	}{
		{"send.tsx", `<div><div>` + address + `</div><div>` + send + `</div></div>`, true},
		{"send.tsx", `<div><div>` + validate + `</div><div>` + send + `</div></div>`, false},
		{"send.tsx", `<div><div>` + strings.Replace(validate, "revalidate()", "field.validate()", 1) + `</div><div>` + send + `</div></div>`, false},
		{"send.tsx", `<div><form>` + address + `</form><div>` + send + `</div></div>`, false},
		{"send.tsx", `<div><form id="profile" /><div>` + strings.Replace(address, "<input", `<input form="profile"`, 1) + `</div><div>` + send + `</div></div>`, false},
		{"send.tsx", `<div><div>` + address + `</div><div>` + strings.Replace(send, "<button", `<button form="other"`, 1) + `</div></div>`, false},
		{"send.tsx", `<div><div>` + address + `</div><div><button onClick={() => email.length > 0 && sendMessage()}>Verify</button></div></div>`, false},
		{"send.tsx", `<div><div><input type="email" value={email} onChange={write} /></div><div>` + send + `</div></div>`, false},
		{"send.tsx", `<div><div>` + address + `</div><form>` + send + `</form></div>`, false},
		{"EditContact.tsx", contact + editor + "</form>", true},
		{"EditContact.tsx", contact + `const Other = () => <form onSubmit={saveContact} />;` + editor + "</form>", false},
		{"UpdateContactForm.jsx", `const data = { contactId: props.contact.objectId };` + editor + "</form>", true},
		{"EditContact.tsx", editor + "</form>", false},
		{"Profile.tsx", contact + editor + "</form>", false},
		{"CreateMember.tsx", editor + role + "</form>", true},
		{"CreateMember.tsx", editor + "</form>", false},
		{"AddUser.tsx", editor + `<div><select name="role" value={owner.role} /></div></form>`, false},
		{"CreateMember.tsx", editor + role + `<input type="password" /></form>`, false},
		{"Signup.tsx", editor + role + "</form>", false},
		{"DocumentField.tsx", `<input type="email" placeholder={hint} value={fieldValue} onChange={write} />`, false},
	} {
		checkAddressPurpose(t, example.file, example.source, example.contextual)
	}
}

func TestRelayAndMockContact(t *testing.T) {
	const relay = `<input type="email" value={relayAddress} onChange={write} />`
	const send = `<button onClick={handleRelayToCustom}>Send</button>`
	const mock = `const [entry, setEntry] = useState<Profile>(randomMock);`
	const email = `<input type="email" value={entry.email} onChange={write} />`
	const firstName = `<input id="firstName" value={entry.firstName} onChange={write} />`
	for _, example := range []struct {
		file, source string
		contextual   bool
	}{
		{"relay.tsx", "<div>" + relay + send + "</div>", true},
		{"relay.tsx", "<div>" + email + send + "</div>", false},
		{"relay.tsx", "<div>" + relay + `<button onClick={verifyAddress}>Verify</button></div>`, false},
		{"apps/testbed/src/Contact.tsx", mock + email, true},
		{"apps/testbed/src/Contact.tsx", mock + firstName, true},
		{"apps/testbed/src/Contact.tsx", email, false},
		{"apps/profile/src/Contact.tsx", mock + email, false},
		{"apps/testbed/src/Contact.tsx", mock + `<input type="email" value={owner.email} onChange={write} />`, false},
	} {
		checkAddressPurpose(t, example.file, example.source, example.contextual)
	}
}

func TestHTMLMemberAddress(t *testing.T) {
	const field = `<div><input type="email" id="new-member-email"><label>Address</label></div>`
	const add = `<button type="button" id="addMember">Add</button>`
	const email = `<div><input type="email" name="email"></div>`
	const admin = `<div><input type="checkbox" id="isAdmin"></div>`
	const create = `<div><button type="button" id="js-create-user">Create</button></div>`
	const provision = `<section id="createUser"><div><form>`
	const end = "</form></div></section>"
	for _, example := range []struct {
		view       string
		contextual bool
	}{
		{"<div>" + field + add + "</div>", true},
		{`<div><div><input type="email" id="newMemberMail"></div><button type="button" id="add-new-member"></button></div>`, true},
		{"<div>" + email + add + "</div>", false},
		{"<div>" + field + `<button type="button" id="joinTeam"></button></div>`, false},
		{"<form>" + field + add + `<input type="password"></form>`, false},
		{"<div>" + field + strings.Replace(add, "<button", `<button form="profile"`, 1) + "</div>", false},
		{"<div>" + strings.Replace(field, "<label>", `<input type="password"><label>`, 1) + add + "</div>", false},
		{provision + email + admin + create + end, true},
		{`<form id="add-member">` + email + strings.Replace(admin, "isAdmin", "permission_admin", 1) + strings.Replace(create, "js-create-user", "AddMember", 1) + "</form>", true},
		{`<form id="profile">` + email + admin + create + "</form>", false},
		{`<form id="profile"></form>` + provision + strings.Replace(email, "<input", `<input form="profile"`, 1) + admin + create + end, false},
		{provision + email + create + end, false},
		{provision + email + admin + end + create, false},
		{provision + email + admin + `<input type="password">` + create + end, false},
		{provision + email + email + admin + create + end, false},
		{provision + email + admin + strings.Replace(create, "js-create-user", "saveProfile", 1) + end, false},
		{provision + email + strings.Replace(admin, "<input", `<input form="other"`, 1) + create + end, false},
	} {
		checkAddressPurpose(t, "team.html", example.view, example.contextual)
	}
}

func TestAngularContactPurpose(t *testing.T) {
	const email = `<input type="email" formControlName="email">`
	const provision = `<form [formGroup]="details" (ngSubmit)="createUser()">` + email + `<input type="password">`
	const permissions = `<div><p-checkbox formControlName="permissionAdmin"></p-checkbox></div>`
	for _, example := range []struct {
		view       string
		contextual bool
	}{
		{`<input type="email" [(ngModel)]="recipient.email">`, true},
		{`<input type="email" mailInput [(ngModel)]="provider.fromAddress">`, true},
		{`<input type="email" [(ngModel)]="profile.email">`, false},
		{`<input type="email" [(ngModel)]="provider.email">`, false},
		{`<input type="email"><div [(ngModel)]="recipient.email"></div>`, false},
		{`<form [formGroup]="mail" (ngSubmit)="createEmailRecipient()"><div>` + email + `</div></form>`, true},
		{`<form [formGroup]="mail" (ngSubmit)="saveProfile()">` + email + `</form>`, false},
		{provision + permissions + "</form>", true},
		{provision + "</form>" + permissions, false},
		{provision + "</form>", false},
		{`<form [formGroup]="details" (ngSubmit)="signUp()">` + email + permissions + "</form>", false},
	} {
		checkAddressPurpose(t, "account.component.html", example.view, example.contextual)
	}
}

func TestTextAddressInvitation(t *testing.T) {
	const field = `<div><input type="text" name="email"></div>`
	const message = `<textarea name="message"></textarea>`
	const form = `<form id="inviteForm">`
	const send = `<input type="submit" value="Send invitations">`
	for _, sample := range []struct {
		source     string
		contextual bool
	}{
		{form + field + message + send + "</form>", true},
		{form + field + send + "</form>", false},
		{form + field + message + `<input type="password">` + send + "</form>", false},
		{form + field + "</form><form>" + message + send + "</form>", false},
		{form + field + message + `<input type="submit" value="Accept invitation"></form>`, false},
		{"<form>" + field + message + send + "</form>", false},
	} {
		checkAddressPurpose(t, "invite.html", sample.source, sample.contextual)
	}
}

func TestControlledInvitationAddress(t *testing.T) {
	const field = `<input type="email" value={inviteEmail} onInput={updateEmail} />`
	const form = `<form onSubmit={this.invite}>`
	const password = `<input type="password" />`
	for _, sample := range []struct {
		source     string
		contextual bool
	}{
		{form + "<div>" + field + "</div></form>", true},
		{`<form onSubmit={sendInvitation}>` + strings.Replace(field, "inviteEmail", "invitationEmail", 1) + "</form>", true},
		{`<form onSubmit={acceptInvite}>` + field + "</form>", false},
		{`<form onSubmit={requestInvite}>` + field + "</form>", false},
		{`<form onSubmit={resetPassword}>` + field + "</form>", false},
		{`<form onSubmit={login}>` + field + "</form>", false},
		{form + field + `<input type="text" {...props} /></form>`, false},
		{form + field + "<div>" + password + "</div></form>", false},
		{form + field + `<input type={kind} /></form>`, false},
		{form + `<input type="email" value={email} onInput={updateEmail} /></form>`, false},
		{form + `<input type="email" value={inviteEmail} onInput={updateEmail} form="login" /></form>`, false},
		{form + "</form><form>" + field + "</form>", false},
		{`<form id="account" onSubmit={this.invite}>` + field + `</form><input type="password" form="account" />`, false},
	} {
		source := `<div>` + sample.source + `<form id="login">` + password + "</form></div>"
		checkAddressPurpose(t, "Manage.tsx", source, sample.contextual)
	}
}

func checkAddressPurpose(t *testing.T, filename, source string, contextual bool) {
	t.Helper()
	var document *template.MarkupDocument
	if strings.HasSuffix(filename, ".html") {
		document = template.TemplateDocument(filename, source, template.DialectAngular, nil)
	} else {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + filename}, source, core.ScriptKindTSX)
		document = a11ycore.JSXDocument(file, filename)
	}
	found := false
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == "a11y-input-missing-autocomplete" {
			found = true
			if (finding.String("contextualReason") != "") != contextual {
				t.Errorf("wrong autocomplete context in %s: %s", filename, source)
			}
		}
	}
	if !found {
		t.Errorf("missing autocomplete finding in %s", source)
	}
}
