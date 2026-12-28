package corerules_test

import "testing"

func TestCreatingAnotherUsersAccount(t *testing.T) {
	const fields = `<input type="text" name="username"><input type="password" name="password"><input type="email" name="email">`
	for _, example := range []struct {
		source     string
		contextual bool
	}{
		// An administrator's popup for adding somebody else's account, password included.
		{`<button class="add-new-user-btn">Add New User</button><form>` + fields + `</form>`, true},
		{`<form><h2>Create new user</h2>` + fields + `</form>`, true},
		// Somebody creating their own account.
		{`<form><h2>New user</h2>` + fields + `</form>`, false},
		{`<form><h2>Create a new account</h2>` + fields + `</form>`, false},
	} {
		checkAddressPurpose(t, "page.html", example.source, example.contextual)
	}
}
