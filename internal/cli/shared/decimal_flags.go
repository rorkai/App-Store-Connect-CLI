package shared

import (
	"errors"
	"flag"
	"strconv"
	"strings"
)

// decimalValue reads an integer flag as a decimal number. The flag package
// also takes 0x, 0b, 0o and underscores, and reads a leading zero as octal, so
// 01250 would mean 680.
type decimalValue struct{ flag.Getter }

var errNotDecimal = errors.New("must be a decimal number, without a prefix, leading zero or underscores")

func (v decimalValue) Set(raw string) error {
	digits := strings.TrimPrefix(raw, "-")
	if digits == raw {
		digits = strings.TrimPrefix(raw, "+")
	}
	sign := raw[:len(raw)-len(digits)]
	value, err := strconv.ParseInt(raw, 0, 64)
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		if err == nil {
			return errNotDecimal
		}
		return v.Getter.Set(raw) // reports the parse error
	}
	decimal := sign + strings.TrimLeft(digits[:len(digits)-1], "0") + digits[len(digits)-1:]
	if other, otherErr := strconv.ParseInt(decimal, 10, 64); err == nil && (otherErr != nil || other != value) {
		return errNotDecimal
	}
	return v.Getter.Set(decimal)
}

func (v decimalValue) storage() any { return v.Getter }

// useDecimalFlags makes every integer flag on fs read its value as decimal.
func useDecimalFlags(fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) {
		if getter, ok := f.Value.(flag.Getter); ok {
			switch getter.Get().(type) {
			case int, int64, uint, uint64:
				f.Value = decimalValue{getter}
			}
		}
	})
}
