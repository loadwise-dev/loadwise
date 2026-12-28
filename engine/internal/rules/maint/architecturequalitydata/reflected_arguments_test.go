package architecturequalitydata

import "testing"

func TestArgumentsHandedToReflectAreContextual(t *testing.T) {
	for code, contextual := range map[string]bool{
		"function wrap() { return Reflect.apply(target, this, arguments); }":                                                                                                             true,
		"import { ReflectApply } from './saved'; function wrap() { return ReflectApply(target, this, arguments); }":                                                                      true,
		"const natives = { apply: Reflect.apply }; function wrap() { return natives.apply(target, this, arguments); }":                                                                   true,
		"const call = Reflect.apply.bind(Reflect); function wrap() { return call(target, this, arguments); }":                                                                            true,
		"const { construct, apply: call } = Reflect; function wrap() { return new.target ? construct(target, arguments, new.target) : call(target, this, arguments); }":                  true,
		"const saved = { apply: Reflect.apply, construct: Reflect.construct }; const { apply, construct } = saved; function wrap() { return construct(target, arguments, new.target); }": true,
		"function wrap() { return ReflectApply(target, other, arguments); }":                                                                                                             false,
		"function wrap() { return send(target, this, arguments); }":                                                                                                                      false,
		"function wrap() { return Reflect.construct(target, arguments, options); }":                                                                                                      false,
		"function wrap() { return Reflect.construct(target, arguments, import.meta); }":                                                                                                  false,
		"function wrap() { Reflect.apply(target, this, arguments); return arguments[0]; }":                                                                                               false,
		"function wrap() { return applyDefaults(options, this, arguments); }":                                                                                                            false,
		"function wrap() { return discounts.apply(order, this, arguments); }":                                                                                                            false,
		"function wrap() { return reconstruct(order, arguments, new.target); }":                                                                                                          false,
		"const { apply: call } = Reflect; function wrap() { return discounts.apply(order, this, arguments); }":                                                                           false,
		"const natives = { apply: Reflect.applyAll }; function wrap() { return natives.apply(target, this, arguments); }":                                                                false,
		"const apply = Reflect.construct; function wrap() { return apply(target, this, arguments); }":                                                                                    false,
	} {
		reason := contextOfRule(t, nil, "a.ts", "export {};\n"+code, "arguments-object")
		if (reason != "") != contextual {
			t.Errorf("%q: reason = %q, want contextual = %v", code, reason, contextual)
		}
	}
}
