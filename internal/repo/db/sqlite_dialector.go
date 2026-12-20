package db

import (
	"database/sql"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	_ "modernc.org/sqlite"
)

// sqliteDialector adapts modernc.org/sqlite to gorm.Dialector so the entire binary
// shares a single pure-Go "sqlite" driver with goagent-runtime and ikuai-agent.
type sqliteDialector struct {
	DSN        string
	DriverName string
	Conn       gorm.ConnPool
}

func OpenSQLite(dsn string) gorm.Dialector {
	return &sqliteDialector{DSN: dsn, DriverName: "sqlite"}
}

func (d *sqliteDialector) Name() string { return "sqlite" }

func (d *sqliteDialector) Initialize(db *gorm.DB) (err error) {
	if d.DriverName == "" {
		d.DriverName = "sqlite"
	}
	if d.Conn != nil {
		db.ConnPool = d.Conn
	} else {
		sqlDB, openErr := sql.Open(d.DriverName, d.DSN)
		if openErr != nil {
			return openErr
		}
		if isSQLiteMemory(d.DSN) {
			sqlDB.SetMaxOpenConns(1)
		}
		db.ConnPool = sqlDB
	}

	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		CreateClauses:        []string{"INSERT", "VALUES", "ON CONFLICT"},
		UpdateClauses:        []string{"UPDATE", "SET", "WHERE", "RETURNING"},
		DeleteClauses:        []string{"DELETE", "FROM", "WHERE", "RETURNING"},
		LastInsertIDReversed: true,
	})
	return nil
}

type sqliteMigrator struct {
	migrator.Migrator
}

func (m sqliteMigrator) Run(value interface{}) error {
	if stmts, ok := value.(string); ok {
		for _, stmt := range strings.Split(stmts, ";") {
			s := strings.TrimSpace(stmt)
			if s == "" {
				continue
			}
			if err := m.DB.Exec(s).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *sqliteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return sqliteMigrator{
		Migrator: migrator.Migrator{
			Config: migrator.Config{
				DB:                          db,
				Dialector:                   d,
				CreateIndexAfterCreateTable: true,
			},
		},
	}
}

func (d *sqliteDialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "numeric"
	case schema.Int, schema.Uint:
		return "integer"
	case schema.Float:
		return "real"
	case schema.String:
		return "text"
	case schema.Time:
		return "datetime"
	case schema.Bytes:
		return "blob"
	default:
		return string(field.DataType)
	}
}

func (d *sqliteDialector) DefaultValueOf(field *schema.Field) clause.Expression {
	if field.AutoIncrement {
		return clause.Expr{SQL: "NULL"}
	}
	return clause.Expr{SQL: "DEFAULT"}
}

func (d *sqliteDialector) BindVarTo(writer clause.Writer, stmt *gorm.Statement, v interface{}) {
	_ = writer.WriteByte('?')
}

func (d *sqliteDialector) QuoteTo(writer clause.Writer, str string) {
	var (
		underQuoted, selfQuoted bool
		continuousBacktick      int8
		shiftDelimiter          int8
	)
	for _, v := range []byte(str) {
		switch v {
		case '`':
			continuousBacktick++
			if continuousBacktick == 2 {
				_, _ = writer.WriteString("``")
				continuousBacktick = 0
			}
		case '.':
			if continuousBacktick > 0 || !selfQuoted {
				shiftDelimiter = 0
				if continuousBacktick > 0 {
					_ = writer.WriteByte('`')
					continuousBacktick = 0
				}
				_ = writer.WriteByte('.')
				continue
			}
			_ = writer.WriteByte(v)
		default:
			if shiftDelimiter-continuousBacktick <= 0 && !underQuoted {
				_ = writer.WriteByte('`')
				underQuoted = true
				if selfQuoted = continuousBacktick > 0; selfQuoted {
					continuousBacktick--
				}
			}
			for ; continuousBacktick > 0; continuousBacktick-- {
				_ = writer.WriteByte('`')
			}
			_ = writer.WriteByte(v)
		}
		shiftDelimiter++
	}
	if continuousBacktick > 0 && !selfQuoted {
		_, _ = writer.WriteString("``")
	}
	if underQuoted {
		_ = writer.WriteByte('`')
	}
}

func (d *sqliteDialector) Explain(sqlStr string, vars ...interface{}) string {
	return logger.ExplainSQL(sqlStr, nil, `"`, vars...)
}

func isSQLiteMemory(dsn string) bool {
	return strings.TrimSpace(dsn) == ":memory:"
}
