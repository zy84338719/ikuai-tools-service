package db

import (
	"path/filepath"
	"testing"

	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

func TestSQLiteInitIsIdempotentAcrossRestarts(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ikuai.db")
	cfg := &conf.DatabaseConfig{Driver: "sqlite", DBName: dbPath}

	// 1. First boot creates all tables.
	if err := Init(cfg); err != nil {
		t.Fatalf("first Init failed: %v", err)
	}
	if err := DB.Create(&model.AuditLog{Actor: "admin", Method: "POST", Path: "/api/v1/test", Status: 200}).Error; err != nil {
		t.Fatalf("insert audit log: %v", err)
	}
	if err := Close(); err != nil {
		t.Fatalf("close first db: %v", err)
	}

	// 2. Second boot against the same SQLite file (pod restart on existing PVC) must succeed cleanly.
	if err := Init(cfg); err != nil {
		t.Fatalf("second Init (restart against existing DB) failed: %v", err)
	}
	defer func() { _ = Close() }()

	if !DB.Migrator().HasTable(&model.AuditLog{}) {
		t.Fatal("expected HasTable(audit_logs) to return true")
	}
	if !DB.Migrator().HasColumn(&model.AuditLog{}, "actor") {
		t.Fatal("expected HasColumn(audit_logs, actor) to return true")
	}
	var count int64
	if err := DB.Model(&model.AuditLog{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected preserved audit log row, got count=%d err=%v", count, err)
	}
}
