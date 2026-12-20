package db

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/oekit/logx"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB

func Init(cfg *conf.DatabaseConfig) error {
	var err error
	var dialector gorm.Dialector

	gormConfig := &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	}

	switch cfg.Driver {
	case "mysql":
		dialector = mysql.Open(cfg.DSN())
	case "postgres":
		dialector = postgres.Open(cfg.DSN())
	case "sqlite":
		if cfg.DBName != "" && cfg.DBName != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(cfg.DBName), 0o750); err != nil {
				return fmt.Errorf("create sqlite dir: %w", err)
			}
		}
		dsn := cfg.DBName
		if dsn != ":memory:" {
			dsn = dsn + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
		}
		dialector = sqlite.Open(dsn)
	default:
		return fmt.Errorf("unsupported database driver: %s", cfg.Driver)
	}

	DB, err = gorm.Open(dialector, gormConfig)
	if err != nil {
		return fmt.Errorf("failed to connect database: %w", err)
	}

	if cfg.Driver != "sqlite" {
		sqlDB, err := DB.DB()
		if err != nil {
			return fmt.Errorf("failed to get sql.DB: %w", err)
		}
		sqlDB.SetMaxIdleConns(10)
		sqlDB.SetMaxOpenConns(100)
		sqlDB.SetConnMaxLifetime(time.Hour)
	}

	logx.Info("database connected", "driver", cfg.Driver, "db", cfg.DBName)

	if err := DB.AutoMigrate(
		&model.AuditLog{},
		&model.Router{},
		&model.JobRun{},
		&model.AgentEnrollmentToken{},
		&model.Agent{},
		&model.TelemetrySample{},
		&model.LLMConfig{},
		&model.ChatSession{},
		&model.ChatMessage{},
		&model.TimedClientBlock{},
		&model.WOLDevice{},
		&model.WOLSetting{},
		&model.WOLLog{},
		&model.PortMappingLedger{},
		&model.PortQuota{},
		&model.PortalAnnouncement{},
		&model.PortalSetting{},
		&model.DockerDigestBaseline{},
		&model.AIPendingAction{},
		&model.AIInvocationLog{},
		&model.AIWorkflowRun{},
	); err != nil {
		return fmt.Errorf("auto-migrate: %w", err)
	}

	return nil
}

func Close() error {
	if DB != nil {
		sqlDB, err := DB.DB()
		if err != nil {
			return err
		}
		return sqlDB.Close()
	}
	return nil
}

func GetDB() *gorm.DB {
	return DB
}
