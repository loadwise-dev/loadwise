package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestNonPersonalAddressEditors(t *testing.T) {
	const billing = `const page = <div>{editing ? <div><div>
            <input type="email" value={billingEmail} onChange={update} placeholder="Enter billing email" />
        </div></div> : <div><div><div>{currentTeam?.billingEmail || "No email"}</div></div></div>}</div>`
	const device = `<section><div><input type="email" id="email" placeholder="reader@kindle.com"></div>
        <div><select id="device-platform"></select></div></section>`
	const recipient = `<div><input [(ngModel)]="record._feedbackRecipientEmail" type="email"></div>`
	const list = `const page = <div><input id="email" type="text" value={selectedEmail} onChange={update}
        onKeyDown={(e: React.KeyboardEvent<HTMLInputElement>) => {
            if (e.key === "Backspace" && !e.currentTarget.value) handleRemoveEmail(emails[emails.length - 1]);
            if (e.key === "Enter") handleAddEmail(e.currentTarget.value);
        }}
        onBlur={(e) => { handleAddEmail(e.currentTarget.value); }} /></div>`
	for _, sample := range []struct {
		file, source, before, after string
	}{
		{"Settings.tsx", billing, "currentTeam", "user"},
		{"Settings.tsx", billing, "{billingEmail}", "{myEmail}"},
		{"Editor.html", device, "device-platform", "country"},
		{"Editor.html", device, "kindle.com", "example.org"},
		{"Editor.html", recipient, "_feedbackRecipientEmail", "email"},
		{"Editor.html", recipient, "_feedbackRecipientEmail", "recipientEmailConfirmation"},
		{"Access.tsx", list, "handleRemoveEmail", "clearError"},
		{"Access.tsx", list, "handleAddEmail", "validateEmail"},
		{"Access.tsx", list, "onBlur", "onFocus"},
		{"Access.tsx", list, `id="email"`, `id="email" name="email"`},
	} {
		checkAddressPurpose(t, sample.file, sample.source, true)
		checkAddressPurpose(t, sample.file, strings.Replace(sample.source, sample.before, sample.after, 1), false)
	}
}

func TestServerContactAddress(t *testing.T) {
	const source = `<template><section>
        <FormField label="Server name" for="server"><input id="server" v-model="settings.general.name"></FormField>
        <div><FormField label="Contact email" for="address">
            <input type="email" v-model="settings.general.contact_email" id="address">
        </FormField></div>
    </section></template>`
	for _, sample := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{"Server name", "Your name", false},
		{"settings.general.name", "other.name", false},
		{"Contact email", "Your email", false},
		{"contact_email", "login_email", false},
		{"v-model", "value", false},
		{`for="server"`, `for="profile"`, false},
		{"<div>", "</section><section><div>", false},
	} {
		text := strings.Replace(source, sample.before, sample.after, 1)
		document := template.TemplateDocument("Settings.vue", text, template.DialectVue, nil)
		requireControlContext(t, document, "a11y-input-missing-autocomplete", sample.contextual)
	}
}

func TestProvisionedUserEmail(t *testing.T) {
	const source = `const modal = <><form onSubmit={submit}>
        <div><h4>Add a user</h4></div>
        <div><label>Email</label><input type="email" onChange={update}/></div>
        <div><input type="submit" value="Add user" /></div>
        {success && <div role="alert">User added! They can now sign in.</div>}
    </form></>`
	for _, sample := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{"They can", "You can", false},
		{`type="submit"`, `type="submit" form="other"`, false},
		{"Add user", "Register", false},
		{"<label>", `<input type="password" autocomplete="new-password"/><label>`, false},
		{"<label>", `<input type="email"/><label>`, false},
		{"{success", "</form><form>{success", false},
	} {
		checkAddressPurpose(t, "People.tsx", strings.Replace(source, sample.before, sample.after, 1), sample.contextual)
	}
}

func TestEmployeeContactField(t *testing.T) {
	const source = `<section>
        <div><label>Employee email</label><input type="email" value={employeeEmail} onChange={update}/></div>
        <div><input type="text" value={employeeName} onChange={update}/></div>
        <div><input type="text" value={employeePosition} onChange={update}/></div>
        <div><button onClick={createEmployee}>Create employee</button></div>
    </section>`
	for _, example := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{"createEmployee", "saveProfile", false},
		{"employeeEmail", "myEmail", false},
		{"employeeName", "profileName", false},
		{"<section>", `<section><div><input type="password" autocomplete="new-password"/></div>`, false},
		{"createEmployee", "createEmployeeProfile", false},
		{`<div><button onClick={createEmployee}>Create employee</button></div>`, `<form><button onClick={createEmployee}>Create employee</button></form>`, false},
	} {
		checkAddressPurpose(t, "Profile.tsx", strings.Replace(source, example.before, example.after, 1), example.contextual)
	}
}

func TestExplicitInvitationHint(t *testing.T) {
	const source = `<form><fieldset>
        <label for="managerEmail">Organization manager email<abbr>*</abbr></label>
        <span>The user will be created and invited if necessary.</span>
        <input type="email" name="managerEmail" id="managerEmail" required>
    </fieldset></form>`
	for _, example := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{"managerEmail", "managerOrgEmail", true},
		{"managerEmail", "accountEmail", false},
		{"will be created and invited", "was already invited", false},
		{"created and invited", "asked to accept the invitation", false},
		{"</span>", "</span></fieldset><fieldset>", false},
		{`for="managerEmail"`, `for="other"`, false},
	} {
		text := strings.ReplaceAll(source, example.before, example.after)
		document := template.TemplateDocument("Manage.svelte", text, template.DialectSvelte, nil)
		requireControlContext(t, document, "a11y-input-missing-autocomplete", example.contextual)
	}
}

func TestNewSegmentName(t *testing.T) {
	const source = `<Dialog formComponent={<div>
        <label><input type="radio" name="mode" value={'update'}/><span>Save changes</span></label>
        <label><input type="radio" name="mode" value={'new'}/><span>{t("filters.create_segment")}</span></label>
        {action === "new" && <input id="name" name="name" type="email" ref={inputRef}/>}
    </div>}/>`
	for _, example := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{`t("filters.create_segment")`, `I18n.t('filters.create_segment')`, true},
		{`{t("filters.create_segment")}`, "Create segment", true},
		{"create_segment", "create_member", false},
		{"'update'", "'join'", false},
		{`name="name"`, `name="account"`, false},
		{`id="name"`, `id="email"`, false},
	} {
		checkAddressPurpose(t, "Edit.tsx", strings.Replace(source, example.before, example.after, 1), example.contextual)
	}
}

func TestGenericSearchSubmission(t *testing.T) {
	const source = `export default function SearchInput({onSubmit, placeholder}) {
        return <div><div><div><Icon/></div>
            <input id="email" value={value} onChange={update} placeholder={placeholder}/>
        </div><button onClick={()=>onSubmit(value)}>Submit</button></div>
    }`
	for _, example := range []struct {
		before, after string
		contextual    bool
	}{
		{"", "", true},
		{`id="email"`, `type="email" id="email"`, false},
		{"onSubmit(value)", "onSubmit(profileEmail)", false},
		{"onSubmit(value)", "saveProfile(value)", false},
		{`placeholder={placeholder}`, `placeholder="Enter your email"`, false},
		{`placeholder={placeholder}`, `placeholder={profileEmailLabel}`, false},
		{`id="email"`, `id="email" name="email"`, false},
	} {
		checkAddressPurpose(t, "SearchInput.tsx", strings.Replace(source, example.before, example.after, 1), example.contextual)
	}
	checkAddressPurpose(t, "Account.tsx", source, false)
	profile := strings.NewReplacer("{value}", "{email}", "(value)", "(email)").Replace(source)
	checkAddressPurpose(t, "SearchInput.tsx", profile, false)
}
