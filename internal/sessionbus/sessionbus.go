// Package sessionbus keeps asc from starting a D-Bus session bus on Linux.
//
// The keyring library dials the session bus from its init functions. With no
// bus to find, the D-Bus client runs dbus-launch, which starts a dbus-daemon
// that outlives the command, one per invocation. This package's init runs
// first and points the client at an address it cannot dial, so the keyring
// falls through to a backend that needs no bus.
//
// The Linux file must import only syscall. Go initializes the first package,
// in import path order, whose imports are initialized. Every package this one
// has to run before imports os, os imports syscall, and this import path sorts
// before "os", so this init runs before os and therefore before them.
package sessionbus
