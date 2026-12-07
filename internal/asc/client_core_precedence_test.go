package asc

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

// envState is one state of an ASC_* variable in a precedence model check: an
// unset variable defers to the config file, while a set one decides the value
// even when it is empty (empty selects the built-in default).
type envState struct {
	set   bool
	value string
}

func (s envState) String() string {
	if !s.set {
		return "unset"
	}
	return strconv.Quote(s.value)
}

func applyEnvState(t *testing.T, name string, state envState) {
	t.Helper()
	t.Setenv(name, state.value)
	if !state.set {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func useConfigForTest(t *testing.T, cfg *config.Config) {
	t.Helper()
	setConfigLoaderForTest(func() (*config.Config, error) { return cfg, nil })
	t.Cleanup(resetConfigCacheForTest)
}

// TestResolveRetryOptionsPrecedenceModel checks all 216 combinations of env
// unset/empty/valid and config unset/valid for the three retry settings
// against the documented order: environment, then config file, then built-in
// default.
func TestResolveRetryOptionsPrecedenceModel(t *testing.T) {
	type setting struct {
		env, envValue, configValue string
		envWant, configWant        any
		defaultWant                any
		get                        func(RetryOptions) any
		setConfig                  func(*config.Config, string)
	}
	settings := []setting{
		{
			env: "ASC_MAX_RETRIES", envValue: "5", configValue: "7",
			envWant: 5, configWant: 7, defaultWant: DefaultMaxRetries,
			get:       func(o RetryOptions) any { return o.MaxRetries },
			setConfig: func(c *config.Config, v string) { c.MaxRetries = v },
		},
		{
			env: "ASC_BASE_DELAY", envValue: "2s", configValue: "3s",
			envWant: 2 * time.Second, configWant: 3 * time.Second, defaultWant: DefaultBaseDelay,
			get:       func(o RetryOptions) any { return o.BaseDelay },
			setConfig: func(c *config.Config, v string) { c.BaseDelay = v },
		},
		{
			env: "ASC_MAX_DELAY", envValue: "40s", configValue: "50s",
			envWant: 40 * time.Second, configWant: 50 * time.Second, defaultWant: DefaultMaxDelay,
			get:       func(o RetryOptions) any { return o.MaxDelay },
			setConfig: func(c *config.Config, v string) { c.MaxDelay = v },
		},
	}

	// Each setting takes one of 6 states (env unset/empty/valid × config
	// unset/valid); all three vary together so a resolver reading a sibling's
	// variable is caught too.
	const statesPerSetting = 6
	total := 1
	for range settings {
		total *= statesPerSetting
	}
	for combo := range total {
		cfg := &config.Config{}
		envs := make([]envState, len(settings))
		wants := make([]any, len(settings))
		label := ""
		rest := combo
		for i, s := range settings {
			state := rest % statesPerSetting
			rest /= statesPerSetting
			env := []envState{{}, {set: true}, {set: true, value: s.envValue}}[state%3]
			configSet := state >= 3
			if configSet {
				s.setConfig(cfg, s.configValue)
			}
			envs[i] = env
			switch {
			case env.set && env.value != "":
				wants[i] = s.envWant
			case env.set:
				wants[i] = s.defaultWant
			case configSet:
				wants[i] = s.configWant
			default:
				wants[i] = s.defaultWant
			}
			label += fmt.Sprintf("%s=%s,config=%t;", s.env, env, configSet)
		}
		t.Run(label, func(t *testing.T) {
			for i, s := range settings {
				applyEnvState(t, s.env, envs[i])
			}
			useConfigForTest(t, cfg)
			got := ResolveRetryOptions()
			for i, s := range settings {
				if s.get(got) != wants[i] {
					t.Errorf("%s resolved to %v, want %v", s.env, s.get(got), wants[i])
				}
			}
		})
	}
}

func TestResolveRetryOptionsEdgeValues(t *testing.T) {
	tests := []struct {
		name, env, value string
		get              func(RetryOptions) any
		want             any
	}{
		{"invalid env ignores config", "ASC_MAX_RETRIES", "abc", func(o RetryOptions) any { return o.MaxRetries }, DefaultMaxRetries},
		{"negative retries", "ASC_MAX_RETRIES", "-1", func(o RetryOptions) any { return o.MaxRetries }, DefaultMaxRetries},
		{"zero retries disables retry", "ASC_MAX_RETRIES", "0", func(o RetryOptions) any { return o.MaxRetries }, 0},
		{"zero delay", "ASC_BASE_DELAY", "0s", func(o RetryOptions) any { return o.BaseDelay }, DefaultBaseDelay},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, name := range []string{"ASC_MAX_RETRIES", "ASC_BASE_DELAY", "ASC_MAX_DELAY"} {
				applyEnvState(t, name, envState{})
			}
			t.Setenv(tt.env, tt.value)
			useConfigForTest(t, &config.Config{MaxRetries: "7", BaseDelay: "3s"})
			if got := tt.get(ResolveRetryOptions()); got != tt.want {
				t.Fatalf("%s=%q resolved to %v, want %v", tt.env, tt.value, got, tt.want)
			}
		})
	}
}

// TestResolveLoggingTogglesPrecedenceModel checks ASC_DEBUG across the
// SetDebugOverride value, the environment, and the config file: override,
// then environment (a set variable decides even when empty), then config
// file, then off. ASC_RETRY_LOG is covered by retry_log_test.go.
func TestResolveLoggingTogglesPrecedenceModel(t *testing.T) {
	type toggle struct {
		env         string
		setOverride func(*bool)
		setConfig   func(*config.Config, string)
		resolve     func() bool
	}
	toggles := []toggle{
		{
			env:         "ASC_DEBUG",
			setOverride: SetDebugOverride,
			setConfig:   func(c *config.Config, v string) { c.Debug = v },
			resolve:     ResolveDebugEnabled,
		},
	}
	on, off := true, false
	overrides := []*bool{nil, &on, &off}
	envs := []envState{{}, {set: true}, {set: true, value: "1"}, {set: true, value: "0"}}
	configs := []string{"", "1", "0"}

	for _, tg := range toggles {
		for _, override := range overrides {
			for _, env := range envs {
				for _, configValue := range configs {
					overrideLabel := "nil"
					if override != nil {
						overrideLabel = strconv.FormatBool(*override)
					}
					name := fmt.Sprintf("%s/override=%s,env=%s,config=%q", tg.env, overrideLabel, env, configValue)
					t.Run(name, func(t *testing.T) {
						applyEnvState(t, tg.env, env)
						cfg := &config.Config{}
						tg.setConfig(cfg, configValue)
						useConfigForTest(t, cfg)
						tg.setOverride(override)
						t.Cleanup(func() { tg.setOverride(nil) })

						var want bool
						switch {
						case override != nil:
							want = *override
						case env.set:
							want = env.value == "1"
						default:
							want = configValue == "1"
						}
						if got := tg.resolve(); got != want {
							t.Fatalf("resolved %t, want %t", got, want)
						}
					})
				}
			}
		}
	}
}
