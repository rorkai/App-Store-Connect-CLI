package asc

import (
	"fmt"
	"io"
	"reflect"
	"sync"
)

// rowsFunc extracts headers and rows from a typed response value.
type rowsFunc func(data any) ([]string, [][]string, error)

// directRenderFunc renders the value using the provided render callback, and
// writes any text between tables to w. Used for multi-table types that need to
// call render more than once.
type directRenderFunc func(w io.Writer, data any, render func([]string, [][]string)) error

// outputRegistry maps concrete pointer types to their rows-extraction function.
var outputRegistry = map[reflect.Type]rowsFunc{}

// directRenderRegistry maps types that need direct render control (multi-table output).
var directRenderRegistry = map[reflect.Type]directRenderFunc{}

// outputRegistryOnce guards the lazy one-time population of the registries.
var outputRegistryOnce sync.Once

// ensureOutputRegistryPopulated populates both registries exactly once, on
// first lookup. Deferring registration keeps the ~450-type registration cost
// out of process start for commands that never render registry output.
// sync.Once makes concurrent first lookups safe.
func ensureOutputRegistryPopulated() {
	outputRegistryOnce.Do(func() {
		registerAllOutputRenderers()
		registerValidationRenderers()
		registerSubscriptionPriceBulkDeleteRenderers()
	})
}

func typeForPtr[T any]() reflect.Type {
	return reflect.TypeFor[*T]()
}

func ptrOrZero[T any](v *T) *T {
	if v != nil {
		return v
	}
	var zero T
	return &zero
}

func panicNilHelperFunction(kind string, t reflect.Type) {
	panic(fmt.Sprintf("output registry: nil %s for %s", kind, t))
}

func panicDuplicateRegistration(t reflect.Type) {
	panic(fmt.Sprintf("output registry: duplicate registration for %s", t))
}

func panicInvalidRegistryType() {
	panic("output registry: invalid nil registration type")
}

func panicSingleListAdapterStructRequirement(kind string, t reflect.Type) {
	panic(fmt.Sprintf("output registry: single/list adapter %s type must be a struct: %s", kind, t))
}

func panicSingleListAdapter(reason string) {
	panic("output registry: single/list adapter " + reason)
}

func panicSingleListAdapterDataTypeMismatch(source, target reflect.Type) {
	panic(fmt.Sprintf(
		"output registry: adapter Data type mismatch source=%s target=%s",
		source,
		target,
	))
}

func isRegistryTypeRegistered(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if _, exists := outputRegistry[t]; exists {
		return true
	}
	if _, exists := directRenderRegistry[t]; exists {
		return true
	}
	return false
}

func ensureRegistryTypeAvailable(t reflect.Type) {
	if t == nil {
		panicInvalidRegistryType()
	}
	if isRegistryTypeRegistered(t) {
		panicDuplicateRegistration(t)
	}
}

func ensureRegistryTypesAvailable(types ...reflect.Type) {
	switch len(types) {
	case 0:
		return
	case 1:
		ensureRegistryTypeAvailable(types[0])
		return
	case 2:
		ensureRegistryTypeAvailable(types[0])
		if types[0] == types[1] {
			panicDuplicateRegistration(types[1])
		}
		ensureRegistryTypeAvailable(types[1])
		return
	}

	seen := make(map[reflect.Type]struct{}, len(types))
	for _, t := range types {
		if _, exists := seen[t]; exists {
			panicDuplicateRegistration(t)
		}
		seen[t] = struct{}{}
		ensureRegistryTypeAvailable(t)
	}
}

// registerRows registers a rows function for the given pointer type.
// The function must accept a pointer and return (headers, rows).
// Typed-nil pointers are normalized to zero-value pointers before invocation.
// P is the pointer type itself so every registration shares one GC shape.
func registerRows[P any](fn func(P) ([]string, [][]string)) {
	t := registryPtrType[P]()
	if fn == nil {
		panicNilHelperFunction("rows function", t)
	}
	ensureRegistryTypeAvailable(t)
	outputRegistry[t] = func(data any) ([]string, [][]string, error) {
		h, r := fn(nilToZeroPtr(t, data).(P))
		return h, r, nil
	}
}

// registerRowsErr registers a rows function that can return an error.
// Typed-nil pointers are normalized to zero-value pointers before invocation.
func registerRowsErr[P any](fn func(P) ([]string, [][]string, error)) {
	t := registryPtrType[P]()
	if fn == nil {
		panicNilHelperFunction("rows function", t)
	}
	ensureRegistryTypeAvailable(t)
	outputRegistry[t] = func(data any) ([]string, [][]string, error) {
		return fn(nilToZeroPtr(t, data).(P))
	}
}

func registryPtrType[P any]() reflect.Type {
	t := reflect.TypeFor[P]()
	if t.Kind() != reflect.Pointer {
		panic(fmt.Sprintf("output registry: %s is not a pointer type", t))
	}
	return t
}

// nilToZeroPtr replaces a typed-nil pointer of type t with a pointer to a new zero value.
func nilToZeroPtr(t reflect.Type, data any) any {
	if v := reflect.ValueOf(data); v.Kind() == reflect.Pointer && v.IsNil() && v.Type() == t {
		return reflect.New(t.Elem()).Interface()
	}
	return data
}

// attributeCell formats a number or boolean attribute for a table and leaves
// the cell blank when Apple's answer had no value for it.
func attributeCell[T any, V comparable](item Resource[T], name string, value V) string {
	var zero V
	if value == zero && item.AttributeMissing(name) {
		return ""
	}
	return fmt.Sprint(value)
}

func registerSingleLinkageRows[T any](extract func(*T) ResourceData) {
	t := typeForPtr[T]()
	if extract == nil {
		panicNilHelperFunction("linkage extractor", t)
	}
	registerRows(func(v *T) ([]string, [][]string) {
		linkage := extract(ptrOrZero(v))
		if linkage == (ResourceData{}) {
			return linkagesRows(&LinkagesResponse{})
		}
		return linkagesRows(&LinkagesResponse{Data: []ResourceData{linkage}})
	})
}

func registerIDStateRows[T any](extract func(*T) (string, string), rows func(string, string) ([]string, [][]string)) {
	t := typeForPtr[T]()
	if extract == nil {
		panicNilHelperFunction("id/state extractor", t)
	}
	if rows == nil {
		panicNilHelperFunction("id/state rows function", t)
	}
	registerRows(func(v *T) ([]string, [][]string) {
		id, state := extract(ptrOrZero(v))
		return rows(id, state)
	})
}

// registerSingleResourceRowsAdapter registers rows rendering for list renderers
// by adapting SingleResponse[T] into Response[T] with one item in Data.
func registerSingleResourceRowsAdapter[T any](rows func(*Response[T]) ([]string, [][]string)) {
	registerSingleAsListRows(typeForPtr[SingleResponse[T]](), rows)
}

// registerRowsWithSingleResourceAdapter registers both list and single handlers
// for row renderers that operate on Response[T].
func registerRowsWithSingleResourceAdapter[T any](rows func(*Response[T]) ([]string, [][]string)) {
	singleType := typeForPtr[SingleResponse[T]]()
	listType := registryPtrType[*Response[T]]()
	if rows == nil {
		panicNilHelperFunction("rows function", listType)
	}
	ensureRegistryTypesAvailable(listType, singleType)
	registerRows(rows)
	registerSingleAsListRows(singleType, rows)
}

// registerSingleAsListRows registers singleType (a *SingleResponse[T]) by
// copying it into the list type P (a *Response[T]) with one item in Data.
// P is a pointer type so every registration shares one GC shape.
func registerSingleAsListRows[P any](singleType reflect.Type, rows func(P) ([]string, [][]string)) {
	if rows == nil {
		panicNilHelperFunction("rows function", singleType)
	}
	listType := registryPtrType[P]()
	ensureRegistryTypeAvailable(singleType)
	outputRegistry[singleType] = func(data any) ([]string, [][]string, error) {
		h, r := rows(singleResponseAsList(singleType, listType, data).(P))
		return h, r, nil
	}
}

func singleResponseAsList(singleType, listType reflect.Type, data any) any {
	single := reflect.ValueOf(nilToZeroPtr(singleType, data)).Elem()
	list := reflect.New(listType.Elem())
	target := list.Elem()
	items := reflect.MakeSlice(target.FieldByName("Data").Type(), 1, 1)
	items.Index(0).Set(single.FieldByName("Data"))
	target.FieldByName("Data").Set(items)
	for _, name := range [...]string{"Links", "Included", "Meta"} {
		target.FieldByName(name).Set(single.FieldByName(name))
	}
	return list.Interface()
}

// registerSingleToListRowsAdapter registers rows rendering by adapting a single
// response struct into a corresponding list response struct using shared field
// names. The source type must expose `Data` and may expose `Links`; the target
// type must expose `Data` as a slice and may expose `Links`.
func registerSingleToListRowsAdapter[S any, P any](rows func(P) ([]string, [][]string)) {
	registerRows(singleToListRowsAdapter[S](rows))
}

type singleToListAdapterFields struct {
	sourceDataField  reflect.StructField
	targetDataField  reflect.StructField
	sourceLinksField reflect.StructField
	targetLinksField reflect.StructField
	copyLinks        bool
}

// S and P are the single and list pointer types so every registration shares one GC shape.
func singleToListRowsAdapter[S any, P any](rows func(P) ([]string, [][]string)) func(S) ([]string, [][]string) {
	sourcePtrType := registryPtrType[S]()
	targetPtrType := registryPtrType[P]()
	if rows == nil {
		panicNilHelperFunction("rows function", targetPtrType)
	}

	fields := validateSingleToListAdapterTypes(sourcePtrType.Elem(), targetPtrType.Elem())

	return func(v S) ([]string, [][]string) {
		source := reflect.ValueOf(nilToZeroPtr(sourcePtrType, v)).Elem()
		target := reflect.New(targetPtrType.Elem())
		targetValue := target.Elem()

		sourceData := source.FieldByIndex(fields.sourceDataField.Index)
		targetData := targetValue.FieldByIndex(fields.targetDataField.Index)

		rowsSlice := reflect.MakeSlice(targetData.Type(), 1, 1)
		rowsSlice.Index(0).Set(sourceData)
		targetData.Set(rowsSlice)

		if fields.copyLinks {
			sourceLinks := source.FieldByIndex(fields.sourceLinksField.Index)
			targetLinks := targetValue.FieldByIndex(fields.targetLinksField.Index)
			targetLinks.Set(sourceLinks)
		}

		return rows(target.Interface().(P))
	}
}

func validateSingleToListAdapterTypes(sourceType, targetType reflect.Type) singleToListAdapterFields {
	if sourceType.Kind() != reflect.Struct {
		panicSingleListAdapterStructRequirement("source", sourceType)
	}
	if targetType.Kind() != reflect.Struct {
		panicSingleListAdapterStructRequirement("target", targetType)
	}

	sourceDataField, sourceHasData := sourceType.FieldByName("Data")
	targetDataField, targetHasData := targetType.FieldByName("Data")
	if !sourceHasData || !targetHasData {
		panicSingleListAdapter("requires Data field on source and target")
	}
	if targetDataField.Type.Kind() != reflect.Slice {
		panicSingleListAdapter("target Data field must be a slice")
	}
	targetElemType := targetDataField.Type.Elem()
	if !sourceDataField.Type.AssignableTo(targetElemType) {
		panicSingleListAdapterDataTypeMismatch(sourceDataField.Type, targetElemType)
	}

	sourceLinksField, sourceHasLinks := sourceType.FieldByName("Links")
	targetLinksField, targetHasLinks := targetType.FieldByName("Links")
	copyLinks := sourceHasLinks &&
		targetHasLinks &&
		sourceLinksField.Type.AssignableTo(targetLinksField.Type)

	return singleToListAdapterFields{
		sourceDataField:  sourceDataField,
		targetDataField:  targetDataField,
		sourceLinksField: sourceLinksField,
		targetLinksField: targetLinksField,
		copyLinks:        copyLinks,
	}
}

// registerRowsWithSingleToListAdapter registers both list and single handlers
// when list rendering expects a concrete list response type.
func registerRowsWithSingleToListAdapter[S any, P any](rows func(P) ([]string, [][]string)) {
	listType := registryPtrType[P]()
	singleType := registryPtrType[S]()
	if rows == nil {
		panicNilHelperFunction("rows function", listType)
	}
	adapter := singleToListRowsAdapter[S](rows)
	ensureRegistryTypesAvailable(listType, singleType)
	registerRows(rows)
	registerRows(adapter)
}

// registerDirect registers a type that needs direct render control (multi-table output).
// Typed-nil pointers are normalized to zero-value pointers before invocation.
func registerDirect[P any](fn func(P, func([]string, [][]string)) error) {
	var direct func(io.Writer, P, func([]string, [][]string)) error
	if fn != nil {
		direct = func(_ io.Writer, v P, render func([]string, [][]string)) error {
			return fn(v, render)
		}
	}
	registerDirectTo(direct)
}

// registerDirectTo is registerDirect for a renderer that also writes text
// between its tables, to the writer the output goes to.
func registerDirectTo[P any](fn func(io.Writer, P, func([]string, [][]string)) error) {
	t := registryPtrType[P]()
	if fn == nil {
		panicNilHelperFunction("direct render function", t)
	}
	ensureRegistryTypeAvailable(t)
	directRenderRegistry[t] = func(w io.Writer, data any, render func([]string, [][]string)) error {
		return fn(w, nilToZeroPtr(t, data).(P), render)
	}
}

func renderByRegistryTo(w io.Writer, data any, render func([]string, [][]string)) error {
	ensureOutputRegistryPopulated()

	t := reflect.TypeOf(data)

	// Check direct render registry first (multi-table types).
	if fn, ok := directRenderRegistry[t]; ok {
		return fn(w, data, render)
	}

	// Standard single-table types.
	if fn, ok := outputRegistry[t]; ok {
		h, r, err := fn(data)
		if err != nil {
			return err
		}
		if single, ok := data.(interface{ HasNullData() bool }); ok && single.HasNullData() {
			r = nil
		}
		render(h, r)
		return nil
	}

	return PrintJSONTo(w, data)
}
