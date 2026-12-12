package store

import (
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func openRawRows(t *testing.T, values ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE t(v TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for _, value := range values {
		if _, err := db.Exec(`INSERT INTO t(v) VALUES (?)`, value); err != nil {
			t.Fatalf("insert %q: %v", value, err)
		}
	}
	return db
}

func TestCollectRows(t *testing.T) {
	db := openRawRows(t, "a", "b")
	rows, err := db.Query(`SELECT v FROM t ORDER BY v`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	got, err := collectRows(rows, scanString)
	if err != nil {
		t.Fatalf("collectRows: %v", err)
	}
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("rows = %v, want [a b]", got)
	}
	if rows.Next() {
		t.Fatal("collectRows left the result set open")
	}

	empty, err := collectRows(mustQuery(t, db, `SELECT v FROM t WHERE 0`), scanString)
	if err != nil {
		t.Fatalf("collectRows(empty): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty rows = %v, want none", empty)
	}
}

func TestCollectRowsPropagatesScanError(t *testing.T) {
	db := openRawRows(t, "a")
	rows := mustQuery(t, db, `SELECT v, v FROM t`)
	_, err := collectRows(rows, func(scanner interface{ Scan(...any) error }) (string, error) {
		var value string
		err := scanner.Scan(&value)
		return value, err
	})
	if err == nil {
		t.Fatal("collectRows hid a scan error")
	}
	if !strings.Contains(err.Error(), "destination arguments") {
		t.Fatalf("scan error = %v", err)
	}
}

func mustQuery(t *testing.T, db *sql.DB, query string) *sql.Rows {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return rows
}
