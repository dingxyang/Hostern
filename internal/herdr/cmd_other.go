//go:build !windows

package herdr

import "os/exec"

func hideConsoleWindow(_ *exec.Cmd) {}
