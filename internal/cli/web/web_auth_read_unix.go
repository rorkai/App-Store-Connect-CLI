//go:build !windows

package web

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func readTerminalByteWithContext(ctx context.Context, terminal *os.File, buf []byte) (int, error) {
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}

		timeoutMs := int(passwordReadPollInterval / time.Millisecond)
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return 0, context.DeadlineExceeded
			}
			if remaining < passwordReadPollInterval {
				timeoutMs = max(1, int(remaining/time.Millisecond))
			}
		}

		ready, err := waitForTerminalInput(int(terminal.Fd()), timeoutMs)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return 0, err
		}
		if !ready {
			continue
		}
		return terminal.Read(buf)
	}
}

func waitForTerminalInput(fd, timeoutMs int) (bool, error) {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, timeoutMs)
	if err != nil || n == 0 || fds[0].Revents&unix.POLLNVAL == 0 {
		return n > 0, err
	}

	// macOS cannot poll /dev/tty and answers POLLNVAL at once, but select works.
	var readable unix.FdSet
	if fd >= len(readable.Bits)*unix.NFDBITS {
		// The descriptor does not fit in the set. Read without a deadline, so
		// the prompt still accepts input.
		return true, nil
	}
	readable.Set(fd)
	timeout := unix.NsecToTimeval(int64(timeoutMs) * int64(time.Millisecond))
	n, err = unix.Select(fd+1, &readable, nil, nil, &timeout)
	return n > 0, err
}
