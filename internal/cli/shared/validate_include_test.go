package shared

import (
	"errors"
	"slices"
	"testing"
)

func TestValidateInclude(t *testing.T) {
	allowed := []string{"build", "tester", "image", "images"}

	cases := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "empty is valid", value: "", wantErr: false},
		{name: "single allowed", value: "build", wantErr: false},
		{name: "multiple allowed", value: "build,tester", wantErr: false},
		{name: "whitespace tolerated", value: " build , tester ", wantErr: false},
		{name: "plural and case", value: "builds,Tester", want: "build,tester"},
		{name: "case before plural", value: "Images", want: "images"},
		{name: "unknown value", value: "crashLog", wantErr: true},
		{name: "mixed valid and invalid", value: "build,bogus", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateInclude(&tc.value, allowed...)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.value)
				}
				invalid, ok := errors.AsType[*InvalidFlagValueError](err)
				if !ok {
					t.Fatalf("error = %T, want *InvalidFlagValueError", err)
				}
				if invalid.Flag != "--include" || !invalid.List || !slices.Equal(invalid.Allowed, allowed) {
					t.Fatalf("InvalidFlagValueError = %+v, want Flag=--include List=true Allowed=%v", invalid, allowed)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.value, err)
			}
			if tc.want != "" && tc.value != tc.want {
				t.Fatalf("value = %q, want %q", tc.value, tc.want)
			}
		})
	}
}
