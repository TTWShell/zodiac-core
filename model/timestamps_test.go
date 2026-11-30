package model_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/TTWShell/zodiac-core/model"
)

func TestTimestampsPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ZODIAC_TEST_DB_URL"))
	if dsn == "" {
		t.Skip("set ZODIAC_TEST_DB_URL to run the PostgreSQL test")
	}
	created := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	now := created
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{NowFunc: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()

	type record struct {
		ID   int64
		Name string
		model.Timestamps
	}
	if err := tx.Exec("SET LOCAL search_path TO pg_temp").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Migrator().CreateTable(&record{}); err != nil {
		t.Fatal(err)
	}
	row := record{Name: "first"}
	if err := tx.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	checkStored := func(updated time.Time) {
		t.Helper()
		var stored record
		if err := tx.First(&stored, row.ID).Error; err != nil {
			t.Fatal(err)
		}
		if !stored.CreatedAt.Equal(created) || !stored.UpdatedAt.Equal(updated) {
			t.Fatalf("stored timestamps = (%v, %v), want (%v, %v)", stored.CreatedAt, stored.UpdatedAt, created, updated)
		}
	}
	checkStored(created)
	now = created.Add(time.Hour)
	if err := tx.Model(&row).Update("name", "second").Error; err != nil {
		t.Fatal(err)
	}
	checkStored(now)
}
