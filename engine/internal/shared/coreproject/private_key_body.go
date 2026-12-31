// Decides whether a private key block holds a complete key, so that only a usable key is confirmed. Documentation,
// form placeholders and truncated excerpts keep the header and some base64 but not a whole key structure, and a
// public key or unrelated data under a private key header holds no private key material.
// The body length is capped (keys are a few kilobytes) so a header without an end line costs bounded work.
package coreproject

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// blockPattern of the TypeScript is the sticky pattern
//
//	/-----BEGIN ((?:[A-Z0-9]+ )*)PRIVATE KEY( BLOCK)?-----([\s\S]{0,20000}?)-----END \1PRIVATE KEY\2-----/y
//
// matchPrivateKeyBlockAt reads it by hand: the label words, "PRIVATE KEY" and the optional " BLOCK" can be split in
// one way only, and the lazy body ends at the first end line, which must lie within the body limit.
const (
	blockBegin     = "-----BEGIN "
	blockDashes    = "-----"
	blockBodyLimit = 20000
	// maxBytesPerUnit is the most UTF-8 bytes one UTF-16 unit of the body limit can take.
	maxBytesPerUnit = 3
)

// Text read from a source file can keep its string escapes and concatenations.
var escapedLineBreak = jsre.MustCompile(`\\[rn]`, "g")
var stringJoin = jsre.MustCompile("[\"'`]\\s*\\+\\s*[\"'`]", "g")
var base64Body = jsre.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`, "")
var armoredChecksum = jsre.MustCompile(`\n=[A-Za-z0-9+/]{4}\s*$`, "")
var legacyEncryptedHeader = jsre.MustCompile(`Proc-Type:\s*4,ENCRYPTED`, "")

const (
	openSshMagic       = "openssh-key-v1\x00"
	openSshUnencrypted = "none"
	derSequenceTag     = 0x30
	derOctetStringTag  = 0x04
	cipherBlockBytes   = 8
	// chacha20-poly1305 and AES-GCM append a 16-byte authentication tag after the encrypted private section.
	authenticationTagBytes = 16
)

// OpenPGP packet tags of a secret key and a secret subkey (RFC 9580, section 5).
var secretKeyPacketTags = []int{5, 7}

// Words of a binding name that mark its value as a stand-in rather than a key in use.
var placeholderNameWords = []string{
	"placeholder",
	"holder",
	"example",
	"examples",
	"sample",
	"samples",
	"dummy",
	"fake",
}

// The last `name:` or `name =` before a key block is the binding the block is stored under.
var bindingNameRun = jsre.MustCompile(`[\w$-]+`, "g")

func decodeBody(rawBody string) ([]byte, bool) {
	body := strings.Map(func(character rune) rune {
		if jskit.IsWhitespace(character) {
			return -1
		}
		return character
	}, rawBody)
	if body == "" || len(body)%4 != 0 || !base64Body.Test(body) {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, false
	}
	return decoded, true
}

type derElement struct {
	tag          int
	contentStart int
	end          int
}

func readDerElement(bytes []byte, offset int) (derElement, bool) {
	if offset+2 > len(bytes) {
		return derElement{}, false
	}
	first := int(bytes[offset+1])
	if first < 0x80 {
		return derElement{tag: int(bytes[offset]), contentStart: offset + 2, end: offset + 2 + first}, true
	}
	lengthBytes := first & 0x7f
	if lengthBytes == 0 || lengthBytes > 4 || offset+2+lengthBytes > len(bytes) {
		return derElement{}, false
	}
	contentStart := offset + 2 + lengthBytes
	return derElement{
		tag:          int(bytes[offset]),
		contentStart: contentStart,
		end:          contentStart + readUIntBigEndian(bytes, offset+2, lengthBytes),
	}, true
}

// readUIntBigEndian is bytes.readUIntBE(offset, length) for up to four bytes.
func readUIntBigEndian(bytes []byte, offset int, length int) int {
	value := 0
	for index := 0; index < length; index++ {
		value = value<<8 | int(bytes[offset+index])
	}
	return value
}

// An encrypted PKCS#8 key cannot be opened without its passphrase, so its EncryptedPrivateKeyInfo structure is
// checked instead: one SEQUENCE of an algorithm SEQUENCE and a non-empty OCTET STRING of cipher text.
func isEncryptedPrivateKeyInfo(bytes []byte) bool {
	outer, ok := readDerElement(bytes, 0)
	if !ok || outer.tag != derSequenceTag || outer.end != len(bytes) {
		return false
	}
	algorithm, ok := readDerElement(bytes, outer.contentStart)
	if !ok || algorithm.tag != derSequenceTag || algorithm.end > outer.end {
		return false
	}
	cipherText, ok := readDerElement(bytes, algorithm.end)
	return ok && cipherText.tag == derOctetStringTag && cipherText.end == outer.end && cipherText.end > cipherText.contentStart
}

var (
	oidRsaEncryption = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidRsaPss        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 10}
	oidEcPublicKey   = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
	oidDsa           = asn1.ObjectIdentifier{1, 2, 840, 10040, 4, 1}
	oidEd448         = asn1.ObjectIdentifier{1, 3, 101, 113}
	oidX448          = asn1.ObjectIdentifier{1, 3, 101, 111}
)

// Ed448 and X448 keys are 57 and 56 bytes.
const (
	ed448KeyBytes = 57
	x448KeyBytes  = 56
)

// rsaKeyStructure reads RSAPrivateKey the way OpenSSL does, as nine integers without checking that they fit together
// (the prime infos of a multi-prime key are left unread).
func rsaKeyStructure(bytes []byte) bool {
	var key struct {
		Version         int
		Modulus         *big.Int
		PublicExponent  *big.Int
		PrivateExponent *big.Int
		Prime1          *big.Int
		Prime2          *big.Int
		Exponent1       *big.Int
		Exponent2       *big.Int
		Coefficient     *big.Int
	}
	rest, err := asn1.Unmarshal(bytes, &key)
	return err == nil && len(rest) == 0 && (key.Version == 0 || key.Version == 1)
}

// ecKeyStructure reads ECPrivateKey: a curve OID is needed in the key itself or in the PKCS#8 algorithm.
func ecKeyStructure(bytes []byte, curveGiven bool) bool {
	var key struct {
		Version       int
		PrivateKey    []byte
		NamedCurveOID asn1.ObjectIdentifier `asn1:"optional,explicit,tag:0"`
		PublicKey     asn1.BitString        `asn1:"optional,explicit,tag:1"`
	}
	rest, err := asn1.Unmarshal(bytes, &key)
	return err == nil && len(rest) == 0 && key.Version == 1 && len(key.PrivateKey) > 0 && (curveGiven || len(key.NamedCurveOID) > 0)
}

// dsaKeyStructure reads DSAPrivateKey: a version and the five parameters and key values.
func dsaKeyStructure(bytes []byte) bool {
	var key struct {
		Version int
		P       *big.Int
		Q       *big.Int
		G       *big.Int
		Y       *big.Int
		X       *big.Int
	}
	rest, err := asn1.Unmarshal(bytes, &key)
	return err == nil && len(rest) == 0 && key.Version == 0
}

// pkcs8KeyStructure covers what the Go parser lacks and OpenSSL opens: other curves, Ed448, X448 and DSA.
func pkcs8KeyStructure(bytes []byte) bool {
	var info struct {
		Version    int
		Algorithm  pkix.AlgorithmIdentifier
		PrivateKey []byte
		Attributes asn1.RawValue  `asn1:"optional,tag:0"`
		PublicKey  asn1.BitString `asn1:"optional,tag:1"`
	}
	rest, err := asn1.Unmarshal(bytes, &info)
	if err != nil || len(rest) != 0 || (info.Version != 0 && info.Version != 1) || len(info.PrivateKey) == 0 {
		return false
	}
	algorithm := info.Algorithm.Algorithm
	switch {
	case algorithm.Equal(oidRsaEncryption), algorithm.Equal(oidRsaPss):
		return rsaKeyStructure(info.PrivateKey)
	case algorithm.Equal(oidEcPublicKey):
		return ecKeyStructure(info.PrivateKey, len(info.Algorithm.Parameters.FullBytes) > 0)
	case algorithm.Equal(oidDsa):
		var value *big.Int
		remaining, err := asn1.Unmarshal(info.PrivateKey, &value)
		return err == nil && len(remaining) == 0
	case algorithm.Equal(oidEd448), algorithm.Equal(oidX448):
		var seed []byte
		remaining, err := asn1.Unmarshal(info.PrivateKey, &seed)
		wanted := ed448KeyBytes
		if algorithm.Equal(oidX448) {
			wanted = x448KeyBytes
		}
		return err == nil && len(remaining) == 0 && len(seed) == wanted
	}
	return false
}

// PKCS#1, PKCS#8, SEC1 and DSA keys are opened with a key parser, which rejects a public key, a truncated body or
// unrelated DER under a private key header. Go's parsers are tried first; the structure readers then accept what
// OpenSSL (the Node parser) opens and Go does not, such as other curves or numbers that do not fit together.
func holdsPrivateKey(label string, bytes []byte) bool {
	switch label {
	case "":
		if _, err := x509.ParsePKCS8PrivateKey(bytes); err == nil {
			return true
		}
		return pkcs8KeyStructure(bytes)
	case "RSA ":
		if _, err := x509.ParsePKCS1PrivateKey(bytes); err == nil {
			return true
		}
		return rsaKeyStructure(bytes)
	case "EC ":
		if _, err := x509.ParseECPrivateKey(bytes); err == nil {
			return true
		}
		return ecKeyStructure(bytes, false)
	case "DSA ":
		return dsaKeyStructure(bytes)
	}
	return false
}

// openssh-key-v1: magic, cipher, kdf, kdf options, key count, the public keys, then the private section, which ends
// the buffer (an authenticated cipher appends its tag after it). At least one key and a private section are needed;
// an unencrypted section opens with two equal check integers.
func isCompleteOpenSsh(bytes []byte) bool {
	if len(bytes) < len(openSshMagic) || string(bytes[:len(openSshMagic)]) != openSshMagic {
		return false
	}
	offset := len(openSshMagic)
	readString := func() ([]byte, bool) {
		if offset+4 > len(bytes) {
			return nil, false
		}
		start := offset + 4
		end := start + readUIntBigEndian(bytes, offset, 4)
		if end > len(bytes) {
			return nil, false
		}
		offset = end
		return bytes[start:end], true
	}
	cipherBytes, ok := readString()
	if !ok {
		return false
	}
	// latin1 maps each byte to one character, so the byte string compares like the TypeScript string.
	cipher := string(cipherBytes)
	if _, ok := readString(); !ok {
		return false
	}
	if _, ok := readString(); !ok {
		return false
	}
	if offset+4 > len(bytes) {
		return false
	}
	keyCount := readUIntBigEndian(bytes, offset, 4)
	offset += 4
	if keyCount == 0 {
		return false
	}
	for key := 0; key < keyCount; key++ {
		publicKey, ok := readString()
		if !ok || len(publicKey) == 0 {
			return false
		}
	}
	privateSection, ok := readString()
	if !ok || len(privateSection) == 0 || len(privateSection)%cipherBlockBytes != 0 {
		return false
	}
	if cipher != openSshUnencrypted {
		remaining := len(bytes) - offset
		return remaining == 0 || remaining == authenticationTagBytes
	}
	return offset == len(bytes) && readUIntBigEndian(privateSection, 0, 4) == readUIntBigEndian(privateSection, 4, 4)
}

// packetLength is the PacketLength interface of the TypeScript; the length is NaN there when a header byte is
// missing, which the caller rejects like a missing header.
type packetLength struct {
	length int
	offset int
}

// A new-format header gives one, two or five length octets; partial lengths (224-254) never close a key packet.
func newFormatLength(bytes []byte, offset int) (packetLength, bool) {
	if offset >= len(bytes) {
		return packetLength{}, false
	}
	first := int(bytes[offset])
	if first < 192 {
		return packetLength{length: first, offset: offset + 1}, true
	}
	if first < 224 {
		if offset+1 >= len(bytes) {
			return packetLength{}, false
		}
		return packetLength{length: (first-192)*256 + int(bytes[offset+1]) + 192, offset: offset + 2}, true
	}
	if first != 255 || offset+5 > len(bytes) {
		return packetLength{}, false
	}
	return packetLength{length: readUIntBigEndian(bytes, offset+1, 4), offset: offset + 5}, true
}

// An old-format header carries the size of its length field in the tag's two low bits.
func oldFormatLength(bytes []byte, tag int, offset int) (packetLength, bool) {
	lengthBytesBySize := []int{1, 2, 4}
	if tag&0x03 >= len(lengthBytesBySize) {
		return packetLength{}, false
	}
	lengthBytes := lengthBytesBySize[tag&0x03]
	if offset+lengthBytes > len(bytes) {
		return packetLength{}, false
	}
	return packetLength{length: readUIntBigEndian(bytes, offset, lengthBytes), offset: offset + lengthBytes}, true
}

// An OpenPGP block is a run of packets; each header gives its body length, and the last one ends the data. Only a
// secret key or secret subkey packet holds private key material.
func isCompleteOpenPgp(bytes []byte) bool {
	offset := 0
	hasSecretKey := false
	for offset < len(bytes) {
		tag := int(bytes[offset])
		if tag&0x80 == 0 {
			return false
		}
		newFormat := tag&0x40 != 0
		var header packetLength
		var ok bool
		if newFormat {
			header, ok = newFormatLength(bytes, offset+1)
		} else {
			header, ok = oldFormatLength(bytes, tag, offset+1)
		}
		if !ok {
			return false
		}
		packetTag := (tag >> 2) & 0x0f
		if newFormat {
			packetTag = tag & 0x3f
		}
		if slices.Contains(secretKeyPacketTags, packetTag) && header.length > 0 {
			hasSecretKey = true
		}
		offset = header.offset + header.length
	}
	return offset == len(bytes) && hasSecretKey
}

// stripArmorHeaders is rawBody.replaceAll(/^[A-Za-z-]+: .*$/gm, ”). A line ends at any JavaScript line terminator,
// which the multiline anchors of the jsre engine do not model for "\r".
func stripArmorHeaders(body string) string {
	var stripped strings.Builder
	lineStart := 0
	flushLine := func(lineEnd int) {
		line := body[lineStart:lineEnd]
		nameEnd := 0
		for nameEnd < len(line) && (line[nameEnd] == '-' || (line[nameEnd]|0x20 >= 'a' && line[nameEnd]|0x20 <= 'z')) {
			nameEnd++
		}
		if nameEnd == 0 || !strings.HasPrefix(line[nameEnd:], ": ") {
			stripped.WriteString(line)
		}
	}
	for position, character := range body {
		if character != '\n' && character != '\r' && character != '\u2028' && character != '\u2029' {
			continue
		}
		flushLine(position)
		size := utf8.RuneLen(character)
		stripped.WriteString(body[position : position+size])
		lineStart = position + size
	}
	flushLine(len(body))
	return stripped.String()
}

func isCompleteBlock(label string, armored bool, rawBody string) bool {
	body := stringJoin.Replace(escapedLineBreak.Replace(rawBody, func(*jsre.Match) string { return "\n" }), func(*jsre.Match) string { return "" })
	// An OpenPGP block ends with a "=XXXX" checksum line after its body.
	withoutChecksum := body
	if armored {
		withoutChecksum = armoredChecksum.Replace(body, func(*jsre.Match) string { return "" })
	}
	// Legacy encrypted PEM (Proc-Type headers) holds cipher text, which has no inner structure to check.
	legacyEncrypted := legacyEncryptedHeader.Test(body)
	bytes, ok := decodeBody(stripArmorHeaders(withoutChecksum))
	if !ok {
		return false
	}
	if armored {
		return isCompleteOpenPgp(bytes)
	}
	if label == "OPENSSH " {
		return isCompleteOpenSsh(bytes)
	}
	if legacyEncrypted {
		return len(bytes) > 0 && len(bytes)%cipherBlockBytes == 0
	}
	if label == "ENCRYPTED " {
		return isEncryptedPrivateKeyInfo(bytes)
	}
	return holdsPrivateKey(label, bytes)
}

// isCompletePrivateKeyAtByte is isCompletePrivateKeyAt for a byte offset.
func isCompletePrivateKeyAtByte(text string, index int) bool {
	if !strings.HasPrefix(text[index:], blockBegin) {
		return false
	}
	headerStart := index + len(blockBegin)
	headerEnd := headerStart
	for headerEnd < len(text) && (text[headerEnd] == ' ' || (text[headerEnd] >= 'A' && text[headerEnd] <= 'Z') || (text[headerEnd] >= '0' && text[headerEnd] <= '9')) {
		headerEnd++
	}
	if !strings.HasPrefix(text[headerEnd:], blockDashes) {
		return false
	}
	header := text[headerStart:headerEnd]
	armored := false
	label := ""
	if strings.HasSuffix(header, "PRIVATE KEY BLOCK") {
		armored = true
		label = strings.TrimSuffix(header, "PRIVATE KEY BLOCK")
	} else if strings.HasSuffix(header, "PRIVATE KEY") {
		label = strings.TrimSuffix(header, "PRIVATE KEY")
	} else {
		return false
	}
	// The label is a run of words that each end in a space.
	if label != "" && (label[0] == ' ' || !strings.HasSuffix(label, " ") || strings.Contains(label, "  ")) {
		return false
	}
	bodyStart := headerEnd + len(blockDashes)
	endLine := "-----END " + label + "PRIVATE KEY"
	if armored {
		endLine += " BLOCK"
	}
	endLine += blockDashes
	// Looking for the end line through the whole text takes quadratic time in a file full of begin lines.
	reach := min(len(text), bodyStart+blockBodyLimit*maxBytesPerUnit+len(endLine))
	bodyLength := strings.Index(text[bodyStart:reach], endLine)
	if bodyLength < 0 {
		return false
	}
	rawBody := text[bodyStart : bodyStart+bodyLength]
	if tsx.UTF16Len(rawBody) > blockBodyLimit {
		return false
	}
	return isCompleteBlock(label, armored, rawBody)
}

// IsCompletePrivateKeyAt is isCompletePrivateKeyAt: true when the private key block that starts at `index` (a
// UTF-16 offset) decodes to a complete key structure.
func IsCompletePrivateKeyAt(text string, index int) bool {
	return isCompletePrivateKeyAtByte(text, tsx.ByteOffset(text, index))
}

// HasCompletePrivateKey is hasCompletePrivateKey: true when `text` holds a private key block whose body decodes to
// a complete key structure.
func HasCompletePrivateKey(text string) bool {
	for index := strings.Index(text, blockBegin); index != -1; {
		if isCompletePrivateKeyAtByte(text, index) {
			return true
		}
		next := strings.Index(text[index+1:], blockBegin)
		if next == -1 {
			return false
		}
		index += 1 + next
	}
	return false
}

var camelBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")
var acronymBoundary = jsre.MustCompile(`(?<=[A-Z])([A-Z][a-z])`, "g")
var nonNameCharacters = jsre.MustCompile(`[^a-z0-9]+`, "")

// `keyPlaceholder`, `KEY_PLACEHOLDER` and `key-placeholder` give the same words; `stakeholder` stays one word.
func nameWords(name string) []string {
	spaced := camelBoundary.Replace(name, func(match *jsre.Match) string { return match.Groups[1] + " " + match.Groups[2] })
	spaced = acronymBoundary.Replace(spaced, func(match *jsre.Match) string { return " " + match.Groups[1] })
	return nonNameCharacters.Split(jskit.ToLowerCase(spaced))
}

// IsPlaceholderBindingName is isPlaceholderBindingName: true when a binding or key name has a word that marks its
// value as a placeholder or sample.
func IsPlaceholderBindingName(name string) bool {
	return slices.ContainsFunc(nameWords(name), func(word string) bool {
		return slices.Contains(placeholderNameWords, word)
	})
}

// isBindingSeparatorAt is the sticky /["'`]?\s*[:=]/y test at a byte offset.
func isBindingSeparatorAt(text string, offset int) bool {
	if offset < len(text) && (text[offset] == '"' || text[offset] == '\'' || text[offset] == '`') {
		offset++
	}
	for offset < len(text) {
		character, size := utf8.DecodeRuneInString(text[offset:])
		if !jskit.IsWhitespace(character) {
			break
		}
		offset += size
	}
	return offset < len(text) && (text[offset] == ':' || text[offset] == '=')
}

// BindingNameBefore is bindingNameBefore: the name a key block is bound to, from the text before it on its line
// (`privateKey: "`), nil when there is none.
func BindingNameBefore(linePrefix string) *string {
	var name *string
	for _, run := range bindingNameRun.All(linePrefix) {
		if !isBindingSeparatorAt(linePrefix, run.End()) {
			continue
		}
		// run[0].search(/[A-Za-z_$]/) is the first character a name can start with.
		start := strings.IndexFunc(run.Groups[0], func(character rune) bool {
			return character == '_' || character == '$' || (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z')
		})
		if start >= 0 {
			text := run.Groups[0][start:]
			name = &text
		}
	}
	return name
}
