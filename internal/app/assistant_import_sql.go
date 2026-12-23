package app

import (
	"errors"
	"fmt"
	"github.com/ebitengine/purego"
)

// The selected CC Switch database is opened read-only, without loading extensions.
func readSwitchDatabase(file string) ([]providerImport, error) {
	var choices []providerImport
	total := 0
	e := readImportTable(file, "providers", "SELECT app_type,name,settings_config FROM providers LIMIT 513", func(column func(int32) string, length func(int32) int32) error {
		n := int(length(2))
		total += n
		if total > 8<<20 || len(choices) >= 512 {
			return errors.New("配置文件过大")
		}
		if v, ok := switchCandidate(column(0), column(1), []byte(column(2))); ok {
			choices = append(choices, v)
		}
		return nil
	})
	return choices, e
}

// Only fixed table names and queries supplied by the built-in importers are allowed.
func readImportTable(file, table, statement string, read func(func(int32) string, func(int32) int32) error) error {
	h, release, e := openImportSQLite()
	if e != nil {
		return e
	}
	defer release()
	var open func(string, *uintptr, int32, uintptr) int32
	var closeDB, step, finalize func(uintptr) int32
	var prepare func(uintptr, string, int32, *uintptr, uintptr) int32
	var column func(uintptr, int32) string
	var length func(uintptr, int32) int32
	var limit func(uintptr, int32, int32) int32
	purego.RegisterLibFunc(&open, h, "sqlite3_open_v2")
	purego.RegisterLibFunc(&closeDB, h, "sqlite3_close")
	purego.RegisterLibFunc(&step, h, "sqlite3_step")
	purego.RegisterLibFunc(&prepare, h, "sqlite3_prepare_v2")
	purego.RegisterLibFunc(&finalize, h, "sqlite3_finalize")
	purego.RegisterLibFunc(&column, h, "sqlite3_column_text")
	purego.RegisterLibFunc(&length, h, "sqlite3_column_bytes")
	purego.RegisterLibFunc(&limit, h, "sqlite3_limit")
	var db uintptr
	rc := open(file, &db, 1, 0)
	if db != 0 {
		defer closeDB(db)
	}
	if rc != 0 {
		return fmt.Errorf("SQLite %d", rc)
	}
	limit(db, 0, 2<<20)
	query := func(sql string, read func(uintptr) error) error {
		var st uintptr
		if rc := prepare(db, sql, -1, &st, 0); rc != 0 {
			return fmt.Errorf("SQLite %d", rc)
		}
		defer finalize(st)
		for {
			switch n := step(st); n {
			case 101:
				return nil
			case 100:
				if e := read(st); e != nil {
					return e
				}
			default:
				return fmt.Errorf("SQLite %d", n)
			}
		}
	}
	ok := false
	e = query("SELECT 1 FROM sqlite_schema WHERE type='table' AND name='"+table+"' AND upper(sql) NOT LIKE '%VIRTUAL TABLE%'", func(uintptr) error { ok = true; return nil })
	if e != nil || !ok {
		if table == "providers" {
			return errors.New("无效的服务商配置")
		}
		return errHostFile
	}

	return query(statement, func(st uintptr) error {
		return read(func(i int32) string { return column(st, i) }, func(i int32) int32 { return length(st, i) })
	})
}
