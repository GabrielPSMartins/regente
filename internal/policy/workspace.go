package policy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var errOutside = errors.New("caminho fora do workspace")

// DirWorkspaces implementa Workspaces sobre <Root>/<agente>.
type DirWorkspaces struct{ Root string }

var _ Workspaces = DirWorkspaces{}

// Resolve devolve o caminho real relativo ao workspace. O arquivo pode não
// existir ainda (Write): resolve os links do ancestral que existe.
func (d DirWorkspaces) Resolve(agentID, p string) (string, error) {
	if strings.HasPrefix(p, "~") || strings.ContainsRune(p, 0) {
		return "", errOutside
	}
	root, err := realPath(filepath.Join(d.Root, agentID))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	real, err := realPath(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errOutside
	}
	return filepath.ToSlash(rel), nil
}

// realPath resolve links simbólicos do maior prefixo existente de p. Link
// quebrado é erro: escrever nele criaria um arquivo no destino.
func realPath(p string) (string, error) {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; cur = filepath.Dir(cur) {
		_, err := os.Lstat(cur)
		if err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || cur == filepath.Dir(cur) {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
	}
}
