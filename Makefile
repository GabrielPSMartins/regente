# Makefile do Regente.
# Ferramentas externas com versão fixa: as mesmas usadas no CI.
GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0

GO      ?= go
BIN_DIR ?= bin
BINARY  ?= $(BIN_DIR)/regente
PKGS    ?= ./...

.DEFAULT_GOAL := help
.PHONY: help fmt lint test build run vuln tools check clean

help: ## Lista os alvos disponíveis
	@grep -hE '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

fmt: ## Formata o código (gofmt + goimports via golangci-lint)
	golangci-lint fmt

lint: ## Roda os linters (inclui gosec, errcheck, revive, gocritic)
	golangci-lint run $(PKGS)

test: ## Testes com race detector (nunca chama o claude real)
	$(GO) test -race -count=1 $(PKGS)

build: ## Compila o binário em bin/
	CGO_ENABLED=0 $(GO) build -trimpath -o $(BINARY) ./cmd/regente

run: build ## Compila e sobe o Hub (regente serve); flags extras via ARGS="..."
	./$(BINARY) serve $(ARGS)

vuln: ## Procura vulnerabilidades conhecidas nas dependências e no código
	govulncheck $(PKGS)

check: lint test vuln build ## O mesmo que o CI roda

tools: ## Instala as ferramentas nas versões fixadas
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	$(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

clean: ## Remove artefatos de build
	rm -rf $(BIN_DIR)
