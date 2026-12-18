package jskit

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"
)

// The expectations in testdata/expected.json come from real Node (testdata/generate.mjs).
type numberExpectation struct {
	NaN  bool   `json:"nan"`
	Bits string `json:"bits"`
}

func (e numberExpectation) matches(value float64, ok bool) bool {
	if e.NaN {
		return !ok
	}
	return ok && math.Float64bits(value) == mustBits(e.Bits)
}

func (e numberExpectation) String() string {
	if e.NaN {
		return "NaN"
	}
	return NumberToString(math.Float64frombits(mustBits(e.Bits)))
}

func mustBits(hex string) uint64 {
	bits, err := strconv.ParseUint(hex, 16, 64)
	if err != nil {
		panic(err)
	}
	return bits
}

func floatOf(hex string) float64 { return math.Float64frombits(mustBits(hex)) }

type stringExpectation struct {
	OK     bool   `json:"ok"`
	Result string `json:"result"`
}

type jsonForms struct {
	Compact string `json:"compact"`
	Indent2 string `json:"indent2"`
	Indent4 string `json:"indent4"`
	Indent0 string `json:"indent0"`
}

var expected struct {
	Strings       []string `json:"strings"`
	LocaleMatrix  [][]int  `json:"localeMatrix"`
	CompareMatrix [][]int  `json:"compareMatrix"`
	Sorts         []struct {
		Input  []string `json:"input"`
		Result []string `json:"result"`
	} `json:"sorts"`
	NumberToString []struct {
		Bits   string `json:"bits"`
		Result string `json:"result"`
	} `json:"numberToString"`
	ToFixed []struct {
		Bits   string `json:"bits"`
		Digits int    `json:"digits"`
		Result string `json:"result"`
	} `json:"toFixed"`
	JSONStrings []struct {
		Value  string `json:"value"`
		Result string `json:"result"`
		Indent string `json:"indent"`
	} `json:"jsonStrings"`
	JSONNumbers []struct {
		Bits   string `json:"bits"`
		Result string `json:"result"`
	} `json:"jsonNumbers"`
	JSONComposites map[string]jsonForms `json:"jsonComposites"`
	MarshalerCases []struct {
		jsonForms
		Source         string `json:"source"`
		OrderPreserved bool   `json:"orderPreserved"`
	} `json:"marshalerCases"`
	Trim []struct {
		Text      string `json:"text"`
		Trim      string `json:"trim"`
		TrimStart string `json:"trimStart"`
		TrimEnd   string `json:"trimEnd"`
	} `json:"trim"`
	Casing []struct {
		Text   string `json:"text"`
		Lower  string `json:"lower"`
		Upper  string `json:"upper"`
		Length int    `json:"length"`
	} `json:"casing"`
	Slices []struct {
		Text          string `json:"text"`
		Start         int    `json:"start"`
		End           int    `json:"end"`
		Slice         string `json:"slice"`
		Substring     string `json:"substring"`
		From          string `json:"from"`
		SubstringFrom string `json:"substringFrom"`
	} `json:"slices"`
	CharAt []struct {
		Text   string `json:"text"`
		Index  int    `json:"index"`
		Result string `json:"result"`
		Valid  bool   `json:"valid"`
	} `json:"charAt"`
	Indexes []struct {
		Text        string `json:"text"`
		Search      string `json:"search"`
		IndexOf     int    `json:"indexOf"`
		LastIndexOf int    `json:"lastIndexOf"`
	} `json:"indexes"`
	Pads []struct {
		Text     string `json:"text"`
		Length   int    `json:"length"`
		Pad      string `json:"pad"`
		PadStart string `json:"padStart"`
		PadEnd   string `json:"padEnd"`
	} `json:"pads"`
	Repeats []struct {
		Text   string `json:"text"`
		Count  int    `json:"count"`
		Result string `json:"result"`
	} `json:"repeats"`
	ParseInt []struct {
		Text   string            `json:"text"`
		Radix  int               `json:"radix"`
		Result numberExpectation `json:"result"`
	} `json:"parseInt"`
	ParseFloat []struct {
		Text   string            `json:"text"`
		Result numberExpectation `json:"result"`
	} `json:"parseFloat"`
	ToNumber []struct {
		Text   string            `json:"text"`
		Result numberExpectation `json:"result"`
	} `json:"toNumber"`
	ToLocale []struct {
		Bits                  string `json:"bits"`
		MaximumFractionDigits int    `json:"maximumFractionDigits"`
		Result                string `json:"result"`
	} `json:"toLocale"`
	Round []struct {
		Bits   string `json:"bits"`
		Result string `json:"result"`
	} `json:"round"`
	Normalize []struct {
		Text   string `json:"text"`
		Form   string `json:"form"`
		Result string `json:"result"`
	} `json:"normalize"`
	Encode []struct {
		Text      string `json:"text"`
		Component string `json:"component"`
		URI       string `json:"uri"`
	} `json:"encode"`
	Decode []struct {
		Text      string            `json:"text"`
		Component stringExpectation `json:"component"`
		URI       stringExpectation `json:"uri"`
	} `json:"decode"`
}

func TestMain(m *testing.M) {
	content, err := os.ReadFile("testdata/expected.json")
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(content, &expected); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestMapKeepsInsertionOrder(t *testing.T) {
	m := NewMap[string, int]()
	m.Set("b", 1)
	m.Set("a", 2)
	m.Set("c", 3)
	m.Set("b", 10) // re-set keeps position
	if !slices.Equal(m.Keys(), []string{"b", "a", "c"}) || !slices.Equal(m.Values(), []int{10, 2, 3}) {
		t.Fatalf("keys %v values %v", m.Keys(), m.Values())
	}
	if !m.Delete("b") || m.Delete("b") {
		t.Fatal("Delete should report presence once")
	}
	m.Set("b", 4) // delete + set moves to the end
	if !slices.Equal(m.Keys(), []string{"a", "c", "b"}) || m.Len() != 3 {
		t.Fatalf("keys %v", m.Keys())
	}
	if value, found := m.Get("zzz"); found || value != 0 {
		t.Fatal("missing key")
	}
	if value, found := m.Get("b"); !found || value != 4 || !m.Has("a") || m.Has("zzz") {
		t.Fatal("lookup")
	}
}

func TestMapEachSeesAdditionsAndSkipsDeletions(t *testing.T) {
	// Node: m=new Map([[1,1],[2,2],[3,3]]); m.forEach((v,k)=>{seen.push(k); if(k===1){m.delete(2);m.set(4,4)}}) -> [1,3,4]
	m := NewMap[int, int]()
	for key := 1; key <= 3; key++ {
		m.Set(key, key)
	}
	var seen []int
	m.Each(func(key, _ int) {
		seen = append(seen, key)
		if key == 1 {
			m.Delete(2)
			m.Set(4, 4)
		}
	})
	if !slices.Equal(seen, []int{1, 3, 4}) {
		t.Fatalf("seen %v", seen)
	}
}

func TestMapCompaction(t *testing.T) {
	m := NewMap[int, int]()
	for key := 0; key < 100; key++ {
		m.Set(key, key)
	}
	for key := 0; key < 90; key++ {
		m.Delete(key)
	}
	want := []int{90, 91, 92, 93, 94, 95, 96, 97, 98, 99}
	if !slices.Equal(m.Keys(), want) {
		t.Fatalf("keys %v", m.Keys())
	}
	m.Set(5, 5)
	if value, _ := m.Get(95); value != 95 || m.Keys()[10] != 5 {
		t.Fatal("positions stale after compaction")
	}
}

func TestSet(t *testing.T) {
	set := NewSet("b", "a", "b")
	set.Add("c")
	set.Add("a")
	if !slices.Equal(set.Values(), []string{"b", "a", "c"}) || set.Len() != 3 || !set.Has("c") {
		t.Fatalf("values %v", set.Values())
	}
	set.Delete("b")
	set.Add("b")
	if !slices.Equal(set.Values(), []string{"a", "c", "b"}) || set.Has("zzz") {
		t.Fatalf("values %v", set.Values())
	}
}

func TestCompareStrings(t *testing.T) {
	for row, left := range expected.Strings {
		for column, right := range expected.Strings {
			if got := CompareStrings(left, right); got != expected.CompareMatrix[row][column] {
				t.Errorf("CompareStrings(%q, %q) = %d, want %d", left, right, got, expected.CompareMatrix[row][column])
			}
		}
	}
}

func TestSortStrings(t *testing.T) {
	for _, testCase := range expected.Sorts {
		got := slices.Clone(testCase.Input)
		SortStrings(got)
		if !slices.Equal(got, testCase.Result) {
			t.Errorf("SortStrings(%q) = %q, want %q", testCase.Input, got, testCase.Result)
		}
	}
}

func TestSortStableKeepsEqualItemsInOrder(t *testing.T) {
	type item struct {
		key   int
		order int
	}
	items := []item{{2, 0}, {1, 1}, {2, 2}, {1, 3}, {0, 4}}
	SortStable(items, func(left, right item) int { return left.key - right.key })
	want := []item{{0, 4}, {1, 1}, {1, 3}, {2, 0}, {2, 2}}
	if !slices.Equal(items, want) {
		t.Fatalf("got %v", items)
	}
}

func TestLocaleCompare(t *testing.T) {
	failures := 0
	for row, left := range expected.Strings {
		for column, right := range expected.Strings {
			want := expected.LocaleMatrix[row][column]
			if got := LocaleCompare(left, right); got != want {
				failures++
				if failures <= 40 {
					t.Errorf("LocaleCompare(%q, %q) = %d, want %d", left, right, got, want)
				}
			}
		}
	}
	if failures > 0 {
		t.Errorf("%d of %d pairs differ", failures, len(expected.Strings)*len(expected.Strings))
	}
}

func TestNumberToString(t *testing.T) {
	for _, testCase := range expected.NumberToString {
		if got := NumberToString(floatOf(testCase.Bits)); got != testCase.Result {
			t.Errorf("NumberToString(%s) = %q, want %q", testCase.Bits, got, testCase.Result)
		}
	}
}

func TestToFixed(t *testing.T) {
	for _, testCase := range expected.ToFixed {
		if got := ToFixed(floatOf(testCase.Bits), testCase.Digits); got != testCase.Result {
			t.Errorf("ToFixed(%s, %d) = %q, want %q", NumberToString(floatOf(testCase.Bits)), testCase.Digits, got, testCase.Result)
		}
	}
}

func TestToLocaleString(t *testing.T) {
	for _, testCase := range expected.ToLocale {
		value := floatOf(testCase.Bits)
		got := ToLocaleString(value)
		if testCase.MaximumFractionDigits >= 0 {
			got = ToLocaleStringMax(value, testCase.MaximumFractionDigits)
		}
		if got != testCase.Result {
			t.Errorf("toLocaleString(%s, max %d) = %q, want %q", NumberToString(value), testCase.MaximumFractionDigits, got, testCase.Result)
		}
	}
}

func TestRound(t *testing.T) {
	for _, testCase := range expected.Round {
		got := Round(floatOf(testCase.Bits))
		if math.IsNaN(got) {
			got = math.NaN()
		}
		if gotBits := strconv.FormatUint(math.Float64bits(got), 16); math.IsNaN(got) != math.IsNaN(floatOf(testCase.Result)) ||
			(!math.IsNaN(got) && math.Float64bits(got) != mustBits(testCase.Result)) {
			t.Errorf("Round(%s) bits %s, want %s", NumberToString(floatOf(testCase.Bits)), gotBits, testCase.Result)
		}
	}
}

type orderedMarshaler string

func (m orderedMarshaler) MarshalJSON() ([]byte, error) { return []byte(m), nil }

func TestJSONStringify(t *testing.T) {
	for _, testCase := range expected.JSONStrings {
		if got := JSONStringify(testCase.Value); got != testCase.Result {
			t.Errorf("JSONStringify(%q) = %s, want %s", testCase.Value, got, testCase.Result)
		}
		if got := JSONStringifyIndent(testCase.Value, 2); got != testCase.Indent {
			t.Errorf("JSONStringifyIndent(%q) = %s, want %s", testCase.Value, got, testCase.Indent)
		}
	}
	for _, testCase := range expected.JSONNumbers {
		value := floatOf(testCase.Bits)
		if got := JSONStringify(value); got != testCase.Result {
			t.Errorf("JSONStringify(%s) = %s, want %s", NumberToString(value), got, testCase.Result)
		}
	}
	// Variables, not constants: the compiler would add 0.1 and 0.2 exactly.
	negativeZero, tenth, fifth := math.Copysign(0, -1), 0.1, 0.2
	composites := map[string]any{
		"nested":  []any{1, "two", nil, true, []any{}, []any{[]any{}}, []any{"x", []any{1.5, negativeZero, 1e21}}},
		"empty":   []any{},
		"numbers": []any{0, negativeZero, 1, -1, 1.5, 1e21, 1e-7, 123456789012345680000.0, tenth + fifth, 5e-324, 1 << 53},
		"strings": []string{"a", "b\"c", "\u2028"},
	}
	for name, value := range composites {
		want := expected.JSONComposites[name]
		forms := jsonForms{JSONStringify(value), JSONStringifyIndent(value, 2), JSONStringifyIndent(value, 4), JSONStringifyIndent(value, 0)}
		if forms != want {
			t.Errorf("%s: got %+v, want %+v", name, forms, want)
		}
	}
}

func TestJSONStringifyMarshaler(t *testing.T) {
	for _, testCase := range expected.MarshalerCases {
		if !testCase.OrderPreserved {
			continue
		}
		value := orderedMarshaler(testCase.Source)
		forms := jsonForms{JSONStringify(value), JSONStringifyIndent(value, 2), JSONStringifyIndent(value, 4), JSONStringifyIndent(value, 0)}
		if forms != testCase.jsonForms {
			t.Errorf("%s:\n got %+v\nwant %+v", testCase.Source, forms, testCase.jsonForms)
		}
		nested := []any{value, "x"}
		if got := JSONStringify(nested); got != "["+testCase.Compact+",\"x\"]" {
			t.Errorf("nested marshaler: %s", got)
		}
	}
}

func TestJSONStringifyRejectsMaps(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("map[string]any should panic")
		}
	}()
	JSONStringify(map[string]any{"a": 1})
}

func TestTrim(t *testing.T) {
	for _, testCase := range expected.Trim {
		if got := Trim(testCase.Text); got != testCase.Trim {
			t.Errorf("Trim(%q) = %q, want %q", testCase.Text, got, testCase.Trim)
		}
		if got := TrimStart(testCase.Text); got != testCase.TrimStart {
			t.Errorf("TrimStart(%q) = %q, want %q", testCase.Text, got, testCase.TrimStart)
		}
		if got := TrimEnd(testCase.Text); got != testCase.TrimEnd {
			t.Errorf("TrimEnd(%q) = %q, want %q", testCase.Text, got, testCase.TrimEnd)
		}
	}
}

func TestCasing(t *testing.T) {
	for _, testCase := range expected.Casing {
		if got := ToLowerCase(testCase.Text); got != testCase.Lower {
			t.Errorf("ToLowerCase(%q) = %q, want %q", testCase.Text, got, testCase.Lower)
		}
		if got := ToUpperCase(testCase.Text); got != testCase.Upper {
			t.Errorf("ToUpperCase(%q) = %q, want %q", testCase.Text, got, testCase.Upper)
		}
		if got := Length(testCase.Text); got != testCase.Length {
			t.Errorf("Length(%q) = %d, want %d", testCase.Text, got, testCase.Length)
		}
	}
}

func TestSlicing(t *testing.T) {
	for _, testCase := range expected.Slices {
		if got := Slice(testCase.Text, testCase.Start, testCase.End); got != testCase.Slice {
			t.Errorf("Slice(%q, %d, %d) = %q, want %q", testCase.Text, testCase.Start, testCase.End, got, testCase.Slice)
		}
		if got := Substring(testCase.Text, testCase.Start, testCase.End); got != testCase.Substring {
			t.Errorf("Substring(%q, %d, %d) = %q, want %q", testCase.Text, testCase.Start, testCase.End, got, testCase.Substring)
		}
		if got := SliceFrom(testCase.Text, testCase.Start); got != testCase.From {
			t.Errorf("SliceFrom(%q, %d) = %q, want %q", testCase.Text, testCase.Start, got, testCase.From)
		}
		if got := SubstringFrom(testCase.Text, testCase.Start); got != testCase.SubstringFrom {
			t.Errorf("SubstringFrom(%q, %d) = %q, want %q", testCase.Text, testCase.Start, got, testCase.SubstringFrom)
		}
	}
}

func TestCharAt(t *testing.T) {
	for _, testCase := range expected.CharAt {
		want := testCase.Result
		if !testCase.Valid {
			want = "\uFFFD" // half of a surrogate pair
		}
		if got := CharAt(testCase.Text, testCase.Index); got != want {
			t.Errorf("CharAt(%q, %d) = %q, want %q", testCase.Text, testCase.Index, got, want)
		}
	}
}

func TestIndexOf(t *testing.T) {
	for _, testCase := range expected.Indexes {
		if got := IndexOf(testCase.Text, testCase.Search); got != testCase.IndexOf {
			t.Errorf("IndexOf(%q, %q) = %d, want %d", testCase.Text, testCase.Search, got, testCase.IndexOf)
		}
		if got := LastIndexOf(testCase.Text, testCase.Search); got != testCase.LastIndexOf {
			t.Errorf("LastIndexOf(%q, %q) = %d, want %d", testCase.Text, testCase.Search, got, testCase.LastIndexOf)
		}
	}
}

func TestPadAndRepeat(t *testing.T) {
	for _, testCase := range expected.Pads {
		if got := PadStart(testCase.Text, testCase.Length, testCase.Pad); got != testCase.PadStart {
			t.Errorf("PadStart(%q, %d, %q) = %q, want %q", testCase.Text, testCase.Length, testCase.Pad, got, testCase.PadStart)
		}
		if got := PadEnd(testCase.Text, testCase.Length, testCase.Pad); got != testCase.PadEnd {
			t.Errorf("PadEnd(%q, %d, %q) = %q, want %q", testCase.Text, testCase.Length, testCase.Pad, got, testCase.PadEnd)
		}
	}
	for _, testCase := range expected.Repeats {
		if got := Repeat(testCase.Text, testCase.Count); got != testCase.Result {
			t.Errorf("Repeat(%q, %d) = %q, want %q", testCase.Text, testCase.Count, got, testCase.Result)
		}
	}
}

func TestParseInt(t *testing.T) {
	for _, testCase := range expected.ParseInt {
		if got, ok := ParseInt(testCase.Text, testCase.Radix); !testCase.Result.matches(got, ok) {
			t.Errorf("ParseInt(%q, %d) = %v,%v, want %s", testCase.Text, testCase.Radix, got, ok, testCase.Result)
		}
	}
}

func TestParseFloat(t *testing.T) {
	for _, testCase := range expected.ParseFloat {
		if got, ok := ParseFloat(testCase.Text); !testCase.Result.matches(got, ok) {
			t.Errorf("ParseFloat(%q) = %v,%v, want %s", testCase.Text, got, ok, testCase.Result)
		}
	}
}

func TestToNumber(t *testing.T) {
	for _, testCase := range expected.ToNumber {
		if got, ok := ToNumber(testCase.Text); !testCase.Result.matches(got, ok) {
			t.Errorf("ToNumber(%q) = %v,%v, want %s", testCase.Text, got, ok, testCase.Result)
		}
	}
}

func TestNormalize(t *testing.T) {
	for _, testCase := range expected.Normalize {
		if got := Normalize(testCase.Text, testCase.Form); got != testCase.Result {
			t.Errorf("Normalize(%q, %s) = %q, want %q", testCase.Text, testCase.Form, got, testCase.Result)
		}
	}
}

func TestURIEncoding(t *testing.T) {
	for _, testCase := range expected.Encode {
		if got := EncodeURIComponent(testCase.Text); got != testCase.Component {
			t.Errorf("EncodeURIComponent(%q) = %q, want %q", testCase.Text, got, testCase.Component)
		}
		if got := EncodeURI(testCase.Text); got != testCase.URI {
			t.Errorf("EncodeURI(%q) = %q, want %q", testCase.Text, got, testCase.URI)
		}
	}
	for _, testCase := range expected.Decode {
		got, ok := DecodeURIComponent(testCase.Text)
		if ok != testCase.Component.OK || (ok && got != testCase.Component.Result) {
			t.Errorf("DecodeURIComponent(%q) = %q,%v, want %+v", testCase.Text, got, ok, testCase.Component)
		}
		got, ok = DecodeURI(testCase.Text)
		if ok != testCase.URI.OK || (ok && got != testCase.URI.Result) {
			t.Errorf("DecodeURI(%q) = %q,%v, want %+v", testCase.Text, got, ok, testCase.URI)
		}
	}
}
