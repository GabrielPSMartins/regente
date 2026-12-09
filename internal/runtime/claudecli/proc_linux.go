//go:build linux

package claudecli

import "syscall"

// setParentDeathSignal: se o Hub morrer de forma abrupta, o kernel mata o
// claude (Linux). Sem isso, o processo ficaria órfão consumindo assinatura.
func setParentDeathSignal(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }
