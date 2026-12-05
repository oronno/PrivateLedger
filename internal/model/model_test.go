package model

import (
	"testing"
	"time"
)

func TestDeriveTransactionType(t *testing.T) {
	tests := []struct {
		name    string
		trnType string
		amount  float64
		want    TransactionType
	}{
		{"explicit debit", "DEBIT", -40.01, TransactionTypeDebit},
		{"explicit credit", "CREDIT", 3480, TransactionTypeCredit},
		{"lowercase debit", "debit", -1, TransactionTypeDebit},
		{"mixed case credit", "Credit", 1, TransactionTypeCredit},
		// Explicit type wins over the amount sign (e.g. reversed entries).
		{"debit label with positive amount", "DEBIT", 10, TransactionTypeDebit},
		{"credit label with negative amount", "CREDIT", -10, TransactionTypeCredit},
		// Other OFX types fall back to the amount sign.
		{"POS negative", "POS", -12.5, TransactionTypeDebit},
		{"PAYMENT negative", "PAYMENT", -100, TransactionTypeDebit},
		{"DEP positive", "DEP", 250, TransactionTypeCredit},
		{"OTHER zero is credit", "OTHER", 0, TransactionTypeCredit},
		{"empty type negative", "", -1, TransactionTypeDebit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DeriveTransactionType(tt.trnType, tt.amount); got != tt.want {
				t.Errorf("DeriveTransactionType(%q, %v) = %v, want %v", tt.trnType, tt.amount, got, tt.want)
			}
		})
	}
}

func TestNewTransaction(t *testing.T) {
	posted := time.Date(2025, 11, 3, 2, 0, 0, 0, time.UTC)
	txn := NewTransaction(7, "DEBIT", "FIT1", posted, -34.81, "NORTHWIND LIFE INS")

	if txn.AccountID != 7 || txn.TrnType != "DEBIT" || txn.FitID != "FIT1" {
		t.Fatalf("identity fields not set: %+v", txn)
	}
	if !txn.DatePosted.Equal(posted) || txn.Amount != -34.81 || txn.TransactionDetails != "NORTHWIND LIFE INS" {
		t.Fatalf("data fields not set: %+v", txn)
	}
	if txn.TransactionType != TransactionTypeDebit {
		t.Errorf("TransactionType = %v, want debit", txn.TransactionType)
	}
	if txn.CategorySource != CategorySourceNone || txn.CategoryID != nil {
		t.Errorf("new transaction should be uncategorized, got source=%v id=%v", txn.CategorySource, txn.CategoryID)
	}
	if !txn.IsUncategorized() {
		t.Error("IsUncategorized() = false for new transaction")
	}
}

func TestTransactionCategoryLifecycle(t *testing.T) {
	txn := NewTransaction(1, "DEBIT", "F", time.Now(), -1, "x")

	txn.SetCategory(42, CategorySourceRule)
	if txn.CategoryID == nil || *txn.CategoryID != 42 || txn.CategorySource != CategorySourceRule {
		t.Fatalf("SetCategory did not apply: id=%v source=%v", txn.CategoryID, txn.CategorySource)
	}
	if txn.IsUncategorized() {
		t.Error("IsUncategorized() = true after SetCategory")
	}

	txn.ClearCategory()
	if txn.CategoryID != nil || txn.CategorySource != CategorySourceNone {
		t.Fatalf("ClearCategory did not reset: id=%v source=%v", txn.CategoryID, txn.CategorySource)
	}

	// A category ID without a source is still treated as uncategorized.
	id := 3
	txn.CategoryID = &id
	if !txn.IsUncategorized() {
		t.Error("IsUncategorized() should be true when source is None even if ID is set")
	}
}

func TestCategoryPatternMatches(t *testing.T) {
	tests := []struct {
		pattern string
		text    string
		want    bool
	}{
		{"zoomride", "ZOOMRIDE/TRIP - ON", true},
		{"ZOOMRIDE/TRIP", "zoomride/trip", true},
		{"payroll", "Contoso Payroll", true},
		// Bank exports pad names with runs of spaces; both sides are normalized.
		{"ironpeak gym msp", "IRONPEAK GYM     MSP", true},
		{"IRONPEAK     GYM", "IRONPEAK GYM MSP", true},
		{"brookside inv tfs", "BROOKSIDE INV\tTFS", true},
		{"pantry plus", "Pantry Plus Groceries - ON", true}, // non-breaking space
		{"  gamestore  ", "PAYPAL *GAMESTORE 5550000001", true},
		{"homebuild", "Contoso Payroll", false},
		{"ironpeakgym", "IRONPEAK GYM MSP", false},
		{"zoomride/trip", "ZOOMRIDE *TRIP HELP.EXAMPLE.COM", false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+"|"+tt.text, func(t *testing.T) {
			p := NewCategoryPattern(tt.pattern, 1)
			if got := p.Matches(tt.text); got != tt.want {
				t.Errorf("Matches(%q) with pattern %q = %v, want %v", tt.text, tt.pattern, got, tt.want)
			}
		})
	}
}

func TestCategoryTypeConversions(t *testing.T) {
	for _, ct := range []CategoryType{CategoryTypeGeneral, CategoryTypeExpense, CategoryTypeIncome, CategoryTypeInvestment} {
		if got := CategoryTypeFromString(ct.String()); got != ct {
			t.Errorf("round trip %v -> %q -> %v", ct, ct.String(), got)
		}
	}
	if got := CategoryType(99).String(); got != "General" {
		t.Errorf("unknown CategoryType.String() = %q, want General", got)
	}
	if got := CategoryTypeFromString("nonsense"); got != CategoryTypeGeneral {
		t.Errorf("CategoryTypeFromString(nonsense) = %v, want General", got)
	}
}

func TestCategorySourceString(t *testing.T) {
	cases := map[CategorySource]string{
		CategorySourceNone:   "None",
		CategorySourceRule:   "Rule",
		CategorySourceManual: "Manual",
		CategorySource(9):    "None",
	}
	for cs, want := range cases {
		if got := cs.String(); got != want {
			t.Errorf("CategorySource(%d).String() = %q, want %q", cs, got, want)
		}
	}
}
