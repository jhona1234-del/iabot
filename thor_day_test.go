package main

import (
	"database/sql"
	"testing"
	"time"
)

func TestThorLogicalDayAt(t *testing.T) {
	loc := time.FixedZone("BRT", -3*3600)
	cases := []struct {
		ts   time.Time
		want string
	}{
		{time.Date(2026, 12, 12, 23, 55, 0, 0, loc), "2026-12-12"},
		{time.Date(2026, 12, 13, 0, 18, 0, 0, loc), "2026-12-12"},
		{time.Date(2026, 12, 13, 4, 59, 59, 0, loc), "2026-12-12"},
		{time.Date(2026, 12, 13, 5, 0, 0, 0, loc), "2026-12-13"},
	}
	for _, tc := range cases {
		if got := thorLogicalDayAt(tc.ts, 5); got != tc.want {
			t.Fatalf("thorLogicalDayAt(%s, 5) = %s, want %s", tc.ts.Format(time.RFC3339), got, tc.want)
		}
	}
}

func TestThorSQLiteLogicalDayCutoffAndRetroactive(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE registros_thor (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			data_hora TEXT NOT NULL,
			tipo TEXT NOT NULL,
			quantidade REAL NOT NULL,
			unidade TEXT NOT NULL,
			observacao TEXT,
			registrado_por TEXT,
			pet TEXT DEFAULT 'Thor'
		);
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	origDB := thorDB
	thorDB = db
	defer func() { thorDB = origDB }()

	settingsMu.Lock()
	origCutoff := settings.PetDayCutoffHour
	origName := settings.PetName
	settings.PetDayCutoffHour = 5
	settings.PetName = "Thor"
	settingsMu.Unlock()
	defer func() {
		settingsMu.Lock()
		settings.PetDayCutoffHour = origCutoff
		settings.PetName = origName
		settingsMu.Unlock()
	}()

	inserts := []struct {
		ts   string
		tipo string
		qtd  float64
		unid string
	}{
		{"2026-12-12 15:22:00", "comida", 26, "g"},
		{"2026-12-13 00:20:00", "comida", 14, "g"},
		{"2026-12-13 04:50:00", "agua", 15, "ml"},
		{"2026-12-13 05:05:00", "comida", 30, "g"},
	}
	for _, ins := range inserts {
		_, err := db.Exec(
			`INSERT INTO registros_thor (data_hora, tipo, quantidade, unidade, observacao, registrado_por, pet) VALUES (?, ?, ?, ?, '', 'Teste', 'Thor')`,
			ins.ts, ins.tipo, ins.qtd, ins.unid,
		)
		if err != nil {
			t.Fatalf("insert %s: %v", ins.ts, err)
		}
	}

	// Retroactive save for 2026-12-11
	if err := saveThorRecordAt("comida", 22, "g", "", "Teste", "2026-12-11"); err != nil {
		t.Fatalf("saveThorRecordAt retroactive: %v", err)
	}

	c12, a12 := getThorDateTotals("2026-12-12")
	if c12 != 40 || a12 != 15 {
		t.Fatalf("2026-12-12 totals = (%v g, %v ml), want (40 g, 15 ml)", c12, a12)
	}
	c13, a13 := getThorDateTotals("2026-12-13")
	if c13 != 30 || a13 != 0 {
		t.Fatalf("2026-12-13 totals = (%v g, %v ml), want (30 g, 0 ml)", c13, a13)
	}
	c11, _ := getThorDateTotals("2026-12-11")
	if c11 != 22 {
		t.Fatalf("2026-12-11 retroactive total = %v g, want 22 g", c11)
	}
}
