//go:build !unix

package claudecli

import (
	"errors"
	"os/exec"
)

// Fora de sistemas unix não há grupo de processos: o adapter não é suportado.
func setProcessGroup(*exec.Cmd) {}

func terminateGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return errors.Join(cmd.Process.Kill(), errors.New("claudecli: plataforma não suportada"))
}

func killGroup(*exec.Cmd) {}
