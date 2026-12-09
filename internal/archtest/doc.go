// Package archtest verifica as fronteiras entre módulos (ADR-001): módulos
// de negócio não importam uns aos outros, platform não conhece negócio e
// internal/ não depende de cmd/ nem de spikes/. Só contém testes.
package archtest
