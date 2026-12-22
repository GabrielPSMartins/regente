package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/budget"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/migrations"
)

func TestRejectedRateLimitFillsTheRightWindow(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	five, seven := time.Now().Add(time.Hour).UTC(), time.Now().Add(72*time.Hour).UTC()
	for name, tc := range map[string]struct {
		resets             time.Time
		wantFive, wantWeek float64
	}{"5 h": {five, 1, 0.4}, "7 dias": {seven, 0.3, 1}} {
		t.Run(name, func(t *testing.T) {
			svc := budget.NewService(budget.NewSQLiteRepository(d), nil, nil, 0.9, slog.New(slog.DiscardHandler))
			b := budgetForRuntime{svc}
			b.ObserveRateLimit("u1", runtime.RateLimit{Status: "rejected", FiveHour: 0.3, SevenDay: 0.4,
				ResetsAt: tc.resets, FiveHourResetsAt: five, SevenDayResetsAt: seven})
			r, err := svc.Report(ctx, "u1", "")
			if err != nil || r.Windows == nil || r.Windows.FiveHour.Used != tc.wantFive || r.Windows.SevenDay.Used != tc.wantWeek {
				t.Fatalf("%+v %v", r.Windows, err)
			}
			if err := b.CheckStart(ctx, "u1", "a1"); err != runtime.ErrUsageWindow { //nolint:errorlint // o adapter devolve o próprio sentinela
				t.Fatalf("CheckStart: %v", err)
			}
		})
	}
}
