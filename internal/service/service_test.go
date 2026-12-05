package service_test

import (
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/oronno/privateledger/internal/config"
	"github.com/oronno/privateledger/internal/model"
	"github.com/oronno/privateledger/internal/parser"
	"github.com/oronno/privateledger/internal/repository"
	"github.com/oronno/privateledger/internal/service"
	. "github.com/oronno/privateledger/internal/testutil"
)

// env wires the real service stack against a throwaway database.
type env struct {
	cfg         *config.Config
	accounts    *repository.AccountRepository
	cats        *repository.CategoryRepository
	patterns    *repository.CategoryPatternRepository
	txns        *repository.TransactionRepository
	batches     *repository.ImportBatchRepository
	categorizer *service.Categorizer
	importer    *service.ImportService
	insights    *service.InsightsService
}

func newEnv(t *testing.T, startOfMonth int) *env {
	t.Helper()
	db := NewDB(t)
	cfg := config.DefaultConfig()
	cfg.StartOfMonth = startOfMonth

	e := &env{
		cfg:      cfg,
		accounts: repository.NewAccountRepository(db),
		cats:     repository.NewCategoryRepository(db),
		patterns: repository.NewCategoryPatternRepository(db),
		txns:     repository.NewTransactionRepository(db),
		batches:  repository.NewImportBatchRepository(db),
	}
	e.categorizer = service.NewCategorizer(e.patterns, e.txns)
	e.importer = service.NewImportService(parser.NewOFXParser(), e.txns, e.accounts, e.categorizer, e.batches)
	e.insights = service.NewInsightsService(e.txns, e.cats, cfg)
	return e
}

func (e *env) account(t *testing.T, name string) int {
	t.Helper()
	a := model.NewAccount(name)
	if err := e.accounts.Create(a); err != nil {
		t.Fatal(err)
	}
	return a.AccountID
}

// category creates a category with patterns (without triggering recategorization).
func (e *env) category(t *testing.T, name string, ct model.CategoryType, patterns ...string) int {
	t.Helper()
	c := model.NewCategory(name, ct, nil, nil)
	if err := e.cats.Create(c); err != nil {
		t.Fatal(err)
	}
	for _, p := range patterns {
		if err := e.patterns.Create(model.NewCategoryPattern(p, c.CategoryID)); err != nil {
			t.Fatal(err)
		}
	}
	return c.CategoryID
}

func (e *env) importFixture(t *testing.T, fixture string, accountID int, batchID *int) *service.ImportResult {
	t.Helper()
	res, err := e.importer.ImportOFX(OpenFixture(t, fixture), accountID, batchID)
	if err != nil {
		t.Fatalf("ImportOFX(%s) error = %v", fixture, err)
	}
	return res
}

func (e *env) txnsInCategory(t *testing.T, categoryID int) []*model.Transaction {
	t.Helper()
	list, err := e.txns.List(repository.TransactionFilter{CategoryID: &categoryID})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func approx(a, b float64) bool { return math.Abs(a-b) < 0.005 }

// Standard categories used across the fixture-driven tests. Pattern hits in the
// fixtures (checked independently of the app code):
//   - "contoso payroll" : 4 chequing credits (Nov 6960.00, Dec 6090.00)
//   - "ironpeak gym msp": 4 chequing debits, matched only thanks to space normalization
//   - "brookside inv"   : 4 chequing debits (Nov -348, Dec -348)
//   - "autoco"          : 2 chequing (Nov -398.78, Dec -435.09) + 1 card (Dec -166.14)
//   - "zoomride"        : 9 card debits (Nov 3 = -29.65, Dec 6 = -90.44)
type stdCategories struct{ salary, fitness, investing, car, transport int }

func (e *env) standardCategories(t *testing.T) stdCategories {
	return stdCategories{
		salary:    e.category(t, "Salary", model.CategoryTypeIncome, "contoso payroll"),
		fitness:   e.category(t, "Fitness", model.CategoryTypeExpense, "ironpeak gym msp"),
		investing: e.category(t, "Investing", model.CategoryTypeInvestment, "brookside inv"),
		car:       e.category(t, "Car", model.CategoryTypeExpense, "autoco"),
		transport: e.category(t, "Transport", model.CategoryTypeExpense, "zoomride"),
	}
}

// ---------------------------------------------------------------- Import

func TestImportChequingFixtureWithCategorization(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "Chequing")
	cats := e.standardCategories(t)
	if err := e.categorizer.LoadPatterns(); err != nil {
		t.Fatal(err)
	}

	batch := &model.ImportBatch{FileName: "chequing.ofx", AccountID: acct}
	if err := e.batches.Create(batch); err != nil {
		t.Fatal(err)
	}
	res := e.importFixture(t, ChequingFixture, acct, &batch.ImportBatchID)

	// 4 payroll + 4 gym + 4 brookside + 2 autoco
	if res.TotalTransactions != 46 || res.ImportedCount != 46 || res.DuplicateCount != 0 || res.CategorizedCount != 14 || res.ErrorCount != 0 {
		t.Fatalf("ImportResult = total:%d imported:%d dup:%d cat:%d err:%d %v",
			res.TotalTransactions, res.ImportedCount, res.DuplicateCount, res.CategorizedCount, res.ErrorCount, res.Errors)
	}
	if len(res.Transactions) != 46 {
		t.Errorf("result should echo %d imported transactions, got %d", 46, len(res.Transactions))
	}

	for name, want := range map[int]int{cats.salary: 4, cats.fitness: 4, cats.investing: 4, cats.car: 2, cats.transport: 0} {
		got := e.txnsInCategory(t, name)
		if len(got) != want {
			t.Errorf("category %d: %d transactions, want %d", name, len(got), want)
		}
		for _, txn := range got {
			if txn.CategorySource != model.CategorySourceRule {
				t.Errorf("auto-categorized txn %d has source %v, want Rule", txn.TransactionID, txn.CategorySource)
			}
		}
	}
	if n, _ := e.txns.CountUncategorized(); n != 32 {
		t.Errorf("uncategorized = %d, want 32", n)
	}

	// Batch statistics are written back.
	b, _ := e.batches.GetByID(batch.ImportBatchID)
	if b.ImportedTransactions == nil || *b.ImportedTransactions != 46 || *b.DuplicateTransactions != 0 || *b.TotalAutoCategorized != 14 {
		t.Errorf("batch stats = %+v", b)
	}
	inBatch, _ := e.txns.List(repository.TransactionFilter{BatchID: &batch.ImportBatchID})
	if len(inBatch) != 46 {
		t.Errorf("transactions linked to batch = %d, want 46", len(inBatch))
	}
}

func TestReimportIsFullyDeduplicatedAndPreservesManualCategories(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "Visa")
	misc := e.category(t, "Misc", model.CategoryTypeExpense)

	first := e.importFixture(t, CreditCardFixture, acct, nil)
	if first.ImportedCount != 39 {
		t.Fatalf("first import imported %d, want 39", first.ImportedCount)
	}

	// The user manually categorizes a transaction, then adds a pattern that
	// would match it, then re-imports the same statement.
	target := first.Transactions[0] // "ZOOMRIDE/TRIP - ON"
	if err := e.txns.UpdateCategory(target.TransactionID, &misc, model.CategorySourceManual); err != nil {
		t.Fatal(err)
	}
	e.category(t, "Transport", model.CategoryTypeExpense, "zoomride")
	if err := e.categorizer.LoadPatterns(); err != nil {
		t.Fatal(err)
	}

	second := e.importFixture(t, CreditCardFixture, acct, nil)
	if second.ImportedCount != 0 || second.DuplicateCount != 39 || second.CategorizedCount != 0 {
		t.Fatalf("re-import = imported:%d dup:%d cat:%d, want 0/39/0", second.ImportedCount, second.DuplicateCount, second.CategorizedCount)
	}

	got, _ := e.txns.GetByID(target.TransactionID)
	if got.CategoryID == nil || *got.CategoryID != misc || got.CategorySource != model.CategorySourceManual {
		t.Errorf("manual category was overwritten: %+v", got)
	}
	all, _ := e.txns.List(repository.TransactionFilter{})
	if len(all) != 39 {
		t.Errorf("row count after re-import = %d, want 39", len(all))
	}
}

func TestImportSameFileIntoDifferentAccountsIsNotADuplicate(t *testing.T) {
	e := newEnv(t, 1)
	a := e.account(t, "A")
	b := e.account(t, "B")

	if r := e.importFixture(t, ChequingFixture, a, nil); r.ImportedCount != 46 {
		t.Fatalf("account A imported %d", r.ImportedCount)
	}
	if r := e.importFixture(t, ChequingFixture, b, nil); r.ImportedCount != 46 || r.DuplicateCount != 0 {
		t.Fatalf("account B imported %d dup %d; dedup must be scoped per account", r.ImportedCount, r.DuplicateCount)
	}
}

func TestImportErrors(t *testing.T) {
	e := newEnv(t, 1)

	if _, err := e.importer.ImportOFX(OpenFixture(t, ChequingFixture), 999, nil); err == nil {
		t.Error("import into unknown account should fail")
	}

	acct := e.account(t, "A")
	if _, err := e.importer.ImportOFX(stringsReader("definitely not ofx"), acct, nil); err == nil {
		t.Error("import of invalid content should fail")
	}
	if all, _ := e.txns.List(repository.TransactionFilter{}); len(all) != 0 {
		t.Errorf("failed imports must not insert rows, found %d", len(all))
	}

	if err := e.importer.ValidateOFX(OpenFixture(t, CreditCardFixture)); err != nil {
		t.Errorf("ValidateOFX(valid) = %v", err)
	}
	if err := e.importer.ValidateOFX(stringsReader("nope")); err == nil {
		t.Error("ValidateOFX(invalid) should fail")
	}
}

// ---------------------------------------------------------------- Categorizer

func TestCategorizerRules(t *testing.T) {
	e := newEnv(t, 1)
	groceries := e.category(t, "Groceries", model.CategoryTypeExpense, "groceries")
	pantry := e.category(t, "Pantry", model.CategoryTypeExpense, "pantry")
	if err := e.categorizer.LoadPatterns(); err != nil {
		t.Fatal(err)
	}

	t.Run("first matching pattern wins (patterns load in name order)", func(t *testing.T) {
		txn := model.NewTransaction(1, "DEBIT", "1", time.Now(), -17.4, "Pantry Plus Groceries - ON")
		if !e.categorizer.Categorize(txn) {
			t.Fatal("expected a match")
		}
		if *txn.CategoryID != groceries || txn.CategorySource != model.CategorySourceRule {
			t.Errorf("got category %d source %v, want %d (\"groceries\" sorts before \"pantry\")", *txn.CategoryID, txn.CategorySource, groceries)
		}
	})

	t.Run("manual categories are never overridden", func(t *testing.T) {
		txn := model.NewTransaction(1, "DEBIT", "2", time.Now(), -1, "Pantry Plus Groceries")
		txn.SetCategory(pantry, model.CategorySourceManual)
		if e.categorizer.Categorize(txn) {
			t.Error("Categorize returned true for manual transaction")
		}
		if *txn.CategoryID != pantry || txn.CategorySource != model.CategorySourceManual {
			t.Errorf("manual category changed to %d/%v", *txn.CategoryID, txn.CategorySource)
		}
	})

	t.Run("no match leaves transaction untouched", func(t *testing.T) {
		txn := model.NewTransaction(1, "DEBIT", "3", time.Now(), -1, "CINEMAWORLD - MOVIE")
		if e.categorizer.Categorize(txn) || !txn.IsUncategorized() {
			t.Errorf("unexpected categorization: %+v", txn)
		}
	})

	t.Run("patterns are not seen until LoadPatterns", func(t *testing.T) {
		e.category(t, "Movies", model.CategoryTypeExpense, "cinemaworld")
		txn := model.NewTransaction(1, "DEBIT", "4", time.Now(), -1, "CINEMAWORLD - MOVIE")
		if e.categorizer.Categorize(txn) {
			t.Fatal("new pattern used before reload")
		}
		if err := e.categorizer.LoadPatterns(); err != nil {
			t.Fatal(err)
		}
		if !e.categorizer.Categorize(txn) {
			t.Error("pattern not used after reload")
		}
	})
}

func TestRecategorizeAllOnlyTouchesUncategorized(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "Visa")
	misc := e.category(t, "Misc", model.CategoryTypeExpense)
	imported := e.importFixture(t, CreditCardFixture, acct, nil).Transactions

	// One ZOOMRIDE transaction is manually categorized before rules exist.
	manual := imported[0]
	if err := e.txns.UpdateCategory(manual.TransactionID, &misc, model.CategorySourceManual); err != nil {
		t.Fatal(err)
	}

	transport := e.category(t, "Transport", model.CategoryTypeExpense, "zoomride", "hopcab")
	insurance := e.category(t, "Insurance", model.CategoryTypeExpense, "general insurance")

	res, err := e.categorizer.RecategorizeAll()
	if err != nil {
		t.Fatal(err)
	}
	// 38 uncategorized: 8 zoomride (1 is manual) + 1 hopcab + 3 insurance
	if res.ProcessedCount != 38 || res.CategorizedCount != 12 {
		t.Errorf("RecategorizeAll = %+v, want processed 38, categorized 12", res)
	}
	if n := len(e.txnsInCategory(t, transport)); n != 9 {
		t.Errorf("transport = %d, want 9", n)
	}
	if n := len(e.txnsInCategory(t, insurance)); n != 3 {
		t.Errorf("insurance = %d, want 3", n)
	}
	got, _ := e.txns.GetByID(manual.TransactionID)
	if *got.CategoryID != misc || got.CategorySource != model.CategorySourceManual {
		t.Errorf("manual transaction was recategorized: %+v", got)
	}

	// Running again is a no-op for already-categorized rows.
	res, _ = e.categorizer.RecategorizeAll()
	if res.ProcessedCount != 26 || res.CategorizedCount != 0 {
		t.Errorf("second RecategorizeAll = %+v, want processed 26, categorized 0", res)
	}
}

func TestRecategorizeByCategoryOnlyAssignsThatCategory(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "Visa")
	e.importFixture(t, CreditCardFixture, acct, nil)

	transport := e.category(t, "Transport", model.CategoryTypeExpense, "zoomride")
	gadgets := e.category(t, "Gadgets", model.CategoryTypeExpense, "gadget")

	res, err := e.categorizer.RecategorizeByCategory(gadgets)
	if err != nil {
		t.Fatal(err)
	}
	if res.ProcessedCount != 39 || res.CategorizedCount != 2 {
		t.Errorf("RecategorizeByCategory = %+v, want processed 39, categorized 2", res)
	}
	if n := len(e.txnsInCategory(t, gadgets)); n != 2 {
		t.Errorf("gadgets = %d, want 2", n)
	}
	if n := len(e.txnsInCategory(t, transport)); n != 0 {
		t.Errorf("transport should be untouched, got %d", n)
	}
}

func TestClearCategoryResetsRuleAndManualAssignments(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "Visa")
	imported := e.importFixture(t, CreditCardFixture, acct, nil).Transactions
	transport := e.category(t, "Transport", model.CategoryTypeExpense, "zoomride")
	if _, err := e.categorizer.RecategorizeAll(); err != nil {
		t.Fatal(err)
	}
	// Also a manual assignment to the same category.
	last := imported[len(imported)-1]
	if err := e.txns.UpdateCategory(last.TransactionID, &transport, model.CategorySourceManual); err != nil {
		t.Fatal(err)
	}
	if n := len(e.txnsInCategory(t, transport)); n != 10 {
		t.Fatalf("setup: transport = %d, want 10", n)
	}

	if err := e.categorizer.ClearCategory(transport); err != nil {
		t.Fatal(err)
	}
	if n := len(e.txnsInCategory(t, transport)); n != 0 {
		t.Errorf("transport still has %d transactions", n)
	}
	if n, _ := e.txns.CountUncategorized(); n != 39 {
		t.Errorf("uncategorized = %d, want 39", n)
	}
}

// ---------------------------------------------------------------- Insights

func TestGetMonthPeriod(t *testing.T) {
	tests := []struct {
		start       int
		year, month int
		label       string
		from, to    string
	}{
		{1, 2025, 12, "2025-12", "2025-12-01", "2025-12-31"},
		{1, 2024, 2, "2024-02", "2024-02-01", "2024-02-29"}, // leap year
		{1, 2025, 2, "2025-02", "2025-02-01", "2025-02-28"},
		{19, 2025, 12, "2025-12", "2025-12-19", "2026-01-18"}, // crosses year
		{28, 2025, 1, "2025-01", "2025-01-28", "2025-02-27"},
		{15, 2025, 6, "2025-06", "2025-06-15", "2025-07-14"},
	}
	for _, tt := range tests {
		s := service.NewInsightsService(nil, nil, &config.Config{StartOfMonth: tt.start})
		p := s.GetMonthPeriod(tt.year, tt.month)
		if p.Label != tt.label || p.StartDate.Format("2006-01-02") != tt.from || p.EndDate.Format("2006-01-02") != tt.to {
			t.Errorf("start=%d %d-%02d: got %s %s..%s, want %s %s..%s", tt.start, tt.year, tt.month,
				p.Label, p.StartDate.Format("2006-01-02"), p.EndDate.Format("2006-01-02"), tt.label, tt.from, tt.to)
		}
		if p.StartDate.Hour() != 0 || p.EndDate.Hour() != 23 || p.EndDate.Minute() != 59 {
			t.Errorf("period should span full days, got %v..%v", p.StartDate, p.EndDate)
		}
	}
}

func TestGetPeriodForDate(t *testing.T) {
	tests := []struct {
		start int
		date  string
		label string
	}{
		{1, "2025-12-01", "2025-12"},
		{1, "2025-12-31", "2025-12"},
		{19, "2025-12-18", "2025-11"},
		{19, "2025-12-19", "2025-12"},
		{19, "2026-01-05", "2025-12"}, // early January belongs to December's period
		{19, "2026-01-19", "2026-01"},
	}
	for _, tt := range tests {
		s := service.NewInsightsService(nil, nil, &config.Config{StartOfMonth: tt.start})
		d, _ := time.Parse("2006-01-02", tt.date)
		if got := s.GetPeriodForDate(d).Label; got != tt.label {
			t.Errorf("start=%d date=%s: label %s, want %s", tt.start, tt.date, got, tt.label)
		}
	}

	s := service.NewInsightsService(nil, nil, &config.Config{StartOfMonth: 1})
	now := time.Now()
	if got := s.GetCurrentMonthPeriod().Label; got != now.Format("2006-01") {
		t.Errorf("GetCurrentMonthPeriod = %s, want %s", got, now.Format("2006-01"))
	}
}

func TestMonthlySummaryFromFixtures(t *testing.T) {
	e := newEnv(t, 1)
	chq := e.account(t, "Chequing")
	cc := e.account(t, "Visa")
	cats := e.standardCategories(t)
	e.importFixture(t, ChequingFixture, chq, nil)
	e.importFixture(t, CreditCardFixture, cc, nil)
	if _, err := e.categorizer.RecategorizeAll(); err != nil {
		t.Fatal(err)
	}

	dec, err := e.insights.GetMonthlySummary(2025, 12)
	if err != nil {
		t.Fatal(err)
	}
	// Dec: chequing 26 (income 6209.15, exp -12157.51) + card 26 (income 2118.92, exp -1564.95)
	if dec.TransactionCount != 52 {
		t.Errorf("Dec count = %d, want 52", dec.TransactionCount)
	}
	if !approx(dec.TotalIncome, 8328.07) || !approx(dec.TotalExpenses, -13722.46) {
		t.Errorf("Dec income/expenses = %.2f / %.2f, want 8328.07 / -13722.46", dec.TotalIncome, dec.TotalExpenses)
	}
	// Categorized in Dec: 2 payroll + 2 gym + 2 brookside + 1 autoco + 6 zoomride + 1 autoco (card)
	if dec.UncategorizedCount != 52-14 {
		t.Errorf("Dec uncategorized = %d, want 38", dec.UncategorizedCount)
	}

	// Breakdown contains only Expense categories, sorted by absolute amount.
	wantBreakdown := []struct {
		id    int
		total float64
		n     int
	}{
		{cats.car, -601.23, 2},
		{cats.transport, -90.44, 6},
		{cats.fitness, -58.96, 2},
	}
	if len(dec.CategoryBreakdown) != len(wantBreakdown) {
		t.Fatalf("breakdown = %+v", dec.CategoryBreakdown)
	}
	for i, w := range wantBreakdown {
		b := dec.CategoryBreakdown[i]
		if b.CategoryID == nil || *b.CategoryID != w.id || !approx(b.TotalAmount, w.total) || b.Count != w.n {
			t.Errorf("breakdown[%d] = {id:%v %s %.2f n:%d}, want {id:%d %.2f n:%d}", i, b.CategoryID, b.CategoryName, b.TotalAmount, b.Count, w.id, w.total, w.n)
		}
	}

	nov, _ := e.insights.GetMonthlySummary(2025, 11)
	if nov.TransactionCount != 33 || !approx(nov.TotalIncome, 7743.33) || !approx(nov.TotalExpenses, -8388.84) {
		t.Errorf("Nov = count %d income %.2f exp %.2f, want 33 / 7743.33 / -8388.84", nov.TransactionCount, nov.TotalIncome, nov.TotalExpenses)
	}

	empty, _ := e.insights.GetMonthlySummary(2024, 1)
	if empty.TransactionCount != 0 || empty.CategoryBreakdown == nil {
		t.Errorf("empty month should have zero count and non-nil breakdown: %+v", empty)
	}
}

func TestMonthlySummaryRespectsCustomStartOfMonth(t *testing.T) {
	e := newEnv(t, 19)
	chq := e.account(t, "Chequing")
	e.importFixture(t, ChequingFixture, chq, nil)

	// Period counts computed independently from the fixture:
	// Oct 19–Nov 18: 12, Nov 19–Dec 18: 24, Dec 19–Jan 18: 10.
	for month, want := range map[int]int{10: 12, 11: 24, 12: 10} {
		s, err := e.insights.GetMonthlySummary(2025, month)
		if err != nil {
			t.Fatal(err)
		}
		if s.TransactionCount != want {
			t.Errorf("2025-%02d (start 19) count = %d, want %d", month, s.TransactionCount, want)
		}
	}
}

func TestMonthlySummaryGroupsSmallCategoriesIntoOthers(t *testing.T) {
	e := newEnv(t, 1)
	acct := e.account(t, "A")
	day := time.Date(2025, 12, 10, 12, 0, 0, 0, time.UTC)

	amounts := []float64{-700, -600, -500, -400, -300, -200, -100}
	var ids []int
	for i, amt := range amounts {
		cat := e.category(t, string(rune('A'+i)), model.CategoryTypeExpense)
		ids = append(ids, cat)
		txn := model.NewTransaction(acct, "DEBIT", string(rune('a'+i)), day, amt, "x")
		txn.SetCategory(cat, model.CategorySourceManual)
		if err := e.txns.Create(txn); err != nil {
			t.Fatal(err)
		}
	}
	// Income categories never appear in the expense breakdown.
	inc := e.category(t, "Income", model.CategoryTypeIncome)
	txn := model.NewTransaction(acct, "CREDIT", "inc", day, 5000, "pay")
	txn.SetCategory(inc, model.CategorySourceManual)
	if err := e.txns.Create(txn); err != nil {
		t.Fatal(err)
	}

	s, err := e.insights.GetMonthlySummary(2025, 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.CategoryBreakdown) != 6 {
		t.Fatalf("breakdown has %d entries, want top 5 + Others", len(s.CategoryBreakdown))
	}
	for i := 0; i < 5; i++ {
		if *s.CategoryBreakdown[i].CategoryID != ids[i] {
			t.Errorf("breakdown[%d] = %s, want category %d", i, s.CategoryBreakdown[i].CategoryName, ids[i])
		}
	}
	others := s.CategoryBreakdown[5]
	if others.CategoryName != "Others" || others.CategoryID != nil || others.TotalAmount != -300 || others.Count != 2 {
		t.Errorf("Others = %+v, want -300 over 2 txns", others)
	}
}

func TestDashboardStatsFromFixtures(t *testing.T) {
	e := newEnv(t, 1)
	chq := e.account(t, "Chequing")
	cc := e.account(t, "Visa")
	cats := e.standardCategories(t)
	e.importFixture(t, ChequingFixture, chq, nil)
	e.importFixture(t, CreditCardFixture, cc, nil)
	if _, err := e.categorizer.RecategorizeAll(); err != nil {
		t.Fatal(err)
	}

	stats, err := e.insights.GetDashboardStats(e.accounts)
	if err != nil {
		t.Fatal(err)
	}

	// The dashboard shows the period of the most recent transaction (2025-12-31).
	if stats.CurrentMonth.Period.Label != "2025-12" {
		t.Fatalf("dashboard period = %s, want 2025-12", stats.CurrentMonth.Period.Label)
	}
	if stats.AccountCount != 2 || stats.CategoryCount != 5 {
		t.Errorf("counts: accounts %d categories %d", stats.AccountCount, stats.CategoryCount)
	}
	// 85 total - 14 chequing matches - 10 card matches (9 zoomride + 1 autoco)
	if stats.UncategorizedCount != 61 {
		t.Errorf("all-time uncategorized = %d, want 61", stats.UncategorizedCount)
	}

	type sum struct {
		total, prev float64
		dir         string
		pct         float64
		n           int
	}
	check := func(name string, got service.CategoryTypeSummary, want sum) {
		t.Helper()
		if !approx(got.TotalAmount, want.total) || !approx(got.PreviousAmount, want.prev) ||
			got.ChangeDirection != want.dir || math.Abs(got.ChangePercent-want.pct) > 0.01 || got.TransactionCount != want.n {
			t.Errorf("%s summary = %+v, want %+v", name, got, want)
		}
		if got.CurrentPeriod != "Dec 1 - Dec 31" {
			t.Errorf("%s period string = %q", name, got.CurrentPeriod)
		}
	}
	// Expense: Dec |-58.96 - 90.44 - 601.23| = 750.63 vs Nov -487.39 -> +54.01%
	check("expense", stats.ExpenseSummary, sum{750.63, -487.39, "up", (750.63 - 487.39) / 487.39 * 100, 10})
	// Income: 6090 vs 6960 -> -12.5%
	check("income", stats.IncomeSummary, sum{6090, 6960, "down", -12.5, 2})
	// Investment: 348 vs -348 -> unchanged
	check("investment", stats.InvestmentSummary, sum{348, -348, "same", 0, 2})

	// Six month breakdown table ending at the dashboard period.
	eb := stats.ExpenseBreakdown
	if len(eb.Periods) != 6 || eb.Periods[0].Label != "2025-07" || eb.Periods[5].Label != "2025-12" {
		t.Fatalf("expense periods = %+v", eb.Periods)
	}
	if len(eb.Categories) != 3 {
		t.Fatalf("expense categories = %d, want 3", len(eb.Categories))
	}
	var car *service.CategoryByMonth
	for i := range eb.Categories {
		if eb.Categories[i].CategoryID == cats.car {
			car = &eb.Categories[i]
		}
	}
	if car == nil || !approx(car.MonthlyTotals["2025-11"], -398.78) || !approx(car.MonthlyTotals["2025-12"], -601.23) || car.MonthlyTotals["2025-07"] != 0 {
		t.Errorf("car monthly totals = %+v", car)
	}
	if !approx(eb.MonthlyTotals["2025-12"], -750.63) {
		t.Errorf("Dec expense column total = %.2f, want -750.63", eb.MonthlyTotals["2025-12"])
	}
	if len(stats.IncomeBreakdown.Categories) != 1 || !approx(stats.IncomeBreakdown.MonthlyTotals["2025-11"], 6960) {
		t.Errorf("income breakdown = %+v", stats.IncomeBreakdown)
	}
	if len(stats.InvestmentBreakdown.Categories) != 1 {
		t.Errorf("investment breakdown = %+v", stats.InvestmentBreakdown)
	}
}

func TestDashboardStatsOnEmptyDatabase(t *testing.T) {
	e := newEnv(t, 1)
	stats, err := e.insights.GetDashboardStats(e.accounts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.CurrentMonth.Period.Label != time.Now().Format("2006-01") {
		t.Errorf("empty dashboard should show current month, got %s", stats.CurrentMonth.Period.Label)
	}
	if stats.CurrentMonth.TransactionCount != 0 || stats.ExpenseSummary.ChangeDirection != "same" {
		t.Errorf("unexpected stats: %+v", stats)
	}
}

func TestCategoryBreakdownTableDefaultsAndYearWrap(t *testing.T) {
	e := newEnv(t, 1)
	tbl, err := e.insights.GetCategoryBreakdownTable(model.CategoryTypeExpense, 2026, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2025-09", "2025-10", "2025-11", "2025-12", "2026-01", "2026-02"}
	if len(tbl.Periods) != len(want) {
		t.Fatalf("periods = %d, want 6 (default)", len(tbl.Periods))
	}
	for i, w := range want {
		if tbl.Periods[i].Label != w {
			t.Errorf("period[%d] = %s, want %s", i, tbl.Periods[i].Label, w)
		}
	}
}

func stringsReader(s string) io.Reader { return strings.NewReader(s) }
