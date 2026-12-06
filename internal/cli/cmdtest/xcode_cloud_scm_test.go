package cmdtest

import (
	"testing"
)

func TestXcodeCloudScmValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "providers get missing provider id",
			args:    []string{"xcode-cloud", "scm", "providers", "view"},
			wantErr: "--provider-id is required",
		},
		{
			name:    "repositories get missing id",
			args:    []string{"xcode-cloud", "scm", "repositories", "view"},
			wantErr: "--id is required",
		},
		{
			name:    "git references get missing id",
			args:    []string{"xcode-cloud", "scm", "git-references", "view"},
			wantErr: "--id is required",
		},
		{
			name:    "pull requests get missing id",
			args:    []string{"xcode-cloud", "scm", "pull-requests", "view"},
			wantErr: "--id is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
		})
	}
}
