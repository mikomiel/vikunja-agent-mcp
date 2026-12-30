//go:build !unix

package updater

import "os/exec"

func configureProcessGroup(*exec.Cmd) {}
