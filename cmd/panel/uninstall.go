package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// Keep the standalone recovery script and the offline command identical.
//
//go:embed uninstall.sh
var uninstallScript string

func uninstall(args []string) int {
	if runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "uninstall requires a Linux systemd installation")
		return 1
	}
	cmd := exec.Command("/bin/bash", append([]string{"-c", uninstallScript, "panel uninstall"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Uninstall did not complete:", err)
		return 1
	}
	return 0
}
