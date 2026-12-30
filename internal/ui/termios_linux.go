//go:build linux

package ui

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

func disableEcho(f *os.File, out io.Writer) func() {
	fd := f.Fd()
	var oldState syscall.Termios
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(&oldState)), 0, 0, 0); errno == 0 {
		newState := oldState
		newState.Lflag &^= syscall.ECHO
		if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, fd, syscall.TCSETS, uintptr(unsafe.Pointer(&newState)), 0, 0, 0); errno == 0 {
			return func() {
				_, _, _ = syscall.Syscall6(syscall.SYS_IOCTL, fd, syscall.TCSETS, uintptr(unsafe.Pointer(&oldState)), 0, 0, 0)
				_, _ = io.WriteString(out, "\n")
			}
		}
	}
	return func() {}
}
