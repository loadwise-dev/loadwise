package authcryptoplaintext

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// confirmations runs `check` on every call of main.ts and returns the confidence reason of each finding, "" for a
// finding that is not confirmed.
func confirmations(t *testing.T, files map[string]string, check model.SecurityCheck) []string {
	t.Helper()
	project := testprogram.New(t, files)
	file := project.File(t, "main.ts")
	reasons := []string{}
	context := securityContextOf(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(_ *rule.Context, report rule.Report) {
			reason := ""
			if report.Details != nil {
				if value, found := report.Details.Get("confidenceReason"); found {
					reason = value.(string)
				}
			}
			reasons = append(reasons, reason)
		},
	})
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			check(node, context)
		}
	})
	return reasons
}

func TestUnlimitedPasswordCheckIsConfirmedUnlessAttemptsAreCounted(t *testing.T) {
	const header = "import bcrypt from 'bcrypt'; declare const app: any; declare const users: any;\n"
	for source, want := range map[string]string{
		`app.post('/login', async (req: any) => bcrypt.compare(req.body.password, users.hash));`: ruleproof.UnlimitedCredentialCheck,
		`async function check(password: string) { return bcrypt.compare(password, users.hash) }
		app.post('/login', async (req: any) => check(req.body.password));`: ruleproof.UnlimitedCredentialCheck,
		`async function check(password: string) { if (users.passwordRetryCount > 5) return false; return bcrypt.compare(password, users.hash) }
		app.post('/login', async (req: any) => check(req.body.password));`: "",
		`app.post('/login', async (req: any) => users.find(req.body.email));`: "",
	} {
		got := confirmations(t, map[string]string{"main.ts": header + source}, checkRoute)
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: reasons %q, want %q", source, got, want)
		}
	}
}

func TestMathRandomIsConfirmedOnlyForUnguessableNames(t *testing.T) {
	for name, want := range map[string]string{
		"apiKey": ruleproof.GuessableCredential, "otp": ruleproof.GuessableCredential,
		"codeVerifier": ruleproof.GuessableCredential, "couponCode": ruleproof.GuessableCredential,
		"accessToken": ruleproof.GuessableCredential, "token": "", "secret": "", "sessionName": "", "nonce": "",
	} {
		source := "export const " + name + " = Math.random().toString(36);"
		got := confirmations(t, map[string]string{"main.ts": source}, CheckMathRandom)
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: reasons %q, want %q", name, got, want)
		}
	}
	catalogue := `export const entry = { description: "A random password.", getValue: () => { const password = Math.random().toString(36); return password } };`
	if got := confirmations(t, map[string]string{"main.ts": catalogue}, CheckMathRandom); !slices.Equal(got, []string{""}) {
		t.Errorf("sample data: reasons %q", got)
	}
}

func TestPlaintextPasswordIsConfirmedOnlyWithoutModelHooks(t *testing.T) {
	const header = "import express from 'express'; const app = express(); declare const db: any; declare const users: any; declare const User: any;\n"
	handler := func(body string) string {
		return header + "app.post('/u', async (req: any, res: any) => { " + body + " });"
	}
	repository := `declare const database: any;
	class Repository { create(entity: { password: string }) { return database.insertInto('users').values(entity).execute() } }
	const repository = new Repository();
	`
	for source, want := range map[string]string{
		handler("await db.collection('users').insertOne({ password: req.body.password })"):                                 ruleproof.UnhashedPasswordWrite,
		handler("const accounts = db.collection('users'); await accounts.insertOne({ password: req.body.password })"):      ruleproof.UnhashedPasswordWrite,
		handler("await db.insertInto('users').values({ password: req.body.password }).execute()"):                          ruleproof.UnhashedPasswordWrite,
		strings.Replace(handler("await repository.create({ password: req.body.password })"), header, header+repository, 1): ruleproof.UnhashedPasswordWrite,
		handler("await User.create({ password: req.body.password })"):                                                      "",
		handler("await users.updateOne({ password: req.body.password })"):                                                  "",
	} {
		got := confirmations(t, map[string]string{"main.ts": source}, CheckPlaintextPassword)
		if !slices.Contains(got, want) || (want == "" && slices.Contains(got, ruleproof.UnhashedPasswordWrite)) {
			t.Errorf("%s: reasons %q, want %q", source, got, want)
		}
	}
}
