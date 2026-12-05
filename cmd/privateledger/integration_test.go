package main

// End-to-end integration tests: the real router (newApp), real embedded
// templates/static files and a real SQLite file, driven over HTTP the way the
// browser UI drives it, using the anonymized bank statements in testdata/fixtures.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/oronno/privateledger/internal/config"
	"github.com/oronno/privateledger/internal/testutil"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// ---------------------------------------------------------------- harness

type app struct {
	t   *testing.T
	srv *httptest.Server
}

func startApp(t *testing.T, startOfMonth int) *app {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.StartOfMonth = startOfMonth
	srv := httptest.NewServer(newApp(testutil.NewDB(t), cfg, "test-version"))
	t.Cleanup(srv.Close)
	return &app{t: t, srv: srv}
}

type resp struct {
	code int
	body []byte
	loc  string
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %s: %v", r.body, err)
	}
}

func (a *app) send(req *http.Request) resp {
	a.t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, body: b, loc: res.Header.Get("Location")}
}

func (a *app) call(method, path string, body any) resp {
	a.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, a.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.send(req)
}

// must performs a request and fails the test unless the status matches; the
// decoded JSON body is written to out when out is non-nil.
func (a *app) must(code int, method, path string, body, out any) resp {
	a.t.Helper()
	r := a.call(method, path, body)
	if r.code != code {
		a.t.Fatalf("%s %s = %d, want %d: %s", method, path, r.code, code, r.body)
	}
	if out != nil {
		r.json(a.t, out)
	}
	return r
}

// importStatement mirrors the import page: create a batch, upload the file with
// the batch id, and return the import result.
func (a *app) importStatement(fixture string, accountID int) (importResult, int) {
	a.t.Helper()
	var batch struct {
		ID int `json:"import_batch_id"`
	}
	a.must(201, "POST", "/api/import/history", map[string]any{"file_name": fixture, "account_id": accountID}, &batch)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("account_id", fmt.Sprint(accountID))
	_ = mw.WriteField("batch_id", fmt.Sprint(batch.ID))
	fw, _ := mw.CreateFormFile("file", fixture)
	_, _ = fw.Write(testutil.ReadFixture(a.t, fixture))
	mw.Close()

	req, _ := http.NewRequest("POST", a.srv.URL+"/api/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	r := a.send(req)
	if r.code != 200 {
		a.t.Fatalf("import %s = %d: %s", fixture, r.code, r.body)
	}
	var res importResult
	r.json(a.t, &res)
	return res, batch.ID
}

type importResult struct {
	Total       int `json:"total_transactions"`
	Imported    int `json:"imported_count"`
	Duplicates  int `json:"duplicate_count"`
	Categorized int `json:"categorized_count"`
	Errors      int `json:"error_count"`
}

type txn struct {
	ID             int     `json:"transaction_id"`
	AccountID      int     `json:"account_id"`
	BatchID        *int    `json:"import_batch_id"`
	Amount         float64 `json:"amount"`
	Details        string  `json:"transaction_details"`
	Type           int     `json:"transaction_type"`
	CategoryID     *int    `json:"category_id"`
	CategorySource int     `json:"category_source"`
	CategoryName   *string `json:"category_name"`
	AccountName    *string `json:"account_name"`
}

func (a *app) transactions(query string) []txn {
	a.t.Helper()
	var out []txn
	a.must(200, "GET", "/api/transactions?"+query, nil, &out)
	return out
}

func (a *app) createCategory(name string, typ int, patterns ...string) int {
	a.t.Helper()
	var c struct {
		ID int `json:"category_id"`
	}
	a.must(201, "POST", "/api/categories", map[string]any{"name": name, "category_type": typ, "patterns": patterns}, &c)
	return c.ID
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.005 }

const (
	general    = 1
	expense    = 2
	income     = 3
	investment = 4
)

// ---------------------------------------------------------------- tests

// TestUserJourney walks through onboarding, importing both statements,
// automatic and manual categorization, insights, page rendering and cleanup.
func TestUserJourney(t *testing.T) {
	a := startApp(t, 1)

	// --- First launch: no categories yet, so the dashboard redirects to onboarding.
	if r := a.call("GET", "/", nil); r.code != http.StatusFound || r.loc != "/onboarding" {
		t.Fatalf("GET / on fresh install = %d -> %q, want 302 -> /onboarding", r.code, r.loc)
	}
	if r := a.call("GET", "/onboarding", nil); r.code != 200 || !bytes.Contains(r.body, []byte("</html>")) {
		t.Fatalf("onboarding page = %d", r.code)
	}

	// --- Onboarding: accounts + categories with patterns.
	var accts struct {
		Created []struct {
			AccountID int `json:"account_id"`
		}
	}
	a.must(201, "POST", "/api/accounts", map[string]any{"names": []string{"Chequing", "Visa"}}, &accts)
	chq, visa := accts.Created[0].AccountID, accts.Created[1].AccountID

	salary := a.createCategory("Salary", income, "contoso payroll")
	a.createCategory("Fitness", expense, "ironpeak gym msp") // relies on whitespace normalization
	car := a.createCategory("Car", expense, "autoco")
	transport := a.createCategory("Transport", expense, "zoomride", "hopcab", "transit card")
	a.createCategory("Investing", investment, "brookside inv", "robo invest")

	if r := a.call("GET", "/onboarding", nil); r.code != http.StatusFound || r.loc != "/" {
		t.Fatalf("onboarding after setup = %d -> %q, want redirect to /", r.code, r.loc)
	}

	// --- Import the chequing statement.
	res, chqBatch := a.importStatement(testutil.ChequingFixture, chq)
	// payroll 4 + gym 4 + autoco 2 + brookside 4 + robo invest 2
	if res != (importResult{Total: 46, Imported: 46, Duplicates: 0, Categorized: 16}) {
		t.Fatalf("chequing import = %+v", res)
	}

	// --- Import the credit card statement.
	res, _ = a.importStatement(testutil.CreditCardFixture, visa)
	// zoomride 9 + hopcab 1 + transit card 2 + autoco 1
	if res != (importResult{Total: 39, Imported: 39, Duplicates: 0, Categorized: 13}) {
		t.Fatalf("credit card import = %+v", res)
	}

	// --- Re-importing the same statement is fully deduplicated.
	res, dupBatch := a.importStatement(testutil.ChequingFixture, chq)
	if res != (importResult{Total: 46, Imported: 0, Duplicates: 46, Categorized: 0}) {
		t.Fatalf("re-import = %+v", res)
	}

	// --- Import history reflects all three uploads with stats written back.
	var history []struct {
		ID         int    `json:"import_batch_id"`
		Account    string `json:"account_name"`
		Imported   *int   `json:"imported_transactions"`
		Duplicates *int   `json:"duplicate_transactions"`
		AutoCat    *int   `json:"total_auto_categorized"`
	}
	a.must(200, "GET", "/api/import/history", nil, &history)
	if len(history) != 3 {
		t.Fatalf("history entries = %d, want 3", len(history))
	}
	for _, h := range history {
		if h.ID == dupBatch && (*h.Imported != 0 || *h.Duplicates != 46) {
			t.Errorf("duplicate batch stats = %d/%d", *h.Imported, *h.Duplicates)
		}
		if h.ID == chqBatch && (*h.Imported != 46 || *h.AutoCat != 16 || h.Account != "Chequing") {
			t.Errorf("chequing batch = %+v", h)
		}
	}
	// --- Transactions can be listed per import batch (used by "View Transactions").
	inBatch := a.transactions(fmt.Sprintf("batch_id=%d", chqBatch))
	if len(inBatch) != 46 {
		t.Errorf("transactions in chequing batch = %d, want 46", len(inBatch))
	}
	for _, x := range inBatch {
		if x.BatchID == nil || *x.BatchID != chqBatch || x.AccountID != chq {
			t.Fatalf("transaction %d from wrong batch/account: %+v", x.ID, x)
		}
	}
	// The fully-duplicated re-import inserted nothing.
	if got := a.transactions(fmt.Sprintf("batch_id=%d", dupBatch)); len(got) != 0 {
		t.Errorf("transactions in duplicate batch = %d, want 0", len(got))
	}

	// --- Transaction API filters over the combined data.
	if all := a.transactions(""); len(all) != 85 {
		t.Fatalf("total transactions = %d, want 85", len(all))
	}
	if got := a.transactions(fmt.Sprintf("account_id=%d", visa)); len(got) != 39 {
		t.Errorf("visa transactions = %d, want 39", len(got))
	}
	if got := a.transactions(fmt.Sprintf("category_id=%d", transport)); len(got) != 12 {
		t.Errorf("transport transactions = %d, want 12", len(got))
	}
	if got := a.transactions(fmt.Sprintf("category_type=%d", investment)); len(got) != 6 {
		t.Errorf("investment-type transactions = %d, want 6", len(got))
	}
	if got := a.transactions("uncategorized=true"); len(got) != 85-29 {
		t.Errorf("uncategorized = %d, want 56", len(got))
	}
	// The chequing statement posts 4 transactions on Dec 1; the range must include them.
	dec1 := a.transactions(fmt.Sprintf("account_id=%d&start_date=2025-12-01&end_date=2025-12-01", chq))
	if len(dec1) != 4 {
		t.Errorf("chequing transactions on 2025-12-01 = %d, want 4", len(dec1))
	}
	page1 := a.transactions("limit=10")
	page2 := a.transactions("limit=10&offset=10")
	if len(page1) != 10 || len(page2) != 10 || page1[9].ID == page2[0].ID {
		t.Errorf("pagination broken: %d/%d", len(page1), len(page2))
	}
	if got := a.transactions(fmt.Sprintf("category_id=%d", salary)); len(got) != 4 || got[0].Type != 2 || got[0].CategorySource != 1 ||
		got[0].CategoryName == nil || *got[0].CategoryName != "Salary" || got[0].AccountName == nil || *got[0].AccountName != "Chequing" {
		t.Errorf("salary transactions = %+v", got)
	}

	// --- Manual categorization of a card payment, then a rule for the rest.
	cardPayments := a.createCategory("Card Payment", general)
	var payments []txn
	for _, x := range a.transactions(fmt.Sprintf("account_id=%d&uncategorized=true", visa)) {
		if strings.HasPrefix(x.Details, "PAYMENT - THANK YOU") {
			payments = append(payments, x)
		}
	}
	if len(payments) != 2 {
		t.Fatalf("card payments found = %d, want 2", len(payments))
	}
	var patched txn
	a.must(200, "PATCH", fmt.Sprintf("/api/transactions/%d/category", payments[0].ID), map[string]any{"category_id": cardPayments}, &patched)
	if patched.CategoryID == nil || *patched.CategoryID != cardPayments || patched.CategorySource != 2 {
		t.Fatalf("manual categorization = %+v", patched)
	}
	a.must(201, "POST", fmt.Sprintf("/api/categories/%d/patterns", cardPayments), map[string]string{"pattern_name": "payment - thank you"}, nil)
	got := a.transactions(fmt.Sprintf("category_id=%d", cardPayments))
	if len(got) != 2 {
		t.Fatalf("card payment category = %d, want 2 (1 manual + 1 rule)", len(got))
	}
	sources := map[int]int{}
	for _, x := range got {
		sources[x.CategorySource]++
	}
	if sources[1] != 1 || sources[2] != 1 {
		t.Errorf("sources = %v, want one rule and one manual", sources)
	}

	// A conflicting (overlapping) pattern is rejected.
	if r := a.call("POST", fmt.Sprintf("/api/categories/%d/patterns", car), map[string]string{"pattern_name": "ZoomRide/Trip"}); r.code != http.StatusConflict {
		t.Errorf("overlapping pattern = %d, want 409", r.code)
	}

	// Manually moving an auto-categorized transaction is never undone by rules.
	zoom := a.transactions(fmt.Sprintf("category_id=%d", transport))[0]
	a.must(200, "PATCH", fmt.Sprintf("/api/transactions/%d/category", zoom.ID), map[string]any{"category_id": car}, nil)
	var rc struct {
		Processed   int `json:"processed_count"`
		Categorized int `json:"categorized_count"`
	}
	a.must(200, "POST", "/api/categories/recategorize", nil, &rc)
	if rc.Categorized != 0 {
		t.Errorf("recategorize changed %d transactions, want 0", rc.Categorized)
	}
	var after txn
	a.must(200, "GET", fmt.Sprintf("/api/transactions/%d", zoom.ID), nil, &after)
	if *after.CategoryID != car || after.CategorySource != 2 {
		t.Errorf("manual override lost: %+v", after)
	}
	// Moving it back to the original category keeps it manual.
	a.must(200, "PATCH", fmt.Sprintf("/api/transactions/%d/category", zoom.ID), map[string]any{"category_id": transport}, nil)

	// Clearing a category puts the transaction back in the uncategorized pool.
	a.must(200, "PATCH", fmt.Sprintf("/api/transactions/%d/category", payments[0].ID), map[string]any{"category_id": nil}, &patched)
	if patched.CategoryID != nil || patched.CategorySource != 0 {
		t.Errorf("cleared transaction = %+v", patched)
	}

	// --- Insights.
	var dash struct {
		CurrentMonth struct {
			Period struct {
				Label string `json:"label"`
			} `json:"period"`
			TransactionCount int `json:"transaction_count"`
			Breakdown        []struct {
				Name  string  `json:"category_name"`
				Total float64 `json:"total_amount"`
			} `json:"category_breakdown"`
		} `json:"current_month"`
		Expense struct {
			Total     float64 `json:"total_amount"`
			Direction string  `json:"change_direction"`
		} `json:"expense_summary"`
		Income struct {
			Total     float64 `json:"total_amount"`
			Direction string  `json:"change_direction"`
		} `json:"income_summary"`
		Investment struct {
			Total float64 `json:"total_amount"`
		} `json:"investment_summary"`
		AccountCount       int `json:"account_count"`
		CategoryCount      int `json:"category_count"`
		UncategorizedCount int `json:"uncategorized_count"`
	}
	a.must(200, "GET", "/api/insights/dashboard", nil, &dash)
	if dash.CurrentMonth.Period.Label != "2025-12" || dash.CurrentMonth.TransactionCount != 52 {
		t.Errorf("dashboard month = %s with %d txns, want 2025-12 with 52", dash.CurrentMonth.Period.Label, dash.CurrentMonth.TransactionCount)
	}
	if dash.AccountCount != 2 || dash.CategoryCount != 6 || dash.UncategorizedCount != 85-29-1 {
		t.Errorf("dashboard counts = accounts %d, categories %d, uncategorized %d", dash.AccountCount, dash.CategoryCount, dash.UncategorizedCount)
	}
	// Dec expenses: car 601.23 + transport (zoomride 90.44 + transit 43.50 + hopcab 8.53) + gym 58.96
	if !near(dash.Expense.Total, 802.66) || dash.Expense.Direction != "up" {
		t.Errorf("expense summary = %+v, want 802.66 up", dash.Expense)
	}
	if !near(dash.Income.Total, 6090) || dash.Income.Direction != "down" {
		t.Errorf("income summary = %+v, want 6090 down", dash.Income)
	}
	// brookside 348 + robo invest 8.70
	if !near(dash.Investment.Total, 356.70) {
		t.Errorf("investment total = %.2f, want 356.70", dash.Investment.Total)
	}
	if b := dash.CurrentMonth.Breakdown; len(b) != 3 || b[0].Name != "Car" || b[1].Name != "Transport" || b[2].Name != "Fitness" {
		t.Errorf("breakdown = %+v", b)
	}

	var nov struct {
		Count  int     `json:"transaction_count"`
		Income float64 `json:"total_income"`
	}
	a.must(200, "GET", "/api/insights/monthly?year=2025&month=11", nil, &nov)
	if nov.Count != 33 || !near(nov.Income, 7743.33) {
		t.Errorf("Nov summary = %+v", nov)
	}

	// --- Every HTML page renders completely with real data.
	for _, path := range []string{
		"/",
		"/accounts",
		"/categories",
		"/transactions",
		fmt.Sprintf("/transactions?account_id=%d&category_id=%d&start_date=2025-12-01&end_date=2025-12-31", visa, transport),
		fmt.Sprintf("/transactions?batch_id=%d", chqBatch),
		"/transactions?uncategorized=true&category_type=2",
		"/import",
		"/how-to-download",
		"/about",
	} {
		r := a.call("GET", path, nil)
		if r.code != 200 || !bytes.Contains(r.body, []byte("</html>")) {
			t.Errorf("GET %s = %d (complete page: %v)", path, r.code, bytes.Contains(r.body, []byte("</html>")))
		}
	}
	if r := a.call("GET", "/", nil); !bytes.Contains(r.body, []byte("Transport")) || !bytes.Contains(r.body, []byte("test-version")) {
		t.Error("dashboard should list expense categories and the version")
	}
	if r := a.call("GET", "/categories", nil); !bytes.Contains(r.body, []byte("ironpeak gym msp")) {
		t.Error("categories page should list patterns")
	}
	if r := a.call("GET", "/transactions", nil); !bytes.Contains(r.body, []byte("Contoso Payroll")) {
		t.Error("transactions page should list transactions")
	}
	for _, asset := range []string{"/static/css/app.css", "/static/js/app.js"} {
		if r := a.call("GET", asset, nil); r.code != 200 || len(r.body) == 0 {
			t.Errorf("GET %s = %d", asset, r.code)
		}
	}

	// --- Deleting a category un-categorizes its transactions (rule and manual).
	a.must(200, "DELETE", fmt.Sprintf("/api/categories/%d", transport), nil, nil)
	for _, x := range a.transactions(fmt.Sprintf("account_id=%d", visa)) {
		if x.CategoryID != nil && *x.CategoryID == transport {
			t.Fatalf("transaction %d still references deleted category", x.ID)
		}
	}
	if got := a.transactions("uncategorized=true"); len(got) != 85-29-1+12 {
		t.Errorf("uncategorized after category delete = %d, want 67", len(got))
	}
	var cats []struct {
		ID       int   `json:"category_id"`
		Patterns []any `json:"patterns"`
	}
	a.must(200, "GET", "/api/categories", nil, &cats)
	if len(cats) != 5 {
		t.Errorf("categories after delete = %d, want 5", len(cats))
	}

	// --- Deleting an account removes its transactions and import history,
	// regardless of which pooled DB connection serves the request.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.call("GET", "/api/transactions?limit=5", nil) }()
	}
	wg.Wait()
	a.must(200, "DELETE", fmt.Sprintf("/api/accounts/%d", chq), nil, nil)
	if got := a.transactions(""); len(got) != 39 {
		t.Errorf("transactions after deleting chequing = %d, want 39", len(got))
	}
	a.must(200, "GET", "/api/import/history", nil, &history)
	if len(history) != 1 {
		t.Errorf("import history after deleting chequing = %d, want 1", len(history))
	}
}

// TestCustomStartOfMonth verifies pay-cycle aligned months (start_of_month=19)
// end-to-end through the API.
func TestCustomStartOfMonth(t *testing.T) {
	a := startApp(t, 19)
	var accts struct {
		Created []struct {
			AccountID int `json:"account_id"`
		}
	}
	a.must(201, "POST", "/api/accounts", map[string]any{"names": []string{"Chequing", "Visa"}}, &accts)
	a.importStatement(testutil.ChequingFixture, accts.Created[0].AccountID)
	a.importStatement(testutil.CreditCardFixture, accts.Created[1].AccountID)

	// Counts per pay-cycle month, computed independently from the fixtures:
	// chequing 12/24/10 and card 2/36/1.
	for month, want := range map[int]int{10: 14, 11: 60, 12: 11} {
		var s struct {
			Period struct {
				Start string `json:"start_date"`
				End   string `json:"end_date"`
			} `json:"period"`
			Count int `json:"transaction_count"`
		}
		a.must(200, "GET", fmt.Sprintf("/api/insights/monthly?year=2025&month=%d", month), nil, &s)
		if s.Count != want {
			t.Errorf("2025-%02d count = %d, want %d", month, s.Count, want)
		}
		if !strings.Contains(s.Period.Start, fmt.Sprintf("2025-%02d-19", month)) {
			t.Errorf("2025-%02d period starts %s, want day 19", month, s.Period.Start)
		}
	}

	var dash struct {
		CurrentMonth struct {
			Period struct {
				Label string `json:"label"`
				End   string `json:"end_date"`
			} `json:"period"`
		} `json:"current_month"`
	}
	a.must(200, "GET", "/api/insights/dashboard", nil, &dash)
	// Most recent transaction is 2025-12-31, inside Dec 19 - Jan 18.
	if dash.CurrentMonth.Period.Label != "2025-12" || !strings.HasPrefix(dash.CurrentMonth.Period.End, "2026-01-18") {
		t.Errorf("dashboard period = %+v", dash.CurrentMonth.Period)
	}
}
