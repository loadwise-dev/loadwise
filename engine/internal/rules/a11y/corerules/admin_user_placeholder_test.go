package corerules_test

import "testing"

func TestAdminAddUserPlaceholder(t *testing.T) {
	checkAddressPurpose(t, "src/components/admin/Users/AddUserModal.svelte",
		`<input type="email" bind:value={_user.email} placeholder={$i18n.t('Enter Your Email')} required />`, true)
	checkAddressPurpose(t, "src/components/account/ProfileModal.svelte",
		`<input type="email" bind:value={user.email} placeholder="Enter Your Email" required />`, false)
	checkAddressPurpose(t, "src/components/admin/login.svelte",
		`<input type="email" bind:value={email} placeholder="Enter Your Email" required />`, false)
	checkAddressPurpose(t, "src/components/admin/profile/EditUser.svelte",
		`<input type="email" bind:value={user.email} placeholder="Enter Your Email" required />`, false)
	checkAddressPurpose(t, "src/components/admin/account/settings/editing.svelte",
		`<input type="email" bind:value={user.email} placeholder="Enter Your Email" required />`, false)
	checkAddressPurpose(t, "src/components/admin/settings/editing.svelte",
		`<input type="email" bind:value={email} placeholder="Enter Your Email" required />`, false)
}
