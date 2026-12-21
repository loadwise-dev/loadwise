package finish

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// FromRule is the finding the JavaScript finisher would receive from the engine: the engine finding's keys in order,
// its own undefined keys kept in place, as the Node bridge restores them.
func FromRule(finding *rule.Finding) (*jsv.Object, error) {
	text, err := finding.MarshalJSON()
	if err != nil {
		return nil, err
	}
	value, err := jsv.Parse(string(text))
	if err != nil {
		return nil, err
	}
	object := value.(*jsv.Object)
	for _, key := range object.Keys() {
		if marker, ok := object.Get(key).(*jsv.Object); ok && isUndefinedMarker(marker) {
			object.Set(key, jsv.Undefined)
		}
	}
	if finding.Plans != nil {
		planText, err := finding.Plans.MarshalJSON()
		if err != nil {
			return nil, err
		}
		planValue, err := jsv.Parse(string(planText))
		if err != nil {
			return nil, err
		}
		if plansObj, ok := planValue.(*jsv.Object); ok {
			for _, key := range plansObj.Keys() {
				object.SetSymbol(key, plansObj.Get(key))
			}
		}
	}
	return object, nil
}

func isUndefinedMarker(object *jsv.Object) bool {
	keys := object.Keys()
	return len(keys) == 1 && keys[0] == "$undefined" && object.Get("$undefined") == true
}
