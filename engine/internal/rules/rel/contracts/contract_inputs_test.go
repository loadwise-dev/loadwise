package contracts

import "testing"

func TestValidationPipeRequiresAnActiveOption(t *testing.T) {
	const strict = "new ValidationPipe({forbidNonWhitelisted: true})"
	for text, want := range map[string]bool{
		"app.useGlobalPipes(" + strict + ")":                                  true,
		"new ValidationPipe({ ...defaults, 'forbidNonWhitelisted': (true) })": true,
		"// " + strict:                     false,
		"/* " + strict + " */":             false,
		"const snippet = '" + strict + "'": false,
		"new ValidationPipe({}); const unused = {forbidNonWhitelisted:true}":          false,
		"new ValidationPipe({forbidNonWhitelisted:true, ...other})":                   false,
		"new ValidationPipe({forbidNonWhitelisted:true, forbidNonWhitelisted:false})": false,
		"new ValidationPipe({other: {forbidNonWhitelisted:true}})":                    false,
		"new ValidationPipe()": false,
		"new ValidationPipe({forbidNonWhitelisted: true} as ValidationPipeOptions)":                     true,
		"new ValidationPipe({forbidNonWhitelisted: true} satisfies ValidationPipeOptions)":              true,
		"new ValidationPipe(<ValidationPipeOptions>{forbidNonWhitelisted: true as boolean})":            true,
		"new ValidationPipe({forbidNonWhitelisted: true, ...(debug && {enableDebugMessages: true})})":   true,
		"new ValidationPipe({forbidNonWhitelisted: true, ...(debug ? {a: 1} : undefined)})":             true,
		"new ValidationPipe({forbidNonWhitelisted: true, ...{a: 1}})":                                   true,
		"new ValidationPipe({...(production && {forbidNonWhitelisted: true})})":                         true,
		"new ValidationPipe({forbidNonWhitelisted: false, ...(debug && {a: 1})})":                       false,
		"new ValidationPipe({forbidNonWhitelisted: true, ...(debug && {forbidNonWhitelisted: false})})": false,
		"new ValidationPipe({forbidNonWhitelisted: true, ...(debug ? {a: 1} : other)})":                 false,
		"new ValidationPipe({forbidNonWhitelisted: true, ...(debug && {...other})})":                    false,
		"new ValidationPipe({forbidNonWhitelisted: true, [name]: false})":                               false,
	} {
		if got := hasStrictValidationPipe(parseTypeScript("main.ts", text).AsNode()); got != want {
			t.Errorf("%s: strict = %v, want %v", text, got, want)
		}
	}
}

func TestEmptyJSONLocatorFallsBackToStart(t *testing.T) {
	if got := newJSONLocator(" \n")([]string{"paths"}); got != (position{1, 1}) {
		t.Fatalf("empty document located at %v", got)
	}
}

func TestNumericValidatorSpelling(t *testing.T) {
	validator := func(expression string) *inputValidator {
		scope := parseScope("api.ts", "import { z } from 'zod'; const input = "+expression+";")
		return newLookup("new", nil, nil, nil).validator(scope, scope.values["input"], 0)
	}
	for _, pair := range [][2]string{{"1", "1.0"}, {"1000", "1_000"}, {"1e3", "0x3e8"}} {
		before := validator("z.literal(" + pair[0] + ")")
		after := validator("z.literal(" + pair[1] + ")")
		if before == nil || after == nil || narrows(before, after) {
			t.Errorf("equivalent numeric validators %v compared as different or unknown", pair)
		}
	}
	if minimum := validator("z.string().min(1.2)"); minimum == nil || !minimum.hasMinimum || minimum.minimum != 2 {
		t.Errorf("unexpected fractional minimum: %+v", minimum)
	}
	if validator("z.string().min(1e309)") != nil || validator("z.string().min(limit)") != nil {
		t.Fatal("accepted out-of-range or unresolved minimum")
	}
}
