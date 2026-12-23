package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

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
