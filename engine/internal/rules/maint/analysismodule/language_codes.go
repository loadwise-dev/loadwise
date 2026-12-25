package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// languageCodes are the two-letter codes of ISO 639-1, `iw`, `in` and `sh` that older software still writes, and the
// three-letter codes of languages without a shorter one that programs are often translated to.
var languageCodes = wordSet(`
	aa ab ae af ak am an ar as av ay az ba be bg bh bi bm bn bo br bs ca ce ch co cr cs cu cv cy da de dv dz ee el en eo es
	et eu fa ff fi fj fo fr fy ga gd gl gn gu gv ha he hi ho hr ht hu hy hz ia id ie ig ii ik io is it iu ja jv ka kg ki kj
	kk kl km kn ko kr ks ku kv kw ky la lb lg li ln lo lt lu lv mg mh mi mk ml mn mr ms mt my na nb nd ne ng nl nn no nr nv
	ny oc oj om or os pa pi pl ps pt qu rm rn ro ru rw sa sc sd se sg si sk sl sm sn so sq sr ss st su sv sw ta te tg th ti
	tk tl tn to tr ts tt tw ty ug uk ur uz ve vi vo wa wo xh yi yo za zh zu
	iw in sh
	ace ast bal ban bem ber bho bjn bug ceb chr ckb crh csb dsb fil frp fur gom gsw haw hil hmn hne hsb ilo kab kmr kok lij
	lmo ltg mai mni mos mfe mwl nap nds nso pam pap pcm sah sat scn sco shi szl tet tok tzm vec war yue zgh`)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for word := range strings.FieldsSeq(words) {
		set[word] = true
	}
	return set
}

// namesLanguage is whether a file whose name has the form of a locale starts with a real language code, unlike cpu.js.
func namesLanguage(file string) bool {
	name := nodepath.Posix.Basename(file)
	if end := strings.IndexAny(name, "_-@."); end >= 0 {
		name = name[:end]
	}
	return languageCodes[name]
}
