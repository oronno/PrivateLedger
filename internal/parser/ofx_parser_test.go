package parser_test

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/oronno/privateledger/internal/model"
	"github.com/oronno/privateledger/internal/parser"
	"github.com/oronno/privateledger/internal/testutil"
)

func sumAmounts(txns []*model.Transaction, typ model.TransactionType) float64 {
	var s float64
	for _, t := range txns {
		if t.TransactionType == typ {
			s += t.Amount
		}
	}
	return math.Round(s*100) / 100
}

func countType(txns []*model.Transaction, typ model.TransactionType) int {
	n := 0
	for _, t := range txns {
		if t.TransactionType == typ {
			n++
		}
	}
	return n
}

func TestParseChequingFixture(t *testing.T) {
	p := parser.NewOFXParser()
	res, err := p.ParseOFXFile(testutil.OpenFixture(t, testutil.ChequingFixture), 5)
	if err != nil {
		t.Fatalf("ParseOFXFile() error = %v", err)
	}

	if got := len(res.Transactions); got != 46 {
		t.Fatalf("transaction count = %d, want 46", got)
	}
	if res.AccountType != "CHECKING" || res.BankID != "000000001" || res.AccountID != "0000001" || res.Currency != "CAD" {
		t.Errorf("metadata = type:%q bank:%q acct:%q cur:%q", res.AccountType, res.BankID, res.AccountID, res.Currency)
	}
	// DTSTART is date-only ("20251103"), DTEND carries a time + "[-5:EST]" zone.
	if res.StartDate == nil || res.StartDate.Format("2006-01-02") != "2025-11-03" {
		t.Errorf("StartDate = %v, want 2025-11-03", res.StartDate)
	}
	if res.EndDate == nil || res.EndDate.Format("2006-01-02") != "2025-12-31" {
		t.Errorf("EndDate = %v, want 2025-12-31", res.EndDate)
	}

	if c, d := countType(res.Transactions, model.TransactionTypeCredit), countType(res.Transactions, model.TransactionTypeDebit); c != 8 || d != 38 {
		t.Errorf("credits/debits = %d/%d, want 8/38", c, d)
	}
	if got := sumAmounts(res.Transactions, model.TransactionTypeCredit); got != 13179.55 {
		t.Errorf("credit sum = %.2f, want 13179.55", got)
	}
	if got := sumAmounts(res.Transactions, model.TransactionTypeDebit); got != -19943.94 {
		t.Errorf("debit sum = %.2f, want -19943.94", got)
	}

	first := res.Transactions[0]
	if first.AccountID != 5 {
		t.Errorf("AccountID = %d, want 5 (passed through)", first.AccountID)
	}
	if first.TrnType != "DEBIT" || first.Amount != -34.81 || first.FitID != "90000000000000001" {
		t.Errorf("first txn = %+v", first)
	}
	// Bank-padded spacing is preserved verbatim; normalization happens at match time.
	if first.TransactionDetails != "NORTHWIND LIFE   INS" {
		t.Errorf("first details = %q", first.TransactionDetails)
	}
	wantPosted := time.Date(2025, 11, 3, 2, 0, 0, 0, time.FixedZone("EST", -5*3600))
	if !first.DatePosted.Equal(wantPosted) {
		t.Errorf("first DatePosted = %v, want %v", first.DatePosted, wantPosted)
	}

	// Integer amounts without decimals ("3045") must parse.
	var found bool
	for _, txn := range res.Transactions {
		if txn.TransactionDetails == "Contoso Payroll" && txn.Amount == 3045 {
			found = true
			if txn.TransactionType != model.TransactionTypeCredit {
				t.Errorf("payroll should be credit, got %v", txn.TransactionType)
			}
		}
	}
	if !found {
		t.Error("integer TRNAMT 3045 payroll transaction not parsed")
	}

	// FITIDs within a statement are unique.
	seen := map[string]bool{}
	for _, txn := range res.Transactions {
		if seen[txn.FitID] {
			t.Errorf("duplicate FITID %s", txn.FitID)
		}
		seen[txn.FitID] = true
	}
}

func TestParseCreditCardFixture(t *testing.T) {
	p := parser.NewOFXParser()
	res, err := p.ParseOFXFile(testutil.OpenFixture(t, testutil.CreditCardFixture), 9)
	if err != nil {
		t.Fatalf("ParseOFXFile() error = %v", err)
	}

	if got := len(res.Transactions); got != 39 {
		t.Fatalf("transaction count = %d, want 39", got)
	}
	if res.AccountType != "CREDITCARD" || res.AccountID != "4111111111111111" || res.Currency != "CAD" {
		t.Errorf("metadata = type:%q acct:%q cur:%q", res.AccountType, res.AccountID, res.Currency)
	}
	if res.BankID != "" {
		t.Errorf("credit card statements have no BANKID, got %q", res.BankID)
	}
	if c, d := countType(res.Transactions, model.TransactionTypeCredit), countType(res.Transactions, model.TransactionTypeDebit); c != 4 || d != 35 {
		t.Errorf("credits/debits = %d/%d, want 4/35", c, d)
	}
	if got := sumAmounts(res.Transactions, model.TransactionTypeCredit); got != 2891.85 {
		t.Errorf("credit sum = %.2f, want 2891.85", got)
	}
	if got := sumAmounts(res.Transactions, model.TransactionTypeDebit); got != -2167.36 {
		t.Errorf("debit sum = %.2f, want -2167.36", got)
	}

	details := map[string]bool{}
	for _, txn := range res.Transactions {
		details[txn.TransactionDetails] = true
	}
	// NAME + MEMO merging, with leading/trailing whitespace trimmed on each part.
	for _, want := range []string{
		"ZOOMRIDE/TRIP - ON",            // NAME has trailing space, MEMO leading space
		"ZOOMRIDE/TRIP",                 // NAME only (no MEMO tag)
		"COMFORT AIR - ON",              // NAME has leading space
		"STREAMFLIX *Premium",           // trailing space, no MEMO
		"Harbor GENERAL INSURANCE - QC", // both spacing variants collapse to the same text
		"PAYPAL *GAMESTORE 5550000001 - 5550000001 ON",
		"PAYMENT - THANK YOU / PAI EMENT - MERCI - EMENT - MERCI",
	} {
		if !details[want] {
			t.Errorf("expected merged details %q not found", want)
		}
	}
	if len(details) != 27 {
		t.Errorf("distinct details = %d, want 27", len(details))
	}
}

// ofxDoc builds a minimal SGML bank statement around the given STMTTRN blocks.
func ofxDoc(stmtTrns string) string {
	return `OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE

<OFX>
<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20251201120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>
<BANKMSGSRSV1><STMTTRNRS><TRNUID>1<STATUS><CODE>0<SEVERITY>INFO</STATUS>
<STMTRS><CURDEF>CAD<BANKACCTFROM><BANKID>1<ACCTID>2<ACCTTYPE>SAVINGS</BANKACCTFROM>
<BANKTRANLIST><DTSTART>20251201<DTEND>20251231
` + stmtTrns + `
</BANKTRANLIST>
<LEDGERBAL><BALAMT>0<DTASOF>20251231</LEDGERBAL>
</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
}

func stmtTrn(trnType, posted, amt, fitID, extra string) string {
	return fmt.Sprintf("<STMTTRN><TRNTYPE>%s<DTPOSTED>%s<TRNAMT>%s<FITID>%s%s</STMTTRN>\n", trnType, posted, amt, fitID, extra)
}

func TestMergeDetailsEdgeCases(t *testing.T) {
	doc := ofxDoc(
		stmtTrn("DEBIT", "20251201", "-1.00", "A", "<NAME>SAME TEXT<MEMO>SAME TEXT") +
			stmtTrn("DEBIT", "20251202", "-2.00", "B", "<MEMO>Memo only") +
			stmtTrn("DEBIT", "20251203", "-3.00", "C", "") +
			stmtTrn("CREDIT", "20251204", "4.00", "D", "<NAME>Fish &amp; Chips") +
			stmtTrn("POS", "20251205120000.000[-5]", "-5.00", "E", "<NAME>Point of sale"),
	)
	res, err := parser.NewOFXParser().ParseOFXFile(strings.NewReader(doc), 1)
	if err != nil {
		t.Fatalf("ParseOFXFile() error = %v", err)
	}
	if len(res.Transactions) != 5 {
		t.Fatalf("got %d transactions, want 5", len(res.Transactions))
	}
	if res.AccountType != "SAVINGS" {
		t.Errorf("AccountType = %q, want SAVINGS", res.AccountType)
	}

	want := []string{
		"SAME TEXT",     // memo identical to name is not repeated
		"Memo only",     // memo alone is used
		"Transaction C", // FITID fallback when neither NAME nor MEMO
		"Fish & Chips",  // XML entities decoded
		"Point of sale", // other types still parsed
	}
	for i, w := range want {
		if got := res.Transactions[i].TransactionDetails; got != w {
			t.Errorf("txn %d details = %q, want %q", i, got, w)
		}
	}

	pos := res.Transactions[4]
	if pos.TrnType != "POS" || pos.TransactionType != model.TransactionTypeDebit {
		t.Errorf("POS txn: trnType=%q type=%v, want POS/debit", pos.TrnType, pos.TransactionType)
	}
	// "20251205120000.000[-5]" — fractional seconds + bare offset format.
	if got := pos.DatePosted.UTC().Format(time.DateTime); got != "2025-12-05 17:00:00" {
		t.Errorf("POS DatePosted UTC = %s, want 2025-12-05 17:00:00", got)
	}
}

func TestParseOFXFileErrors(t *testing.T) {
	p := parser.NewOFXParser()

	t.Run("garbage input", func(t *testing.T) {
		if _, err := p.ParseOFXFile(strings.NewReader("this is not an OFX file"), 1); err == nil {
			t.Fatal("expected parse error")
		}
	})
	t.Run("empty input", func(t *testing.T) {
		if _, err := p.ParseOFXFile(bytes.NewReader(nil), 1); err == nil {
			t.Fatal("expected parse error")
		}
	})
	t.Run("statement without transactions", func(t *testing.T) {
		_, err := p.ParseOFXFile(strings.NewReader(ofxDoc("")), 1)
		if err == nil || !strings.Contains(err.Error(), "no transactions") {
			t.Fatalf("expected 'no transactions' error, got %v", err)
		}
	})
}

func TestValidateOFXFile(t *testing.T) {
	p := parser.NewOFXParser()
	for _, name := range []string{testutil.ChequingFixture, testutil.CreditCardFixture} {
		if err := p.ValidateOFXFile(testutil.OpenFixture(t, name)); err != nil {
			t.Errorf("ValidateOFXFile(%s) error = %v", name, err)
		}
	}
	if err := p.ValidateOFXFile(strings.NewReader("<html>nope</html>")); err == nil {
		t.Error("expected validation error for non-OFX content")
	}
}
