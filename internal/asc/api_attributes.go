package asc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
)

// apiAttributes remembers the attributes object Apple returned so read output
// keeps null, false, empty, and unmodeled values that omitempty struct fields
// would drop. Values built in code have no snapshot and encode as before.
type apiAttributes struct {
	raw      []byte
	baseline []byte
	meta     *apiModelMeta
}

type apiModelMetaKey struct {
	typ   reflect.Type
	extra string
}

type apiModelMeta struct {
	exact  map[string]struct{}
	folded map[string]struct{}
	names  []string
}

var (
	apiModelMetaCache       sync.Map
	secretAttributeMarkers  = []string{"password", "secret", "privatekey", "apikey", "accesstoken", "refreshtoken", "authtoken"}
	redactedAttributeRawMsg = json.RawMessage(`"` + RedactedValuePlaceholder + `"`)
)

func modelMetaFor(modeled reflect.Type, extraNames ...string) *apiModelMeta {
	key := apiModelMetaKey{typ: modeled}
	if len(extraNames) == 1 {
		key.extra = extraNames[0]
	} else if len(extraNames) > 1 {
		key.extra = strings.Join(extraNames, "\x00")
	}
	if cached, ok := apiModelMetaCache.Load(key); ok {
		return cached.(*apiModelMeta)
	}
	exact := make(map[string]struct{}, modeled.NumField()+len(extraNames))
	folded := make(map[string]struct{}, modeled.NumField()+len(extraNames))
	names := make([]string, 0, modeled.NumField()+len(extraNames))
	for _, name := range extraNames {
		exact[name] = struct{}{}
		folded[strings.ToLower(name)] = struct{}{}
		names = append(names, name)
	}
	for i := range modeled.NumField() {
		field := modeled.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		exact[name] = struct{}{}
		folded[strings.ToLower(name)] = struct{}{}
		names = append(names, name)
	}
	meta := &apiModelMeta{exact: exact, folded: folded, names: names}
	actual, _ := apiModelMetaCache.LoadOrStore(key, meta)
	return actual.(*apiModelMeta)
}

func (m *apiModelMeta) matchesFoldedASCII(key []byte) bool {
	var stack [64]byte
	buf := stack[:0]
	if len(key) > len(stack) {
		buf = make([]byte, 0, len(key))
	}
	for _, b := range key {
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf = append(buf, b)
	}
	_, ok := m.folded[string(buf)]
	return ok
}

func (m *apiModelMeta) isFoldedMatch(key string) bool {
	for i := range len(key) {
		if key[i] >= 0x80 {
			for _, name := range m.names {
				if strings.EqualFold(key, name) {
					return true
				}
			}
			return false
		}
	}
	_, ok := m.folded[strings.ToLower(key)]
	return ok
}

// unmarshalAPIAttributes decodes data into dst, a method-free alias of an
// attributes type, and snapshots Apple's original object into api. Neither is
// changed when decoding fails.
func unmarshalAPIAttributes[T any](data []byte, dst *T, api *apiAttributes) error {
	var decoded T
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	baseline, err := json.Marshal(decoded)
	if err != nil {
		return err
	}
	captured, err := captureAPIAttributes(data, baseline, reflect.TypeOf(decoded))
	if err != nil {
		return err
	}
	*dst = decoded
	*api = captured
	return nil
}

// captureAPIAttributes snapshots Apple's object next to baseline, the
// encoding of what the modeled struct decoded from it. Keys that encoding/json
// matched to a modeled field under different casing are dropped, so a value
// such as a redacted secret cannot reappear under another spelling.
func captureAPIAttributes(data, baseline []byte, modeled reflect.Type, extraNames ...string) (apiAttributes, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return apiAttributes{}, nil
	}
	if trimmed[0] != '{' {
		var original map[string]json.RawMessage
		return apiAttributes{}, json.Unmarshal(data, &original)
	}
	return apiAttributes{
		raw:      bytes.Clone(trimmed),
		baseline: baseline,
		meta:     modelMetaFor(modeled, extraNames...),
	}, nil
}

// isSecretAttributeName reports unmodeled attribute names that may carry a
// credential. Replaying Apple's object must not print one that no modeled
// redaction knows about.
func isSecretAttributeName(name string) bool {
	lower := strings.ToLower(name)
	for _, marker := range secretAttributeMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isSecretAttributeNameASCII(key []byte) bool {
	var stack [64]byte
	buf := stack[:0]
	if len(key) > len(stack) {
		buf = make([]byte, 0, len(key))
	}
	for _, b := range key {
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf = append(buf, b)
	}
	for _, marker := range secretAttributeMarkers {
		if bytes.Contains(buf, []byte(marker)) {
			return true
		}
	}
	return false
}

func rawObjectNeedsRewrite(raw []byte, meta *apiModelMeta) bool {
	if meta == nil {
		return true
	}
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return true
	}
	i = skipJSONSpace(raw, i+1)
	if i < len(raw) && raw[i] == '}' {
		return skipJSONSpace(raw, i+1) != len(raw)
	}
	for {
		if i >= len(raw) || raw[i] != '"' {
			return true
		}
		i++
		keyStart := i
		for i < len(raw) && raw[i] != '"' {
			if raw[i] == '\\' || raw[i] >= 0x80 {
				return true
			}
			i++
		}
		if i >= len(raw) {
			return true
		}
		key := raw[keyStart:i]
		if _, isExact := meta.exact[string(key)]; !isExact {
			if meta.matchesFoldedASCII(key) || isSecretAttributeNameASCII(key) {
				return true
			}
		}
		i = skipJSONSpace(raw, i+1)
		if i >= len(raw) || raw[i] != ':' {
			return true
		}
		i = skipJSONSpace(raw, i+1)
		next, ok := skipJSONValue(raw, i)
		if !ok {
			return true
		}
		i = skipJSONSpace(raw, next)
		if i >= len(raw) {
			return true
		}
		if raw[i] == ',' {
			i = skipJSONSpace(raw, i+1)
			continue
		}
		if raw[i] == '}' {
			return skipJSONSpace(raw, i+1) != len(raw)
		}
		return true
	}
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func skipJSONString(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return 0, false
	}
	i++
	for i < len(b) {
		switch b[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1, true
		default:
			i++
		}
	}
	return 0, false
}

func skipJSONValue(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		return skipJSONString(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				next, ok := skipJSONString(b, i)
				if !ok {
					return 0, false
				}
				i = next
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
				if depth == 0 {
					return i, true
				}
			default:
				i++
			}
		}
		return 0, false
	default:
		for i < len(b) {
			switch b[i] {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				return i, true
			default:
				i++
			}
		}
		return i, true
	}
}

// marshal encodes value, a method-free alias of an attributes type, over
// Apple's original object.
func (a apiAttributes) marshal(value any) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return a.apply(encoded)
}

// apply lays encoded, the modeled struct's current encoding, over Apple's
// original object, keeping only the fields changed in code.
func (a apiAttributes) apply(encoded []byte) ([]byte, error) {
	if a.raw == nil {
		return encoded, nil
	}
	unchanged := bytes.Equal(encoded, a.baseline)
	if unchanged && !rawObjectNeedsRewrite(a.raw, a.meta) {
		return a.raw, nil
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal(a.raw, &original); err != nil {
		return nil, err
	}
	for key, value := range original {
		if _, isExact := a.meta.exact[key]; isExact {
			continue
		}
		if a.meta.isFoldedMatch(key) {
			delete(original, key)
			continue
		}
		if isSecretAttributeName(key) {
			trimmed := bytes.TrimSpace(value)
			if !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte(`""`)) {
				original[key] = redactedAttributeRawMsg
			}
		}
	}
	if unchanged {
		return json.Marshal(original)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(a.baseline, &decoded); err != nil {
		return nil, err
	}
	var current map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &current); err != nil {
		return nil, err
	}
	for name, value := range current {
		if !bytes.Equal(value, decoded[name]) {
			original[name] = value
		}
	}
	for name := range decoded {
		if _, present := current[name]; !present {
			delete(original, name)
		}
	}
	return json.Marshal(original)
}

func (a *AppStoreReviewDetailAttributes) UnmarshalJSON(data []byte) error {
	type alias AppStoreReviewDetailAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AppStoreReviewDetailAttributes) MarshalJSON() ([]byte, error) {
	type alias AppStoreReviewDetailAttributes
	return a.api.marshal(alias(a))
}

func (a *AppStoreVersionLocalizationAttributes) UnmarshalJSON(data []byte) error {
	type alias AppStoreVersionLocalizationAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AppStoreVersionLocalizationAttributes) MarshalJSON() ([]byte, error) {
	type alias AppStoreVersionLocalizationAttributes
	return a.api.marshal(alias(a))
}

func (a *AppInfoLocalizationAttributes) UnmarshalJSON(data []byte) error {
	type alias AppInfoLocalizationAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AppInfoLocalizationAttributes) MarshalJSON() ([]byte, error) {
	type alias AppInfoLocalizationAttributes
	return a.api.marshal(alias(a))
}

func (a *BetaBuildLocalizationAttributes) UnmarshalJSON(data []byte) error {
	type alias BetaBuildLocalizationAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a BetaBuildLocalizationAttributes) MarshalJSON() ([]byte, error) {
	type alias BetaBuildLocalizationAttributes
	return a.api.marshal(alias(a))
}

func (a *AgeRatingDeclarationAttributes) UnmarshalJSON(data []byte) error {
	type alias AgeRatingDeclarationAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AgeRatingDeclarationAttributes) MarshalJSON() ([]byte, error) {
	type alias AgeRatingDeclarationAttributes
	return a.api.marshal(alias(a))
}

func (a *InAppPurchaseAppStoreReviewScreenshotAttributes) UnmarshalJSON(data []byte) error {
	type alias InAppPurchaseAppStoreReviewScreenshotAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a InAppPurchaseAppStoreReviewScreenshotAttributes) MarshalJSON() ([]byte, error) {
	type alias InAppPurchaseAppStoreReviewScreenshotAttributes
	return a.api.marshal(alias(a))
}

func (a *ReviewSubmissionAttributes) UnmarshalJSON(data []byte) error {
	type alias ReviewSubmissionAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a ReviewSubmissionAttributes) MarshalJSON() ([]byte, error) {
	type alias ReviewSubmissionAttributes
	return a.api.marshal(alias(a))
}

func (a *ReviewSubmissionItemAttributes) UnmarshalJSON(data []byte) error {
	type alias ReviewSubmissionItemAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a ReviewSubmissionItemAttributes) MarshalJSON() ([]byte, error) {
	type alias ReviewSubmissionItemAttributes
	return a.api.marshal(alias(a))
}

func (a *BuildBetaDetailAttributes) UnmarshalJSON(data []byte) error {
	type alias BuildBetaDetailAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a BuildBetaDetailAttributes) MarshalJSON() ([]byte, error) {
	type alias BuildBetaDetailAttributes
	return a.api.marshal(alias(a))
}

func (a *SubscriptionAttributes) UnmarshalJSON(data []byte) error {
	type alias SubscriptionAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a SubscriptionAttributes) MarshalJSON() ([]byte, error) {
	type alias SubscriptionAttributes
	return a.api.marshal(alias(a))
}

func (a *InAppPurchaseV2Attributes) UnmarshalJSON(data []byte) error {
	type alias InAppPurchaseV2Attributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a InAppPurchaseV2Attributes) MarshalJSON() ([]byte, error) {
	type alias InAppPurchaseV2Attributes
	return a.api.marshal(alias(a))
}

func (a *BetaAppReviewDetailAttributes) UnmarshalJSON(data []byte) error {
	type alias BetaAppReviewDetailAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a BetaAppReviewDetailAttributes) MarshalJSON() ([]byte, error) {
	type alias BetaAppReviewDetailAttributes
	return a.api.marshal(alias(a))
}

func (a *BetaAppLocalizationAttributes) UnmarshalJSON(data []byte) error {
	type alias BetaAppLocalizationAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a BetaAppLocalizationAttributes) MarshalJSON() ([]byte, error) {
	type alias BetaAppLocalizationAttributes
	return a.api.marshal(alias(a))
}

func (a *AppStoreVersionPhasedReleaseAttributes) UnmarshalJSON(data []byte) error {
	type alias AppStoreVersionPhasedReleaseAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AppStoreVersionPhasedReleaseAttributes) MarshalJSON() ([]byte, error) {
	type alias AppStoreVersionPhasedReleaseAttributes
	return a.api.marshal(alias(a))
}

func (a *AppStoreVersionAttributes) UnmarshalJSON(data []byte) error {
	type alias AppStoreVersionAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a AppStoreVersionAttributes) MarshalJSON() ([]byte, error) {
	type alias AppStoreVersionAttributes
	return a.api.marshal(alias(a))
}

func (a *CustomerReviewAttributes) UnmarshalJSON(data []byte) error {
	type alias CustomerReviewAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a CustomerReviewAttributes) MarshalJSON() ([]byte, error) {
	type alias CustomerReviewAttributes
	return a.api.marshal(alias(a))
}
