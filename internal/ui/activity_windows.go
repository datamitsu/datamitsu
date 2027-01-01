package ui

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

func liveTerminalVT(out io.Writer) (bool, func()) {
	file, ok := out.(*os.File)
	if !ok {
		return false, nil
	}
	handle := windows.Handle(file.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return false, nil
	}
	const flags = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if mode&flags == flags {
		return true, nil
	}
	if err := windows.SetConsoleMode(handle, mode|flags); err != nil {
		return false, nil
	}
	return true, func() { _ = windows.SetConsoleMode(handle, mode) }
}
