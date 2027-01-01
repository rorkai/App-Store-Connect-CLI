package shared

import (
	"flag"
	"fmt"
)

// singleValue is the value of a flag marked with RefuseRepeatedFlag.
type singleValue struct {
	flag.Value
	name, takes string
	set         bool
}

// RefuseRepeatedFlag makes giving the flag name on fs twice an error instead
// of silently keeping the last value, for a flag that selects what a command
// deletes. takes says what the flag takes, such as "one tester ID".
func RefuseRepeatedFlag(fs *flag.FlagSet, name, takes string) {
	f := fs.Lookup(name)
	f.Value = &singleValue{Value: f.Value, name: name, takes: takes}
}

func (v *singleValue) Set(raw string) error {
	if v.set {
		return fmt.Errorf("--%s takes %s, but it was given more than once", v.name, v.takes)
	}
	v.set = true
	return v.Value.Set(raw)
}

func (v *singleValue) storage() any { return v.Value }

func (v *singleValue) Get() any { return v.String() }

func (v *singleValue) commandFlagMetadata() FlagMetadata { return DescribeFlagValue(v.Value) }
