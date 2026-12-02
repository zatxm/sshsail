package main

import (
	"errors"
	"fmt"
	"github.com/ebitengine/purego"
)

// The selected CC Switch database is opened read-only, without loading extensions.
func readSwitchDatabase(file string) ([]providerImport, error) {
	h, release, e := openImportSQLite()
	if e != nil {
		return nil, e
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
		return nil, fmt.Errorf("SQLite %d", rc)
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
	e = query("SELECT 1 FROM sqlite_schema WHERE type='table' AND name='providers' AND upper(sql) NOT LIKE '%VIRTUAL TABLE%'", func(uintptr) error { ok = true; return nil })
	if e != nil || !ok {
		return nil, errors.New("无效的服务商配置")
	}
	var choices []providerImport
	total := 0
	e = query("SELECT app_type,name,settings_config FROM providers LIMIT 513", func(st uintptr) error {
		n := int(length(st, 2))
		total += n
		if total > 8<<20 || len(choices) >= 512 {
			return errors.New("配置文件过大")
		}
		if v, ok := switchCandidate(column(st, 0), column(st, 1), []byte(column(st, 2))); ok {
			choices = append(choices, v)
		}
		return nil
	})
	return choices, e
}
