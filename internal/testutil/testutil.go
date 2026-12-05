// Package testutil provides shared helpers for PrivateLedger tests:
// throwaway SQLite databases, anonymized OFX fixtures and quiet logging.
package testutil

import (
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/oronno/privateledger/internal/database"
)

// Anonymized fixture files in <repo>/testdata/fixtures.
// They are derived from real bank exports with all personal data replaced,
// but keep each bank's formatting quirks.
const (
	// ChequingFixture is an SGML multi-line bank statement (NAME only, no MEMO),
	// 46 transactions between 2025-11-03 and 2025-12-31.
	ChequingFixture = "chequing-nov-dec-2025.ofx"
	// CreditCardFixture is a single-line SGML credit card statement (NAME + MEMO),
	// 39 transactions between 2025-11-18 and 2025-12-21.
	CreditCardFixture = "credit-card-dec-2025.ofx"
)

func init() {
	// Keep test output readable: the app logs heavily at Info level.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// RepoRoot returns the absolute path of the repository root.
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// FixturePath returns the absolute path to a file in testdata/fixtures.
func FixturePath(t testing.TB, name string) string {
	t.Helper()
	p := filepath.Join(RepoRoot(), "testdata", "fixtures", name)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("fixture %s not found: %v", name, err)
	}
	return p
}

// OpenFixture opens a fixture for reading; it is closed automatically.
func OpenFixture(t testing.TB, name string) *os.File {
	t.Helper()
	f, err := os.Open(FixturePath(t, name))
	if err != nil {
		t.Fatalf("open fixture %s: %v", name, err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// ReadFixture returns the full contents of a fixture.
func ReadFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(FixturePath(t, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// NewDB opens a fresh, migrated SQLite database in a temp directory.
// A file (not :memory:) is used because database/sql pools connections and
// each in-memory connection would otherwise see its own empty database.
func NewDB(t testing.TB) *sql.DB {
	t.Helper()
	db, err := database.Open(database.Config{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// IntPtr returns a pointer to v.
func IntPtr(v int) *int { return &v }

// StrPtr returns a pointer to v.
func StrPtr(v string) *string { return &v }
