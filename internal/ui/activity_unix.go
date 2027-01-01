//go:build !windows

package ui

import "io"

func liveTerminalVT(io.Writer) (bool, func()) { return true, nil }
