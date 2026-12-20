// Port of lib/performance/schema/context.ts.
package schema

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const supportedVersion = 1

var dialects = jskit.NewSet("postgres", "mysql", "mongo")

// The TypeScript keeps the snapshot in a module-level variable that both engines read inside analyzeFile. The Go
// engine keeps it on the scan: parsed once from the request's snapshot, or set by UseSnapshot, and read by
// CurrentSnapshot.
type snapshotHolder struct {
	active atomic.Pointer[model.SchemaSnapshot]
}

var snapshotKey = rule.NewKey[*snapshotHolder]("schema.snapshot")

func snapshotHolderOf(scan *rule.Scan) *snapshotHolder {
	return snapshotKey.InScan(scan, func() *snapshotHolder {
		holder := &snapshotHolder{}
		if len(scan.Snapshot) == 0 || string(scan.Snapshot) == "null" {
			return holder
		}
		// Node validated the snapshot before sending it (loadSnapshot), and the worker's useSnapshot does not check
		// it again; a request whose snapshot does not parse behaves as one without a snapshot.
		if parsed, err := ValidateSnapshot(scan.Snapshot); err == nil {
			holder.active.Store(freshTables(parsed))
		}
		return holder
	})
}

func invalid(detail string) error {
	// The snapshot path may be user-chosen, but its contents are never echoed so stray data cannot
	// leak.
	return errors.New("Invalid schema snapshot: " + detail + ".")
}

// jsonObject is a decoded JSON object with its keys in document order.
type jsonObject struct {
	keys   []string
	values map[string]any
}

func (object *jsonObject) get(key string) (any, bool) {
	value, present := object.values[key]
	return value, present
}

func (object *jsonObject) text(key string) string {
	value, _ := object.values[key].(string)
	return value
}

func (object *jsonObject) flag(key string) bool {
	value, _ := object.values[key].(bool)
	return value
}

func (object *jsonObject) number(key string) (float64, bool) {
	return numberOf(object.values[key])
}

// numberOf reads a decoded JSON number; a number outside the float64 range is Infinity, as in JavaScript.
func numberOf(value any) (float64, bool) {
	number, isNumber := value.(json.Number)
	if !isNumber {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(string(number), 64)
	if err != nil && !math.IsInf(parsed, 0) {
		return 0, false
	}
	return parsed, true
}

// decodeJSON is JSON.parse for the schema snapshot: objects keep their key order.
func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	value, err := decodeValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, trailing := decoder.Token(); trailing == nil {
		return nil, errors.New("unexpected trailing data")
	}
	return value, nil
}

func decodeValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return token, nil
	}
	if delimiter == '[' {
		items := []any{}
		for decoder.More() {
			item, err := decodeValue(decoder)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		return items, nil
	}
	object := &jsonObject{values: map[string]any{}}
	defer func() { object.keys = jsOwnKeyOrder(object.keys) }()
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key := keyToken.(string)
		item, err := decodeValue(decoder)
		if err != nil {
			return nil, err
		}
		if _, known := object.values[key]; !known {
			object.keys = append(object.keys, key)
		}
		object.values[key] = item
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

// jsOwnKeyOrder is the order JavaScript gives an object's own keys: array indices in ascending order, then the other
// keys in insertion order.
func jsOwnKeyOrder(keys []string) []string {
	indices := []string{}
	others := []string{}
	for _, key := range keys {
		if isArrayIndex(key) {
			indices = append(indices, key)
		} else {
			others = append(others, key)
		}
	}
	if len(indices) == 0 {
		return keys
	}
	sort.SliceStable(indices, func(left, right int) bool {
		leftValue, _ := strconv.ParseUint(indices[left], 10, 64)
		rightValue, _ := strconv.ParseUint(indices[right], 10, 64)
		return leftValue < rightValue
	})
	return append(indices, others...)
}

// isArrayIndex says whether key is a canonical array index: "0" or digits without a leading zero, below 2**32 - 1.
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	for index := 0; index < len(key); index++ {
		if key[index] < '0' || key[index] > '9' {
			return false
		}
	}
	value, err := strconv.ParseUint(key, 10, 64)
	return err == nil && value < 1<<32-1
}

// isRecord is isRecord: an object that is neither null nor an array.
func isRecord(value any) (*jsonObject, bool) {
	object, isObject := value.(*jsonObject)
	return object, isObject
}

func isNonNegative(value any) bool {
	number, isNumber := numberOf(value)
	return isNumber && !math.IsInf(number, 0) && !math.IsNaN(number) && number >= 0
}

func validateRoundTrip(roundTrip any, present bool) error {
	if !present {
		return nil
	}
	object, isObject := isRecord(roundTrip)
	if !isObject {
		return invalid("roundTrip.medianMs")
	}
	if !isNonNegative(object.values["medianMs"]) {
		return invalid("roundTrip.medianMs")
	}
	runs, isNumber := object.number("runs")
	if !isNumber || runs != math.Trunc(runs) || math.Abs(runs) > 1<<53-1 || runs < 1 {
		return invalid("roundTrip.runs")
	}
	if kind, _ := object.values["kind"].(string); kind != "measured" {
		return invalid("roundTrip.kind")
	}
	return nil
}

func validateIndex(index any, label string) error {
	object, isObject := isRecord(index)
	if !isObject {
		return invalid(label + " keys")
	}
	keys, isArray := object.values["keys"].([]any)
	if !isArray {
		return invalid(label + " keys")
	}
	for _, key := range keys {
		if _, isKeyObject := isRecord(key); !isKeyObject {
			return invalid(label + " keys")
		}
	}
	return nil
}

func validateTable(name string, table any) error {
	label := "table " + jskit.JSONStringify(name)
	object, isObject := isRecord(table)
	if !isObject {
		return invalid(label)
	}
	if rowEstimate, present := object.get("rowEstimate"); present && !isNonNegative(rowEstimate) {
		return invalid(label + " rowEstimate")
	}
	if indexes, present := object.get("indexes"); present {
		list, isArray := indexes.([]any)
		if !isArray {
			return invalid(label + " indexes")
		}
		for _, index := range list {
			if err := validateIndex(index, label); err != nil {
				return err
			}
		}
	}
	if foreignKeys, present := object.get("foreignKeys"); present {
		if _, isArray := foreignKeys.([]any); !isArray {
			return invalid(label + " foreignKeys")
		}
	}
	return nil
}

// The assertion signature carries the checked shape; the checks cover only what the rules read.
func assertSnapshotShape(snapshot any) (*jsonObject, error) {
	object, isObject := isRecord(snapshot)
	if !isObject {
		return nil, invalid("expected a JSON object")
	}
	if version, isNumber := object.number("version"); !isNumber || version != supportedVersion {
		return nil, errors.New("Unsupported schema snapshot version; this tool reads version " + strconv.Itoa(supportedVersion) + ".")
	}
	if dialect, isString := object.values["dialect"].(string); !isString || !dialects.Has(dialect) {
		return nil, invalid("dialect must be postgres, mysql or mongo")
	}
	if capturedAt, present := object.get("capturedAt"); present {
		if _, isString := capturedAt.(string); !isString {
			return nil, invalid("capturedAt")
		}
	}
	if statsAgeDays, present := object.get("statsAgeDays"); present && !isNonNegative(statsAgeDays) {
		return nil, invalid("statsAgeDays")
	}
	roundTrip, hasRoundTrip := object.get("roundTrip")
	if err := validateRoundTrip(roundTrip, hasRoundTrip); err != nil {
		return nil, err
	}
	tables, isTables := isRecord(object.values["tables"])
	if !isTables {
		return nil, invalid("tables")
	}
	for _, name := range tables.keys {
		if err := validateTable(name, tables.values[name]); err != nil {
			return nil, err
		}
	}
	// The checks above cover what the rules read; the file's remaining fields are informational.
	return object, nil
}

func intOf(value any) *int {
	number, isNumber := numberOf(value)
	if !isNumber || math.IsInf(number, 0) {
		return nil
	}
	whole := int(number)
	return &whole
}

func stringsOf(value any) []string {
	items, _ := value.([]any)
	texts := []string{}
	for _, item := range items {
		if text, isString := item.(string); isString {
			texts = append(texts, text)
		}
	}
	return texts
}

func snapshotIndexKeys(value any) []model.IndexKey {
	items, _ := value.([]any)
	keys := []model.IndexKey{}
	for _, item := range items {
		object, _ := isRecord(item)
		if object == nil {
			continue
		}
		keys = append(keys, model.IndexKey{
			Column:     object.text("column"),
			Expression: object.text("expression"),
			Opclass:    object.text("opclass"),
			Direction:  model.IndexDirection(object.text("direction")),
			Semantics:  object.text("semantics"),
		})
	}
	return keys
}

func snapshotTableOf(object *jsonObject) *model.SnapshotTable {
	table := &model.SnapshotTable{}
	if rowEstimate, present := object.get("rowEstimate"); present {
		table.RowEstimate = intOf(rowEstimate)
	}
	if sizeBytes, present := object.get("sizeBytes"); present {
		table.SizeBytes = intOf(sizeBytes)
	}
	indexes, _ := object.values["indexes"].([]any)
	for _, item := range indexes {
		index, _ := isRecord(item)
		if index == nil {
			continue
		}
		table.Indexes = append(table.Indexes, model.SnapshotIndex{
			Name:      index.text("name"),
			Keys:      snapshotIndexKeys(index.values["keys"]),
			Unique:    index.flag("unique"),
			Primary:   index.flag("primary"),
			Method:    index.text("method"),
			Predicate: index.text("predicate"),
		})
	}
	foreignKeys, _ := object.values["foreignKeys"].([]any)
	for _, item := range foreignKeys {
		foreignKey, _ := isRecord(item)
		if foreignKey == nil {
			continue
		}
		references, _ := isRecord(foreignKey.values["references"])
		entry := model.SnapshotForeignKey{Name: foreignKey.text("name"), Columns: stringsOf(foreignKey.values["columns"])}
		if references != nil {
			entry.References = model.SnapshotForeignKeyReference{Table: references.text("table"), Columns: stringsOf(references.values["columns"])}
		}
		table.ForeignKeys = append(table.ForeignKeys, entry)
	}
	return table
}

// ValidateSnapshot is validateSnapshot over the snapshot's JSON text. The error is the TypeScript's message.
func ValidateSnapshot(data []byte) (*model.SchemaSnapshot, error) {
	document, err := decodeJSON(data)
	if err != nil {
		return nil, invalid("the file is not valid JSON")
	}
	object, err := assertSnapshotShape(document)
	if err != nil {
		return nil, err
	}
	snapshot := &model.SchemaSnapshot{
		Version:       supportedVersion,
		Dialect:       object.text("dialect"),
		ServerVersion: object.text("serverVersion"),
		CapturedAt:    object.text("capturedAt"),
		Tables:        jskit.NewMap[string, *model.SnapshotTable](),
	}
	if roundTrip, present := isRecord(object.values["roundTrip"]); present {
		median, _ := roundTrip.number("medianMs")
		runs, _ := roundTrip.number("runs")
		snapshot.RoundTrip = &model.RoundTrip{MedianMs: median, Runs: int(runs)}
	}
	if statsAgeDays, present := object.number("statsAgeDays"); present {
		snapshot.StatsAgeDays = &statsAgeDays
	}
	tables, _ := isRecord(object.values["tables"])
	for _, name := range tables.keys {
		table, _ := isRecord(tables.values[name])
		snapshot.Tables.Set(name, snapshotTableOf(table))
	}
	return snapshot, nil
}

// LoadSnapshot is loadSnapshot. An unreadable file is an error here where the TypeScript throws what readFileSync
// throws.
func LoadSnapshot(fileSystem vfs.FS, filename string) (*model.SchemaSnapshot, error) {
	raw, readable := system.ReadRawText(fileSystem, filename)
	if !readable {
		return nil, errors.New("Cannot read schema snapshot " + jskit.JSONStringify(filename) + ".")
	}
	return ValidateSnapshot([]byte(strings.TrimPrefix(raw, "\uFEFF")))
}

// UseSnapshot is useSnapshot. The TypeScript also resets its project-root cache; the Go engine keeps none.
func UseSnapshot(scan *rule.Scan, snapshot *model.SchemaSnapshot) {
	if snapshot == nil {
		snapshotHolderOf(scan).active.Store(nil)
		return
	}
	// A fresh table directory per scan keeps both table descriptions and qualified-name lookups
	// isolated when the caller reuses a snapshot and adds or removes tables between scans.
	snapshotHolderOf(scan).active.Store(freshTables(snapshot))
}

func freshTables(snapshot *model.SchemaSnapshot) *model.SchemaSnapshot {
	tables := jskit.NewMap[string, *model.SnapshotTable]()
	for _, key := range snapshot.Tables.Keys() {
		table, _ := snapshot.Tables.Get(key)
		tables.Set(key, table)
	}
	active := *snapshot
	active.Tables = tables
	return &active
}

// CurrentSnapshot is currentSnapshot; nil where TypeScript returns undefined.
func CurrentSnapshot(scan *rule.Scan) *model.SchemaSnapshot {
	return snapshotHolderOf(scan).active.Load()
}

// SchemaInventoryData is the SchemaInventory interface of the TypeScript; the function SchemaInventory takes its
// exported name.
type SchemaInventoryData struct {
	Migrations *jskit.Map[string, *MigrationScan]
	// Schemas holds nil for a root whose schema is undefined.
	Schemas          *jskit.Map[string, *model.PrismaSchema]
	SchemaTexts      *jskit.Map[string, string]
	CompilerOptions  *jskit.Map[string, *core.CompilerOptions]
	ToolingFunctions *jskit.Map[string, *jskit.Set[string]]
}

func newSchemaInventoryData() *SchemaInventoryData {
	return &SchemaInventoryData{
		Migrations:       jskit.NewMap[string, *MigrationScan](),
		Schemas:          jskit.NewMap[string, *model.PrismaSchema](),
		SchemaTexts:      jskit.NewMap[string, string](),
		CompilerOptions:  jskit.NewMap[string, *core.CompilerOptions](),
		ToolingFunctions: jskit.NewMap[string, *jskit.Set[string]](),
	}
}

// inventoryHolder is the module-level `inventory` variable. One goroutine analyses a program, so the inventory lives
// on the program and needs no lock.
type inventoryHolder struct {
	inventory *SchemaInventoryData
}

var inventoryKey = rule.NewKey[*inventoryHolder]("schema.inventory")

// SchemaInventory is schemaInventory: nil for a standalone file (nil program). The TypeScript scan wraps each program
// job in withSourceScanInventories, so the inventory lives as long as the job; here the program owns it and creates it
// on first use, which makes the WithSchemaInventory wrap unnecessary for the engine.
func SchemaInventory(program *rule.Program) *SchemaInventoryData {
	if program == nil {
		return nil
	}
	holder := inventoryKey.InProgram(program, func() *inventoryHolder { return &inventoryHolder{} })
	if holder.inventory == nil {
		holder.inventory = newSchemaInventoryData()
	}
	return holder.inventory
}

// WithSchemaInventory is withSchemaInventory: share filesystem reads within one synchronous scan. Each watch refresh
// starts over, including when a previously missing file appears or a config's inherited options change.
func WithSchemaInventory[Result any](program *rule.Program, scan func() Result) Result {
	if program == nil {
		return scan()
	}
	holder := inventoryKey.InProgram(program, func() *inventoryHolder { return &inventoryHolder{} })
	if holder.inventory != nil {
		return scan()
	}
	holder.inventory = newSchemaInventoryData()
	defer func() { holder.inventory = nil }()
	return scan()
}

// The TypeScript shares the answers of findProjectRoot for the length of one scan in a map that WithSchemaInventory
// and useSnapshot reset. The answers are a pure function of the file system, so the Go port recomputes them.

func realHomeDirectory(fileSystem vfs.FS) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return sharedcore.RealDirectory(fileSystem, home)
}

// pathExists is fs.existsSync: a file or a directory.
func pathExists(fileSystem vfs.FS, target string) bool {
	return fileSystem.FileExists(target) || fileSystem.DirectoryExists(target)
}

// dirname is path.dirname, with forward slashes in the result.
func dirname(target string) string {
	parent := tspath.GetDirectoryPath(target)
	if parent == "" {
		return "."
	}
	return parent
}

// joinPath is path.join, with forward slashes in the result.
func joinPath(parts ...string) string {
	joined := ""
	for _, part := range parts {
		joined = tspath.CombinePaths(joined, part)
	}
	return tspath.NormalizePath(joined)
}

func isGitWorkTreeRoot(fileSystem vfs.FS, directory string) bool {
	return pathExists(fileSystem, joinPath(directory, ".git"))
}

func nearestProjectRoot(fileSystem vfs.FS, directory string) (string, bool) {
	var realHome *string
	for candidate := directory; ; candidate = dirname(candidate) {
		realCandidate := sharedcore.RealDirectory(fileSystem, candidate)
		if realHome == nil {
			home := realHomeDirectory(fileSystem)
			realHome = &home
		}
		// A package.json in the home folder (left by a stray `npm install` there) is not a project: taking
		// it would make every project on the disk without its own package.json part of one scan.
		if realCandidate == *realHome {
			return "", false
		}
		if pathExists(fileSystem, joinPath(candidate, "package.json")) {
			return candidate, true
		}
		// The repository is the project's outer boundary: a package.json above it belongs to other code.
		if isGitWorkTreeRoot(fileSystem, candidate) {
			return candidate, true
		}
		// A package.json above the temp folder must not make every sibling temp project part of this one. The
		// comparison uses real paths, because Windows can report the temp folder by its 8.3 short name
		// (C:\Users\ABCDEF~1\...).
		if sharedcore.IsTempRoot(fileSystem, candidate) || dirname(candidate) == candidate {
			return "", false
		}
	}
}

// FindProjectRoot is findProjectRoot: the nearest package.json inside the Git repository marks the project whose
// schema files and drivers belong to the scanned code.
func FindProjectRoot(fileSystem vfs.FS, start string) string {
	directory := tspath.ResolvePath(system.CurrentDirectory(fileSystem), start)
	if fileSystem.FileExists(directory) {
		directory = dirname(directory)
	}
	if root, found := nearestProjectRoot(fileSystem, directory); found {
		return root
	}
	return directory
}
