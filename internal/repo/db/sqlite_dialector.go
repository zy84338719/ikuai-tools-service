package db

import (
	"database/sql"
	"fmt"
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

func (m sqliteMigrator) HasTable(value interface{}) bool {
	var count int64
	m.RunWithValue(value, func(stmt *gorm.Statement) error {
		return m.DB.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", stmt.Table).Row().Scan(&count)
	})
	return count > 0
}

func (m sqliteMigrator) GetTables() ([]string, error) {
	var tables []string
	err := m.DB.Raw("SELECT name FROM sqlite_master WHERE type='table'").Scan(&tables).Error
	return tables, err
}

func (m sqliteMigrator) DropTable(values ...interface{}) error {
	values = m.ReorderModels(values, false)
	tx := m.DB.Session(&gorm.Session{})
	for i := len(values) - 1; i >= 0; i-- {
		if err := m.RunWithValue(values[i], func(stmt *gorm.Statement) error {
			return tx.Exec("DROP TABLE IF EXISTS ?", clause.Table{Name: stmt.Table}).Error
		}); err != nil {
			return err
		}
	}
	return nil
}

func (m sqliteMigrator) CurrentDatabase() (name string) {
	var seq interface{}
	var file interface{}
	_ = m.DB.Raw("PRAGMA database_list").Row().Scan(&seq, &name, &file)
	return name
}

func (m sqliteMigrator) ColumnTypes(value interface{}) ([]gorm.ColumnType, error) {
	columnTypes := make([]gorm.ColumnType, 0)
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		type pragmaCol struct {
			CID       int
			Name      string
			Type      string
			NotNull   int
			DfltValue sql.NullString
			PK        int
		}
		var cols []pragmaCol
		if err := m.DB.Raw("SELECT * FROM PRAGMA_table_info(?)", stmt.Table).Scan(&cols).Error; err != nil {
			return err
		}
		for _, c := range cols {
			rawType := strings.TrimSpace(c.Type)
			baseType := strings.ToUpper(rawType)
			if idx := strings.IndexAny(baseType, "( "); idx > 0 {
				baseType = baseType[:idx]
			}
			dflt := sql.NullString{}
			if c.DfltValue.Valid {
				v := strings.Trim(strings.TrimSpace(c.DfltValue.String), "'\"")
				if !strings.EqualFold(v, "null") {
					dflt = sql.NullString{String: v, Valid: true}
				}
			}
			colType := migrator.ColumnType{
				NameValue:          sql.NullString{String: c.Name, Valid: true},
				ColumnTypeValue:    sql.NullString{String: rawType, Valid: rawType != ""},
				DataTypeValue:      sql.NullString{String: baseType, Valid: baseType != ""},
				PrimaryKeyValue:    sql.NullBool{Bool: c.PK > 0, Valid: true},
				AutoIncrementValue: sql.NullBool{Bool: c.PK > 0 && baseType == "INTEGER", Valid: true},
				NullableValue:      sql.NullBool{Bool: c.NotNull == 0, Valid: true},
				DefaultValueValue:  dflt,
			}
			columnTypes = append(columnTypes, colType)
		}
		return nil
	})
	return columnTypes, err
}

func (m sqliteMigrator) HasColumn(value interface{}, name string) bool {
	if name == "" {
		return false
	}
	if types, err := m.ColumnTypes(value); err == nil {
		for _, ct := range types {
			if strings.EqualFold(ct.Name(), name) {
				return true
			}
		}
	}
	return false
}

func (m sqliteMigrator) HasIndex(value interface{}, name string) bool {
	var count int64
	m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}
		if name == "" {
			return nil
		}
		return m.DB.Raw("SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name=? AND name=?", stmt.Table, name).Row().Scan(&count)
	})
	return count > 0
}

func (m sqliteMigrator) CreateIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return fmt.Errorf("failed to create index with name %v", name)
		}
		idx := stmt.Schema.LookIndex(name)
		if idx == nil {
			return fmt.Errorf("failed to create index with name %v", name)
		}
		opts := m.Migrator.BuildIndexOptions(idx.Fields, stmt)
		values := []interface{}{clause.Column{Name: idx.Name}, clause.Table{Name: stmt.Table}, opts}
		createSQL := "CREATE "
		if idx.Class != "" {
			createSQL += idx.Class + " "
		}
		createSQL += "INDEX ?"
		if idx.Type != "" {
			createSQL += " USING " + idx.Type
		}
		createSQL += " ON ??"
		if idx.Where != "" {
			createSQL += " WHERE " + idx.Where
		}
		return m.DB.Exec(createSQL, values...).Error
	})
}

func (m sqliteMigrator) DropIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}
		return m.DB.Exec("DROP INDEX ?", clause.Column{Name: name}).Error
	})
}

func (m sqliteMigrator) HasConstraint(value interface{}, name string) bool {
	var count int64
	m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if c, _ := m.GuessConstraintInterfaceAndTable(stmt, name); c != nil {
				name = c.GetName()
			}
		}
		return m.DB.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=? AND sql LIKE ?", stmt.Table, "%CONSTRAINT "+name+"%").Row().Scan(&count)
	})
	return count > 0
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
