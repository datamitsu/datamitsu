//go:build !windows

package ui

import "io"

func activityVT(io.Writer) (bool, func()) { return true, nil }
