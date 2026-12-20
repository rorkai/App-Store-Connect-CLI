package sessionbus

import "syscall"

const (
	addressVariable = "DBUS_SESSION_BUS_ADDRESS"
	disabledAddress = "disabled:"
)

func init() {
	if !wouldLaunchSessionBus(syscall.Getenv, exists, syscall.Getuid()) {
		return
	}
	_ = syscall.Setenv(addressVariable, disabledAddress)
}

func wouldLaunchSessionBus(getenv func(string) (string, bool), exists func(string) bool, uid int) bool {
	if address, _ := getenv(addressVariable); address != "" && address != "autolaunch:" {
		return false
	}
	runtimeDirectory := "/run/user/" + decimal(uid)
	return !exists(runtimeDirectory+"/bus") && !exists(runtimeDirectory+"/dbus-session")
}

func exists(path string) bool {
	var stat syscall.Stat_t
	return syscall.Stat(path, &stat) != syscall.ENOENT
}

func decimal(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	position := len(digits)
	for value > 0 {
		position--
		digits[position] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[position:])
}
