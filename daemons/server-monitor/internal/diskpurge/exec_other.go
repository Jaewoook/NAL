//go:build !unix

package diskpurge

import "os/exec"

func configureProcessGroup(*exec.Cmd) func() { return func() {} }
