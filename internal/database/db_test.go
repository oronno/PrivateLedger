package database

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func openTemp(t *testing.T) (string, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(Config{Path: path})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return path, func() { Close(db) }
}

func TestOpenCreatesSchema(t *testing.T) {
	db, err := Open(Config{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer Close(db)

	for _, table := range []string{"account", "import_batch", "ledger_transaction", "category", "category_pattern"} {
		var name string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Errorf("table %s missing: %v", table, err)
		}
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	path, closeFirst := openTemp(t)

	// Seed some data, close, and reopen: migrations must not fail or wipe data.
	db, err := Open(Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO account (name) VALUES ('Chequing')`); err != nil {
		t.Fatal(err)
	}
	Close(db)
	closeFirst()

	db, err = Open(Config{Path: path})
	if err != nil {
		t.Fatalf("re-Open() error = %v", err)
	}
	defer Close(db)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM account`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("data lost after reopen: n=%d err=%v", n, err)
	}
}

func TestSchemaConstraints(t *testing.T) {
	db, err := Open(Config{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO account (account_id, name) VALUES (1, 'A')`)

	insertTxn := `INSERT INTO ledger_transaction (account_id, trn_type, fit_id, date_posted, amount, transaction_type, category_source)
	              VALUES (?, ?, ?, ?, ?, ?, ?)`
	mustExec(insertTxn, 1, "DEBIT", "F1", "2025-12-01 02:00:00", -1.0, 1, 0)

	t.Run("dedup composite key", func(t *testing.T) {
		_, err := db.Exec(insertTxn, 1, "DEBIT", "F1", "2025-12-01 02:00:00", -99.0, 1, 0)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") {
			t.Fatalf("expected UNIQUE violation, got %v", err)
		}
		// Any differing key column is a different transaction.
		mustExec(insertTxn, 1, "CREDIT", "F1", "2025-12-01 02:00:00", 1.0, 2, 0)
		mustExec(insertTxn, 1, "DEBIT", "F2", "2025-12-01 02:00:00", -1.0, 1, 0)
		mustExec(insertTxn, 1, "DEBIT", "F1", "2025-12-02 02:00:00", -1.0, 1, 0)
	})

	t.Run("category_source check", func(t *testing.T) {
		if _, err := db.Exec(insertTxn, 1, "DEBIT", "BAD", "2025-12-01", -1.0, 1, 3); err == nil {
			t.Fatal("expected CHECK violation for category_source=3")
		}
	})

	t.Run("category_type check", func(t *testing.T) {
		if _, err := db.Exec(`INSERT INTO category (name, category_type) VALUES ('X', 5)`); err == nil {
			t.Fatal("expected CHECK violation for category_type=5")
		}
	})

	t.Run("unique names", func(t *testing.T) {
		if _, err := db.Exec(`INSERT INTO account (name) VALUES ('A')`); err == nil {
			t.Error("expected UNIQUE violation on account.name")
		}
		mustExec(`INSERT INTO category (category_id, name) VALUES (1, 'Food')`)
		mustExec(`INSERT INTO category_pattern (pattern_name, category_id) VALUES ('grocer', 1)`)
		if _, err := db.Exec(`INSERT INTO category_pattern (pattern_name, category_id) VALUES ('grocer', 1)`); err == nil {
			t.Error("expected UNIQUE violation on category_pattern.pattern_name")
		}
	})
}

// Foreign keys must be enforced on every pooled connection, not only on the
// one that happened to run "PRAGMA foreign_keys = ON" during Open.
func TestForeignKeysEnabledOnEveryConnection(t *testing.T) {
	db, err := Open(Config{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)

	ctx := context.Background()
	// Hold several distinct connections open at once so the pool must create new ones.
	for i := 0; i < 3; i++ {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()

		var on int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil {
			t.Fatal(err)
		}
		if on != 1 {
			t.Errorf("connection %d: foreign_keys = %d, want 1", i, on)
		}
	}
}
