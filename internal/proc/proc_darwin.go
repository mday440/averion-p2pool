//go:build darwin

package proc

import "os/exec"

func prepare(*exec.Cmd) {}

// macOS can't end a child automatically when its parent dies; see
// CleanupOrphans, which runs at the next start instead.
func bindToParent(*exec.Cmd) {}
