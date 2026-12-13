//go:build localsqlite

package main

// A minimal database/sql driver over the system libsqlite3 (cgo).
// Only used with `go build -tags localsqlite`, for development on a machine
// that has libsqlite3-dev but can't download Go modules. Production builds
// use modernc.org/sqlite (driver_modernc.go).

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>
static int bind_text(sqlite3_stmt *s, int i, const char *p, int n) {
  return sqlite3_bind_text(s, i, p, n, SQLITE_TRANSIENT);
}
static int bind_blob(sqlite3_stmt *s, int i, const void *p, int n) {
  return sqlite3_bind_blob(s, i, p, n, SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unsafe"
)

const sqliteDriverName = "sqlite"

func init() { sql.Register(sqliteDriverName, &cDriver{}) }

type cDriver struct{}

func (cDriver) Open(dsn string) (driver.Conn, error) {
	path, query, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var db *C.sqlite3
	flags := C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE | C.SQLITE_OPEN_FULLMUTEX
	if rc := C.sqlite3_open_v2(cpath, &db, C.int(flags), nil); rc != C.SQLITE_OK {
		return nil, fmt.Errorf("sqlite open: %s", C.GoString(C.sqlite3_errstr(rc)))
	}
	c := &cConn{db: db}
	vals, _ := url.ParseQuery(query)
	for _, p := range vals["_pragma"] {
		if _, err := c.exec("PRAGMA " + p); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

type cConn struct{ db *C.sqlite3 }

func (c *cConn) err() error { return errors.New(C.GoString(C.sqlite3_errmsg(c.db))) }

func (c *cConn) exec(q string) (driver.Result, error) {
	cq := C.CString(q)
	defer C.free(unsafe.Pointer(cq))
	if rc := C.sqlite3_exec(c.db, cq, nil, nil, nil); rc != C.SQLITE_OK {
		return nil, c.err()
	}
	return cResult{id: int64(C.sqlite3_last_insert_rowid(c.db)), n: int64(C.sqlite3_changes(c.db))}, nil
}

func (c *cConn) Prepare(q string) (driver.Stmt, error) {
	cq := C.CString(q)
	defer C.free(unsafe.Pointer(cq))
	var s *C.sqlite3_stmt
	if rc := C.sqlite3_prepare_v2(c.db, cq, -1, &s, nil); rc != C.SQLITE_OK {
		return nil, c.err()
	}
	return &cStmt{c: c, s: s}, nil
}

// ExecContext runs multi-statement SQL (such as the schema) when there are no args.
func (c *cConn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if len(args) == 0 {
		return c.exec(q)
	}
	return nil, driver.ErrSkip
}

func (c *cConn) Close() error {
	C.sqlite3_close_v2(c.db)
	return nil
}

func (c *cConn) Begin() (driver.Tx, error) {
	if _, err := c.exec("BEGIN"); err != nil {
		return nil, err
	}
	return cTx{c}, nil
}

type cTx struct{ c *cConn }

func (t cTx) Commit() error   { _, err := t.c.exec("COMMIT"); return err }
func (t cTx) Rollback() error { _, err := t.c.exec("ROLLBACK"); return err }

type cResult struct{ id, n int64 }

func (r cResult) LastInsertId() (int64, error) { return r.id, nil }
func (r cResult) RowsAffected() (int64, error) { return r.n, nil }

type cStmt struct {
	c *cConn
	s *C.sqlite3_stmt
}

func (s *cStmt) Close() error  { C.sqlite3_finalize(s.s); return nil }
func (s *cStmt) NumInput() int { return int(C.sqlite3_bind_parameter_count(s.s)) }

func (s *cStmt) bind(args []driver.Value) error {
	C.sqlite3_reset(s.s)
	C.sqlite3_clear_bindings(s.s)
	for i, a := range args {
		n := C.int(i + 1)
		var rc C.int
		switch v := a.(type) {
		case nil:
			rc = C.sqlite3_bind_null(s.s, n)
		case int64:
			rc = C.sqlite3_bind_int64(s.s, n, C.sqlite3_int64(v))
		case float64:
			rc = C.sqlite3_bind_double(s.s, n, C.double(v))
		case bool:
			b := 0
			if v {
				b = 1
			}
			rc = C.sqlite3_bind_int64(s.s, n, C.sqlite3_int64(b))
		case string:
			cs := C.CString(v)
			rc = C.bind_text(s.s, n, cs, C.int(len(v)))
			C.free(unsafe.Pointer(cs))
		case []byte:
			var p unsafe.Pointer
			if len(v) > 0 {
				p = C.CBytes(v)
				defer C.free(p)
			}
			rc = C.bind_blob(s.s, n, p, C.int(len(v)))
		case time.Time:
			str := v.Format(time.RFC3339Nano)
			cs := C.CString(str)
			rc = C.bind_text(s.s, n, cs, C.int(len(str)))
			C.free(unsafe.Pointer(cs))
		default:
			return fmt.Errorf("sqlite: unsupported arg type %T", a)
		}
		if rc != C.SQLITE_OK {
			return s.c.err()
		}
	}
	return nil
}

func (s *cStmt) Exec(args []driver.Value) (driver.Result, error) {
	if err := s.bind(args); err != nil {
		return nil, err
	}
	for {
		rc := C.sqlite3_step(s.s)
		if rc == C.SQLITE_DONE {
			break
		}
		if rc != C.SQLITE_ROW {
			err := s.c.err()
			C.sqlite3_reset(s.s)
			return nil, err
		}
	}
	C.sqlite3_reset(s.s)
	return cResult{id: int64(C.sqlite3_last_insert_rowid(s.c.db)), n: int64(C.sqlite3_changes(s.c.db))}, nil
}

func (s *cStmt) Query(args []driver.Value) (driver.Rows, error) {
	if err := s.bind(args); err != nil {
		return nil, err
	}
	n := int(C.sqlite3_column_count(s.s))
	cols := make([]string, n)
	for i := range cols {
		cols[i] = C.GoString(C.sqlite3_column_name(s.s, C.int(i)))
	}
	return &cRows{s: s, cols: cols}, nil
}

type cRows struct {
	s    *cStmt
	cols []string
}

func (r *cRows) Columns() []string { return r.cols }
func (r *cRows) Close() error      { C.sqlite3_reset(r.s.s); return nil }

func (r *cRows) Next(dest []driver.Value) error {
	rc := C.sqlite3_step(r.s.s)
	if rc == C.SQLITE_DONE {
		return io.EOF
	}
	if rc != C.SQLITE_ROW {
		return r.s.c.err()
	}
	for i := range dest {
		ci := C.int(i)
		switch C.sqlite3_column_type(r.s.s, ci) {
		case C.SQLITE_INTEGER:
			dest[i] = int64(C.sqlite3_column_int64(r.s.s, ci))
		case C.SQLITE_FLOAT:
			dest[i] = float64(C.sqlite3_column_double(r.s.s, ci))
		case C.SQLITE_TEXT:
			p := C.sqlite3_column_text(r.s.s, ci)
			dest[i] = C.GoStringN((*C.char)(unsafe.Pointer(p)), C.sqlite3_column_bytes(r.s.s, ci))
		case C.SQLITE_BLOB:
			p := C.sqlite3_column_blob(r.s.s, ci)
			dest[i] = C.GoBytes(p, C.sqlite3_column_bytes(r.s.s, ci))
		default:
			dest[i] = nil
		}
	}
	return nil
}
