package kitupcobra

import (
	"context"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

var cancelSynchronousIO = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

func (f promptFile) Read(p []byte) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, err := windows.OpenThread(windows.THREAD_TERMINATE, false, windows.GetCurrentThreadId())
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(thread)

	readDone := make(chan struct{})
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(f.ctx, func() {
		defer close(cancelDone)
		for {
			ok, _, err := cancelSynchronousIO.Call(uintptr(thread))
			if ok != 0 || err != windows.ERROR_NOT_FOUND {
				return
			}
			select {
			case <-readDone:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	defer func() {
		close(readDone)
		if !stop() {
			<-cancelDone
		}
	}()
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	return f.file.Read(p)
}
