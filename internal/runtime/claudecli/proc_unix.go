//go:build unix

package claudecli

import (
	"os/exec"
	"syscall"
)

// setProcessGroup põe o claude num grupo de processos próprio, para que o
// cancelamento alcance também os filhos que ele criar.
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	setParentDeathSignal(cmd.SysProcAttr)
}

// terminateGroup manda SIGTERM para o grupo inteiro (pid negativo).
func terminateGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// killGroup manda SIGKILL para o que sobrou do grupo. Erro (grupo já vazio)
// é o caso normal e é ignorado.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
