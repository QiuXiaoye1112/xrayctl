//go:build !linux

package ui

import (
	"io"
	"os"
)

func disableEcho(_ *os.File, _ io.Writer) func() {
	return func() {}
}
