package tsconfig

// TypeScript's computed compiler options that decide which extensions a config includes.

const (
	targetES2015         = 2
	targetES2020         = 7
	targetES2022         = 9
	targetESNext         = 99
	targetLatestStandard = 12

	moduleCommonJS = 1
	moduleES2015   = 5
	moduleES2020   = 6
	moduleES2022   = 7
	moduleESNext   = 99
	moduleNode16   = 100
	moduleNode20   = 102
	moduleNodeNext = 199

	resolutionClassic  = 1
	resolutionNode16   = 3
	resolutionNodeNext = 99
	resolutionBundler  = 100
)

func numberOption(options *Object, key string) (float64, bool) {
	value, _ := options.Get(key)
	number, ok := value.(float64)
	return number, ok
}

func emitScriptTarget(options *Object) float64 {
	target, ok := numberOption(options, "target")
	if !ok || target == 0 {
		return targetLatestStandard
	}
	return target
}

func emitModuleKind(options *Object) float64 {
	if module, ok := numberOption(options, "module"); ok {
		return module
	}
	switch target := emitScriptTarget(options); {
	case target == targetESNext:
		return moduleESNext
	case target >= targetES2022:
		return moduleES2022
	case target >= targetES2020:
		return moduleES2020
	case target >= targetES2015:
		return moduleES2015
	}
	return moduleCommonJS
}

func emitModuleResolution(options *Object) any {
	if value, ok := options.Get("moduleResolution"); ok && value != Undefined {
		return value
	}
	switch module := emitModuleKind(options); {
	case module == 0 || module == 2 || module == 3 || module == 4:
		return float64(resolutionClassic)
	case module == moduleNodeNext:
		return float64(resolutionNodeNext)
	case moduleNode16 <= module && module < moduleNodeNext:
		return float64(resolutionNode16)
	}
	return float64(resolutionBundler)
}

func resolveJSONModule(options *Object) bool {
	if value, ok := options.Get("resolveJsonModule"); ok && value != Undefined {
		return jsTruthy(value)
	}
	if module := emitModuleKind(options); module == moduleNode20 || module == moduleNodeNext {
		return true
	}
	return emitModuleResolution(options) == float64(resolutionBundler)
}

func allowJS(options *Object) bool {
	if value, ok := options.Get("allowJs"); ok && value != Undefined {
		return jsTruthy(value)
	}
	checkJS, _ := options.Get("checkJs")
	return jsTruthy(checkJS)
}
