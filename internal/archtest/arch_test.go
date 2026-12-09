package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/GabrielPSMartins/regente"

// shared são pacotes de infraestrutura que qualquer módulo pode importar.
var shared = map[string]bool{"platform": true, "eventbus": true, "archtest": true}

// TestModuleBoundaries aplica as regras da ADR-001 lendo os imports de cada
// arquivo .go em internal/ (sem compilar e sem executar nada).
func TestModuleBoundaries(t *testing.T) {
	root := repoRoot(t)
	internal := filepath.Join(root, "internal")
	var violations []string

	err := filepath.WalkDir(internal, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(internal, path)
		from := strings.Split(filepath.ToSlash(rel), "/")[0] // módulo dono do arquivo

		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if msg := check(from, p); msg != "" {
				violations = append(violations, filepath.ToSlash(filepath.Join("internal", rel))+": "+msg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(violations)
	for _, v := range violations {
		t.Error(v)
	}
}

// check devolve a violação de "from importar p", ou vazio.
func check(from, p string) string {
	if !strings.HasPrefix(p, module+"/") {
		return "" // stdlib ou dependência externa
	}
	rest := strings.TrimPrefix(p, module+"/")
	switch {
	case strings.HasPrefix(rest, "cmd/"), strings.HasPrefix(rest, "spikes/"):
		return "importa " + rest + " (internal/ nunca depende de cmd/ ou spikes/)"
	case !strings.HasPrefix(rest, "internal/"):
		return "" // ex.: migrations
	}
	to := strings.Split(strings.TrimPrefix(rest, "internal/"), "/")[0]
	switch {
	case to == from, shared[to] && to != "archtest":
		if from == "platform" && to == "eventbus" {
			return "platform importa eventbus (infraestrutura base não depende do bus)"
		}
		return ""
	case from == "platform" || from == "eventbus":
		return from + " importa o módulo de negócio " + to
	default:
		return "módulo " + from + " importa o módulo " + to + " (use um port definido em " + from + " e ligue em cmd/regente)"
	}
}

func TestCheckRules(t *testing.T) {
	tests := []struct {
		from, imp string
		bad       bool
	}{
		{"policy", "fmt", false},
		{"policy", "github.com/pressly/goose/v3", false},
		{"policy", module + "/internal/policy/sub", false},
		{"policy", module + "/internal/platform/logging", false},
		{"policy", module + "/internal/eventbus", false},
		{"policy", module + "/migrations", false},
		{"policy", module + "/internal/approvals", true},
		{"runtime", module + "/internal/agents", true},
		{"platform", module + "/internal/audit", true},
		{"platform", module + "/internal/eventbus", true},
		{"eventbus", module + "/internal/runtime", true},
		{"audit", module + "/cmd/regente", true},
		{"audit", module + "/spikes/claudecli", true},
		{"audit", module + "/internal/archtest", true},
	}
	for _, tt := range tests {
		if got := check(tt.from, tt.imp) != ""; got != tt.bad {
			t.Errorf("check(%s, %s) violação=%v, queria %v", tt.from, tt.imp, got, tt.bad)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod não encontrado")
		}
		dir = parent
	}
}
