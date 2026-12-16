//go:build unix

package kitupcobra

import "golang.org/x/sys/unix"

const promptPollTimeoutMS = 50

func (f promptFile) Read(p []byte) (int, error) {
	conn, err := f.file.SyscallConn()
	if err != nil {
		return 0, err
	}
	for f.ctx.Err() == nil {
		var ready int
		var pollErr error
		err := conn.Read(func(fd uintptr) bool {
			fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
			ready, pollErr = unix.Poll(fds, promptPollTimeoutMS)
			return true
		})
		if err != nil {
			return 0, err
		}
		if pollErr == unix.EINTR {
			continue
		}
		if pollErr != nil {
			return 0, pollErr
		}
		if ready > 0 && f.ctx.Err() == nil {
			return f.file.Read(p)
		}
	}
	return 0, f.ctx.Err()
}
