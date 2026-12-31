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
	digits := strings.TrimLeft(raw, "+-")
	number := strings.TrimLeft(digits, "0")
	if number == "" && digits != "" {
		number = "0"
	}
	decimal := raw[:len(raw)-len(digits)] + number
	if value, err := strconv.ParseInt(raw, 0, 64); err == nil {
		if other, err := strconv.ParseInt(decimal, 10, 64); err != nil || other != value {
			return errNotDecimal
		}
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
