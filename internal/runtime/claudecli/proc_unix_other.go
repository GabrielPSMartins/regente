//go:build unix && !linux

package claudecli

import "syscall"

// setParentDeathSignal não tem equivalente fora do Linux; o Close do
// runtime cancela as execuções no desligamento normal.
func setParentDeathSignal(*syscall.SysProcAttr) {}
