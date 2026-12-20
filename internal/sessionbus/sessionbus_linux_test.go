package sessionbus

import "testing"

func TestWouldLaunchSessionBusKeepsADiscoverableBus(t *testing.T) {
	noAddress := func(string) (string, bool) { return "", false }
	tests := []struct {
		name     string
		existing string
		want     bool
	}{
		{name: "no runtime files", existing: "", want: true},
		{name: "user bus socket", existing: "/run/user/1000/bus", want: false},
		{name: "session address file", existing: "/run/user/1000/dbus-session", want: false},
		{name: "another user's bus socket", existing: "/run/user/1001/bus", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			exists := func(path string) bool { return path == test.existing }
			if got := wouldLaunchSessionBus(noAddress, exists, 1000); got != test.want {
				t.Fatalf("wouldLaunchSessionBus() = %t, want %t", got, test.want)
			}
		})
	}
}
