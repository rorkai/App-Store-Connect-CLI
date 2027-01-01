package shared

import (
	"flag"
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const targetSubscriptionPlanTypeFlagName = "target-subscription-plan-type"

// NormalizeSubscriptionPlanType validates a plan type, naming source in the error.
func NormalizeSubscriptionPlanType(value, source string) (asc.SubscriptionPlanType, error) {
	switch planType := asc.SubscriptionPlanType(strings.ToUpper(strings.TrimSpace(value))); planType {
	case asc.SubscriptionPlanTypeMonthly, asc.SubscriptionPlanTypeUpfront:
		return planType, nil
	default:
		return "", &InvalidFlagValueError{Flag: source, Allowed: []string{string(asc.SubscriptionPlanTypeMonthly), string(asc.SubscriptionPlanTypeUpfront)}}
	}
}

// BindTargetSubscriptionPlanTypeFlag registers the optional flag shared by the
// subscription offer create commands. The returned function validates the value,
// writing its "Error:" line to d's stderr, and yields an empty plan type only
// when the flag was not provided.
func (d *Deps) BindTargetSubscriptionPlanTypeFlag(fs *flag.FlagSet) func() (asc.SubscriptionPlanType, error) {
	return bindTargetSubscriptionPlanTypeFlagTo(d.IO.ErrOut, fs)
}

func bindTargetSubscriptionPlanTypeFlagTo(stderr io.Writer, fs *flag.FlagSet) func() (asc.SubscriptionPlanType, error) {
	value := fs.String(targetSubscriptionPlanTypeFlagName, "", "Target subscription plan type: UPFRONT for ordinary billing, whatever the subscription period; MONTHLY only for the monthly payments of a yearly plan with a 12-month commitment")
	return func() (asc.SubscriptionPlanType, error) {
		provided := false
		fs.Visit(func(parsed *flag.Flag) {
			provided = provided || parsed.Name == targetSubscriptionPlanTypeFlagName
		})
		if !provided {
			return "", nil
		}
		if strings.TrimSpace(*value) == "" {
			return "", invalidUsageErrorfTo(stderr, "invalid value for --%s: cannot be empty", targetSubscriptionPlanTypeFlagName)
		}
		planType, err := NormalizeSubscriptionPlanType(*value, "--"+targetSubscriptionPlanTypeFlagName)
		if err != nil {
			return "", usageErrTo(stderr, err.Error(), err)
		}
		return planType, nil
	}
}
