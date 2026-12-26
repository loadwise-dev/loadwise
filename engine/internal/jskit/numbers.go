package jskit

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// NumberToString is String(number): shortest round-trip digits, no ".0", exponent form outside 1e-6..1e21.
func NumberToString(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	case value == 0:
		return "0"
	}
	sign := ""
	if value < 0 {
		sign, value = "-", -value
	}
	digits, exponent := shortestDigits(value)
	return sign + layoutDigits(digits, exponent)
}

// shortestDigits returns the shortest digit string that round-trips and n such that value = 0.digits * 10^n
// (the n of the ECMAScript Number::toString algorithm).
func shortestDigits(value float64) (string, int) {
	scientific := strconv.FormatFloat(value, 'e', -1, 64) // d.ddde+XX
	mantissa, exponentText, _ := strings.Cut(scientific, "e")
	exponent, _ := strconv.Atoi(exponentText)
	return strings.Replace(mantissa, ".", "", 1), exponent + 1
}

func layoutDigits(digits string, n int) string {
	k := len(digits)
	switch {
	case k <= n && n <= 21:
		return digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return "0." + strings.Repeat("0", -n) + digits
	}
	exponent := n - 1
	exponentSign := "+"
	if exponent < 0 {
		exponentSign, exponent = "-", -exponent
	}
	suffix := "e" + exponentSign + strconv.Itoa(exponent)
	if k == 1 {
		return digits + suffix
	}
	return digits[:1] + "." + digits[1:] + suffix
}

// ToFixed is value.toFixed(digits) for digits 0..100 (else it panics, where JavaScript throws a RangeError). It rounds
// the exact binary value half up in magnitude, so 1.005.toFixed(2) is "1.00" and 2.5.toFixed(0) is "3".
func ToFixed(value float64, digits int) string {
	if digits < 0 || digits > 100 {
		panic("jskit: toFixed digits out of range")
	}
	if math.IsNaN(value) {
		return "NaN"
	}
	if math.Abs(value) >= 1e21 {
		return NumberToString(value)
	}
	sign := ""
	if value < 0 {
		sign, value = "-", -value
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	scaled := new(big.Rat).Mul(new(big.Rat).SetFloat64(value), new(big.Rat).SetInt(scale))
	scaled.Add(scaled, big.NewRat(1, 2))
	rounded := new(big.Int).Quo(scaled.Num(), scaled.Denom()) // non-negative, so truncation is floor
	text := rounded.String()
	if digits > 0 {
		if len(text) <= digits {
			text = strings.Repeat("0", digits-len(text)+1) + text
		}
		text = text[:len(text)-digits] + "." + text[len(text)-digits:]
	}
	return sign + text
}

// Round is Math.round: ties go toward +Infinity, and -0.5..-0 give -0.
func Round(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) >= 1<<52 {
		return value
	}
	floor := math.Floor(value)
	result := floor
	if value-floor >= 0.5 {
		result = floor + 1
	}
	if result == 0 && (value < 0 || math.Signbit(value)) {
		return math.Copysign(0, -1)
	}
	return result
}

// ToLocaleString is value.toLocaleString('en-US'): grouped with commas, at most 3 fraction digits.
func ToLocaleString(value float64) string {
	return ToLocaleStringMax(value, 3)
}

// ToLocaleStringMax is value.toLocaleString('en-US', { maximumFractionDigits }). Intl rounds the shortest decimal
// form of the number half away from zero (unlike toFixed, 1.005 with 2 digits gives "1.01").
func ToLocaleStringMax(value float64, maximumFractionDigits int) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "∞"
	case math.IsInf(value, -1):
		return "-∞"
	}
	sign := ""
	if value < 0 || math.Signbit(value) {
		sign, value = "-", math.Abs(value)
	}
	integer, fraction := roundedDecimal(value, maximumFractionDigits)
	fraction = strings.TrimRight(fraction, "0")
	if fraction != "" {
		fraction = "." + fraction
	}
	return sign + groupThousands(integer) + fraction
}

// roundedDecimal splits the shortest decimal form of a non-negative number into integer and fraction digits,
// rounded half up to the given number of fraction digits.
func roundedDecimal(value float64, fractionDigits int) (string, string) {
	if value == 0 {
		return "0", ""
	}
	digits, n := shortestDigits(value)
	if n <= 0 {
		digits, n = strings.Repeat("0", 1-n)+digits, 1
	}
	if len(digits) < n {
		digits += strings.Repeat("0", n-len(digits))
	}
	keep := n + fractionDigits
	if keep >= len(digits) {
		return digits[:n], digits[n:]
	}
	roundUp := digits[keep] >= '5'
	kept := []byte(digits[:keep])
	for position := len(kept) - 1; roundUp && position >= 0; position-- {
		if kept[position] == '9' {
			kept[position] = '0'
			continue
		}
		kept[position]++
		roundUp = false
	}
	text := string(kept)
	if roundUp {
		text, n = "1"+text, n+1
	}
	return text[:n], text[n:]
}

func groupThousands(integer string) string {
	var grouped strings.Builder
	for index, digit := range integer {
		if index > 0 && (len(integer)-index)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return grouped.String()
}

// ParseInt is parseInt(text, radix); radix 0 means "not given". ok is false where JavaScript returns NaN.
func ParseInt(text string, radix int) (float64, bool) {
	text = TrimStart(text)
	negative := false
	if text != "" && (text[0] == '-' || text[0] == '+') {
		negative = text[0] == '-'
		text = text[1:]
	}
	stripPrefix := true
	switch {
	case radix == 0:
		radix = 10
	case radix < 2 || radix > 36:
		return 0, false
	case radix != 16:
		stripPrefix = false
	}
	if stripPrefix && len(text) >= 2 && text[0] == '0' && (text[1] == 'x' || text[1] == 'X') {
		text, radix = text[2:], 16
	}
	end := 0
	for end < len(text) && digitValue(text[end]) < radix {
		end++
	}
	if end == 0 {
		return 0, false
	}
	var result float64
	if radix == 10 {
		result, _ = strconv.ParseFloat(text[:end], 64)
	} else {
		integer, _ := new(big.Int).SetString(text[:end], radix)
		result, _ = new(big.Float).SetInt(integer).Float64()
	}
	if negative {
		result = -result
	}
	return result, true
}

// digitValue is the value of an ASCII alphanumeric digit, or 36 for anything else.
func digitValue(character byte) int {
	switch {
	case character >= '0' && character <= '9':
		return int(character - '0')
	case character >= 'a' && character <= 'z':
		return int(character-'a') + 10
	case character >= 'A' && character <= 'Z':
		return int(character-'A') + 10
	}
	return 36
}

// ParseFloat is parseFloat(text): the longest numeric prefix after leading whitespace. ok is false where JavaScript
// returns NaN.
func ParseFloat(text string) (float64, bool) {
	text = TrimStart(text)
	signLength := 0
	if text != "" && (text[0] == '-' || text[0] == '+') {
		signLength = 1
	}
	rest := text[signLength:]
	if strings.HasPrefix(rest, "Infinity") {
		return math.Inf(signOf(text)), true
	}
	end := decimalPrefixLength(rest)
	if end == 0 {
		return 0, false
	}
	return parseDecimal(text[:signLength+end]), true
}

func signOf(text string) int {
	if strings.HasPrefix(text, "-") {
		return -1
	}
	return 1
}

// decimalPrefixLength returns the length of the longest StrUnsignedDecimalLiteral (without Infinity) at the start of
// text, or 0 when there is none.
func decimalPrefixLength(text string) int {
	index := 0
	for index < len(text) && isDecimalDigit(text[index]) {
		index++
	}
	integerDigits := index
	fractionDigits := 0
	if index < len(text) && text[index] == '.' {
		fractionStart := index + 1
		end := fractionStart
		for end < len(text) && isDecimalDigit(text[end]) {
			end++
		}
		fractionDigits = end - fractionStart
		if integerDigits > 0 || fractionDigits > 0 {
			index = end
		}
	}
	if integerDigits == 0 && fractionDigits == 0 {
		return 0
	}
	if index < len(text) && (text[index] == 'e' || text[index] == 'E') {
		exponentEnd := index + 1
		if exponentEnd < len(text) && (text[exponentEnd] == '+' || text[exponentEnd] == '-') {
			exponentEnd++
		}
		digitsStart := exponentEnd
		for exponentEnd < len(text) && isDecimalDigit(text[exponentEnd]) {
			exponentEnd++
		}
		if exponentEnd > digitsStart {
			index = exponentEnd
		}
	}
	return index
}

func isDecimalDigit(character byte) bool {
	return character >= '0' && character <= '9'
}

// parseDecimal parses text already checked to be a signed decimal literal; Go accepts "5." and ".5" as well.
func parseDecimal(text string) float64 {
	result, _ := strconv.ParseFloat(text, 64) // out-of-range input gives +-Inf, as in JavaScript
	return result
}

// ToNumber is Number(text) for a string. ok is false where JavaScript returns NaN.
func ToNumber(text string) (float64, bool) {
	text = Trim(text)
	if text == "" {
		return 0, true
	}
	if len(text) > 2 && text[0] == '0' {
		switch text[1] {
		case 'x', 'X':
			return parseRadixDigits(text[2:], 16)
		case 'o', 'O':
			return parseRadixDigits(text[2:], 8)
		case 'b', 'B':
			return parseRadixDigits(text[2:], 2)
		}
	}
	signLength := 0
	if text[0] == '-' || text[0] == '+' {
		signLength = 1
	}
	rest := text[signLength:]
	if rest == "Infinity" {
		return math.Inf(signOf(text)), true
	}
	if decimalPrefixLength(rest) != len(rest) || rest == "" {
		return 0, false
	}
	return parseDecimal(text), true
}

func parseRadixDigits(digits string, radix int) (float64, bool) {
	for index := 0; index < len(digits); index++ {
		if digitValue(digits[index]) >= radix {
			return 0, false
		}
	}
	integer, _ := new(big.Int).SetString(digits, radix)
	result, _ := new(big.Float).SetInt(integer).Float64()
	return result, true
}

// NumberOrNaN is `Number(text)` as one value, NaN for text that is not a number.
func NumberOrNaN(text string) float64 {
	number, ok := ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}
