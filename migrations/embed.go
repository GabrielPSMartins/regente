// Package migrations embute as migrações SQL (goose) no binário.
// Arquivos: NNNNN_descricao.sql, com seções "-- +goose Up" e "-- +goose Down".
package migrations

import "embed"

// FS contém os arquivos .sql desta pasta. É somente leitura: não é estado mutável.
//
//go:embed *.sql
var FS embed.FS
