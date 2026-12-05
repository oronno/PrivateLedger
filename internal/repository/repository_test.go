package repository_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/oronno/privateledger/internal/model"
	"github.com/oronno/privateledger/internal/repository"
	. "github.com/oronno/privateledger/internal/testutil"
)

type repos struct {
	db       *sql.DB
	accounts *repository.AccountRepository
	cats     *repository.CategoryRepository
	patterns *repository.CategoryPatternRepository
	txns     *repository.TransactionRepository
	batches  *repository.ImportBatchRepository
}

func newRepos(t *testing.T) *repos {
	db := NewDB(t)
	return &repos{
		db:       db,
		accounts: repository.NewAccountRepository(db),
		cats:     repository.NewCategoryRepository(db),
		patterns: repository.NewCategoryPatternRepository(db),
		txns:     repository.NewTransactionRepository(db),
		batches:  repository.NewImportBatchRepository(db),
	}
}

func (r *repos) account(t *testing.T, name string) *model.Account {
	t.Helper()
	a := model.NewAccount(name)
	if err := r.accounts.Create(a); err != nil {
		t.Fatal(err)
	}
	return a
}

func (r *repos) category(t *testing.T, name string, ct model.CategoryType) *model.Category {
	t.Helper()
	c := model.NewCategory(name, ct, nil, nil)
	if err := r.cats.Create(c); err != nil {
		t.Fatal(err)
	}
	return c
}

var est = time.FixedZone("EST", -5*3600)

func (r *repos) txn(t *testing.T, accountID int, fit string, posted time.Time, amount float64, details string) *model.Transaction {
	t.Helper()
	trnType := "DEBIT"
	if amount > 0 {
		trnType = "CREDIT"
	}
	txn := model.NewTransaction(accountID, trnType, fit, posted, amount, details)
	if err := r.txns.Create(txn); err != nil {
		t.Fatal(err)
	}
	return txn
}

// ---------- Account ----------

func TestAccountRepositoryCRUD(t *testing.T) {
	r := newRepos(t)

	b := r.account(t, "Visa")
	a := r.account(t, "Chequing")
	if a.AccountID == 0 || b.AccountID == 0 || a.AccountID == b.AccountID {
		t.Fatalf("IDs not assigned: %d %d", a.AccountID, b.AccountID)
	}

	got, err := r.accounts.GetByID(a.AccountID)
	if err != nil || got == nil || got.Name != "Chequing" || got.CreatedAt.IsZero() {
		t.Fatalf("GetByID = %+v, %v", got, err)
	}
	if got, _ := r.accounts.GetByName("Visa"); got == nil || got.AccountID != b.AccountID {
		t.Fatalf("GetByName = %+v", got)
	}
	if got, err := r.accounts.GetByID(999); got != nil || err != nil {
		t.Fatalf("GetByID(missing) = %+v, %v; want nil, nil", got, err)
	}
	if got, err := r.accounts.GetByName("nope"); got != nil || err != nil {
		t.Fatalf("GetByName(missing) = %+v, %v; want nil, nil", got, err)
	}

	all, _ := r.accounts.GetAll()
	if len(all) != 2 || all[0].Name != "Chequing" || all[1].Name != "Visa" {
		t.Fatalf("GetAll should be sorted by name: %+v", all)
	}
	if n, _ := r.accounts.Count(); n != 2 {
		t.Fatalf("Count = %d", n)
	}

	if err := r.accounts.Create(model.NewAccount("Visa")); err == nil {
		t.Error("duplicate account name should fail")
	}

	a.Name = "Main Chequing"
	if err := r.accounts.Update(a); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.accounts.GetByID(a.AccountID); got.Name != "Main Chequing" {
		t.Errorf("Update not persisted: %q", got.Name)
	}
	if err := r.accounts.Update(&model.Account{AccountID: 999, Name: "x"}); err == nil {
		t.Error("Update(missing) should fail")
	}

	if err := r.accounts.Delete(b.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := r.accounts.Delete(b.AccountID); err == nil {
		t.Error("Delete(missing) should fail")
	}
}

func TestDeleteAccountCascadesToTransactionsAndBatches(t *testing.T) {
	r := newRepos(t)
	keep := r.account(t, "Keep")
	drop := r.account(t, "Drop")

	batch := &model.ImportBatch{FileName: "x.ofx", AccountID: drop.AccountID}
	if err := r.batches.Create(batch); err != nil {
		t.Fatal(err)
	}
	r.txn(t, drop.AccountID, "1", time.Now(), -1, "a")
	r.txn(t, drop.AccountID, "2", time.Now(), -2, "b")
	r.txn(t, keep.AccountID, "3", time.Now(), -3, "c")

	if err := r.accounts.Delete(drop.AccountID); err != nil {
		t.Fatal(err)
	}
	all, _ := r.txns.List(repository.TransactionFilter{})
	if len(all) != 1 || all[0].AccountID != keep.AccountID {
		t.Fatalf("expected only the kept account's transaction, got %d", len(all))
	}
	if b, _ := r.batches.GetByID(batch.ImportBatchID); b != nil {
		t.Error("import batch should cascade-delete with its account")
	}
}

// ---------- Category & patterns ----------

func TestCategoryRepositoryCRUD(t *testing.T) {
	r := newRepos(t)
	color, icon := StrPtr("#FF5733"), StrPtr("cart")

	c := model.NewCategory("Groceries", model.CategoryTypeExpense, color, icon)
	if err := r.cats.Create(c); err != nil {
		t.Fatal(err)
	}
	r.category(t, "Bills", model.CategoryTypeExpense)

	got, err := r.cats.GetByID(c.CategoryID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Name != "Groceries" || got.CategoryType != model.CategoryTypeExpense || *got.Color != "#FF5733" || *got.Icon != "cart" {
		t.Errorf("GetByID = %+v", got)
	}
	if got, _ := r.cats.GetByName("Bills"); got == nil || got.Color != nil || got.Icon != nil {
		t.Errorf("nullable color/icon should round-trip as nil: %+v", got)
	}
	if got, err := r.cats.GetByID(999); got != nil || err != nil {
		t.Errorf("GetByID(missing) = %v, %v", got, err)
	}

	all, _ := r.cats.GetAll()
	if len(all) != 2 || all[0].Name != "Bills" {
		t.Errorf("GetAll should be sorted by name: %+v", all)
	}

	c.Name, c.CategoryType, c.Color, c.Icon = "Food", model.CategoryTypeGeneral, nil, nil
	if err := r.cats.Update(c); err != nil {
		t.Fatal(err)
	}
	got, _ = r.cats.GetByID(c.CategoryID)
	if got.Name != "Food" || got.CategoryType != model.CategoryTypeGeneral || got.Color != nil {
		t.Errorf("Update not persisted: %+v", got)
	}
	if err := r.cats.Update(&model.Category{CategoryID: 999, Name: "x", CategoryType: 1}); err == nil {
		t.Error("Update(missing) should fail")
	}
	if n, _ := r.cats.Count(); n != 2 {
		t.Errorf("Count = %d", n)
	}
}

func TestCategoryPatternsAndGetAllWithPatterns(t *testing.T) {
	r := newRepos(t)
	transport := r.category(t, "Transport", model.CategoryTypeExpense)
	empty := r.category(t, "Empty", model.CategoryTypeGeneral)

	for _, name := range []string{"zoomride", "transit card", "hopcab"} {
		if err := r.patterns.Create(model.NewCategoryPattern(name, transport.CategoryID)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.patterns.Create(model.NewCategoryPattern("zoomride", empty.CategoryID)); err == nil {
		t.Error("pattern names must be globally unique")
	}

	pats, _ := r.patterns.GetByCategoryID(transport.CategoryID)
	if len(pats) != 3 || pats[0].PatternName != "hopcab" {
		t.Fatalf("GetByCategoryID should return 3 sorted patterns, got %+v", pats)
	}
	if p, _ := r.patterns.GetByPatternName("transit card"); p == nil || p.CategoryID != transport.CategoryID {
		t.Errorf("GetByPatternName = %+v", p)
	}
	if p, _ := r.patterns.GetByID(pats[0].CategoryPatternID); p == nil || p.PatternName != "hopcab" {
		t.Errorf("GetByID = %+v", p)
	}

	pats[0].PatternName = "hop cab"
	if err := r.patterns.Update(pats[0]); err != nil {
		t.Fatal(err)
	}
	if p, _ := r.patterns.GetByPatternName("hop cab"); p == nil {
		t.Error("pattern Update not persisted")
	}

	withPats, err := r.cats.GetAllWithPatterns(r.patterns)
	if err != nil {
		t.Fatal(err)
	}
	if len(withPats) != 2 || withPats[0].Name != "Empty" || len(withPats[0].Patterns) != 0 || len(withPats[1].Patterns) != 3 {
		t.Fatalf("GetAllWithPatterns = %+v", withPats)
	}
	if withPats[0].Patterns == nil {
		t.Error("Patterns should be an empty slice (serializes as []), not nil")
	}

	if err := r.patterns.Delete(pats[1].CategoryPatternID); err != nil {
		t.Fatal(err)
	}
	if err := r.patterns.Delete(pats[1].CategoryPatternID); err == nil {
		t.Error("Delete(missing) pattern should fail")
	}
	if n, _ := r.patterns.Count(); n != 2 {
		t.Errorf("pattern Count = %d, want 2", n)
	}
}

func TestDeleteCategoryCascadesPatternsAndNullsTransactions(t *testing.T) {
	r := newRepos(t)
	acct := r.account(t, "A")
	cat := r.category(t, "Gym", model.CategoryTypeExpense)
	if err := r.patterns.Create(model.NewCategoryPattern("ironpeak", cat.CategoryID)); err != nil {
		t.Fatal(err)
	}
	txn := r.txn(t, acct.AccountID, "1", time.Now(), -29.48, "IRONPEAK GYM MSP")
	if err := r.txns.UpdateCategory(txn.TransactionID, &cat.CategoryID, model.CategorySourceRule); err != nil {
		t.Fatal(err)
	}

	if err := r.cats.Delete(cat.CategoryID); err != nil {
		t.Fatal(err)
	}
	if n, _ := r.patterns.Count(); n != 0 {
		t.Errorf("patterns should cascade-delete, %d remain", n)
	}
	got, _ := r.txns.GetByID(txn.TransactionID)
	if got == nil || got.CategoryID != nil {
		t.Fatalf("transaction category_id should be NULL after category delete: %+v", got)
	}
	if err := r.cats.Delete(cat.CategoryID); err == nil {
		t.Error("Delete(missing) category should fail")
	}
}

// ---------- Transactions ----------

func TestTransactionCreateGetAndFindDuplicate(t *testing.T) {
	r := newRepos(t)
	acct := r.account(t, "A")
	posted := time.Date(2025, 11, 3, 2, 0, 0, 0, est)

	txn := r.txn(t, acct.AccountID, "FIT-1", posted, -34.81, "NORTHWIND LIFE   INS")
	if txn.TransactionID == 0 {
		t.Fatal("TransactionID not assigned")
	}

	got, err := r.txns.GetByID(txn.TransactionID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	// date_posted is stored as wall-clock time without zone.
	if got.DatePosted.Format(time.DateTime) != "2025-11-03 02:00:00" {
		t.Errorf("DatePosted = %v", got.DatePosted)
	}
	if got.Amount != -34.81 || got.TransactionType != model.TransactionTypeDebit || got.TransactionDetails != "NORTHWIND LIFE   INS" {
		t.Errorf("GetByID = %+v", got)
	}
	if got, err := r.txns.GetByID(999); got != nil || err != nil {
		t.Errorf("GetByID(missing) = %v, %v", got, err)
	}

	dup, err := r.txns.FindDuplicate(acct.AccountID, "DEBIT", "FIT-1", posted)
	if err != nil || dup == nil || dup.TransactionID != txn.TransactionID {
		t.Fatalf("FindDuplicate = %+v, %v", dup, err)
	}
	// Any part of the composite key differing means "not a duplicate".
	misses := []struct {
		name   string
		acct   int
		typ    string
		fit    string
		posted time.Time
	}{
		{"other account", acct.AccountID + 1, "DEBIT", "FIT-1", posted},
		{"other type", acct.AccountID, "CREDIT", "FIT-1", posted},
		{"other fitid", acct.AccountID, "DEBIT", "FIT-2", posted},
		{"other date", acct.AccountID, "DEBIT", "FIT-1", posted.Add(24 * time.Hour)},
	}
	for _, m := range misses {
		if d, err := r.txns.FindDuplicate(m.acct, m.typ, m.fit, m.posted); d != nil || err != nil {
			t.Errorf("%s: FindDuplicate = %+v, %v; want nil", m.name, d, err)
		}
	}

	// The DB constraint backs up the application-level check.
	again := model.NewTransaction(acct.AccountID, "DEBIT", "FIT-1", posted, -1, "dup")
	if err := r.txns.Create(again); err == nil {
		t.Error("inserting a duplicate composite key should fail")
	}
}

func TestTransactionListFilters(t *testing.T) {
	r := newRepos(t)
	chq := r.account(t, "Chequing")
	cc := r.account(t, "Visa")
	food := r.category(t, "Food", model.CategoryTypeExpense)
	pay := r.category(t, "Salary", model.CategoryTypeIncome)

	batch := &model.ImportBatch{FileName: "b.ofx", AccountID: chq.AccountID}
	if err := r.batches.Create(batch); err != nil {
		t.Fatal(err)
	}

	d := func(day int) time.Time { return time.Date(2025, 12, day, 2, 0, 0, 0, est) }
	t1 := r.txn(t, chq.AccountID, "1", d(1), 3045, "Contoso Payroll")
	t2 := r.txn(t, chq.AccountID, "2", d(5), -17.40, "Pantry Plus Groceries")
	t3 := r.txn(t, cc.AccountID, "3", d(10), -9.40, "ZOOMRIDE/TRIP")
	t4 := r.txn(t, cc.AccountID, "4", d(31), -22.60, "STREAMFLIX *Premium")

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.txns.UpdateCategory(t1.TransactionID, &pay.CategoryID, model.CategorySourceManual))
	must(r.txns.UpdateCategory(t2.TransactionID, &food.CategoryID, model.CategorySourceRule))
	_, err := r.db.Exec(`UPDATE ledger_transaction SET import_batch_id = ? WHERE transaction_id IN (?, ?)`, batch.ImportBatchID, t1.TransactionID, t2.TransactionID)
	must(err)

	ids := func(f repository.TransactionFilter) []int {
		t.Helper()
		list, err := r.txns.List(f)
		must(err)
		out := make([]int, len(list))
		for i, x := range list {
			out[i] = x.TransactionID
		}
		return out
	}
	eq := func(name string, got []int, want ...*model.Transaction) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: got ids %v, want %d items", name, got, len(want))
			return
		}
		for i := range want {
			if got[i] != want[i].TransactionID {
				t.Errorf("%s: got ids %v at %d, want %d", name, got, i, want[i].TransactionID)
			}
		}
	}

	eq("all, newest first", ids(repository.TransactionFilter{}), t4, t3, t2, t1)
	eq("account", ids(repository.TransactionFilter{AccountID: &cc.AccountID}), t4, t3)
	eq("category", ids(repository.TransactionFilter{CategoryID: &food.CategoryID}), t2)
	ct := model.CategoryTypeIncome
	eq("category type", ids(repository.TransactionFilter{CategoryType: &ct}), t1)
	eq("batch", ids(repository.TransactionFilter{BatchID: &batch.ImportBatchID}), t2, t1)
	eq("uncategorized", ids(repository.TransactionFilter{Uncategorized: true}), t4, t3)

	start := time.Date(2025, 12, 5, 0, 0, 0, 0, time.UTC)
	end := time.Date(2025, 12, 10, 23, 59, 59, 0, time.UTC)
	eq("date range inclusive", ids(repository.TransactionFilter{StartDate: &start, EndDate: &end}), t3, t2)
	eq("limit", ids(repository.TransactionFilter{Limit: 2}), t4, t3)
	eq("limit+offset", ids(repository.TransactionFilter{Limit: 2, Offset: 2}), t2, t1)

	list, _ := r.txns.List(repository.TransactionFilter{CategoryID: &food.CategoryID})
	if list[0].AccountName == nil || *list[0].AccountName != "Chequing" || list[0].CategoryName == nil || *list[0].CategoryName != "Food" {
		t.Errorf("joined display fields missing: %+v", list[0])
	}
	if list[0].ImportBatchID == nil || *list[0].ImportBatchID != batch.ImportBatchID {
		t.Errorf("ImportBatchID not loaded: %v", list[0].ImportBatchID)
	}
}

func TestTransactionCategoryUpdatesAndUncategorized(t *testing.T) {
	r := newRepos(t)
	acct := r.account(t, "A")
	cat := r.category(t, "Transport", model.CategoryTypeExpense)
	var all []int
	for i, det := range []string{"ZOOMRIDE/TRIP", "ZOOMRIDE/TRIP - ON", "HOPCAB", "Homebuild"} {
		all = append(all, r.txn(t, acct.AccountID, string(rune('a'+i)), time.Now(), -1, det).TransactionID)
	}

	if n, _ := r.txns.CountUncategorized(); n != 4 {
		t.Fatalf("CountUncategorized = %d, want 4", n)
	}
	if err := r.txns.BulkUpdateCategory(cat.CategoryID, model.CategorySourceRule, all[:3]); err != nil {
		t.Fatal(err)
	}
	if err := r.txns.BulkUpdateCategory(cat.CategoryID, model.CategorySourceRule, nil); err != nil {
		t.Errorf("BulkUpdateCategory with no IDs should be a no-op, got %v", err)
	}
	unc, _ := r.txns.GetUncategorized()
	if len(unc) != 1 || unc[0].TransactionDetails != "Homebuild" {
		t.Fatalf("GetUncategorized = %+v", unc)
	}

	if err := r.txns.UpdateCategory(all[0], nil, model.CategorySourceNone); err != nil {
		t.Fatal(err)
	}
	if n, _ := r.txns.CountUncategorized(); n != 2 {
		t.Errorf("CountUncategorized after clearing = %d, want 2", n)
	}
	if err := r.txns.UpdateCategory(9999, &cat.CategoryID, model.CategorySourceManual); err == nil {
		t.Error("UpdateCategory(missing) should fail")
	}

	if err := r.txns.Delete(all[3]); err != nil {
		t.Fatal(err)
	}
	if err := r.txns.Delete(all[3]); err == nil {
		t.Error("Delete(missing) should fail")
	}
}

func TestGetMostRecentTransactionDate(t *testing.T) {
	r := newRepos(t)
	if d, err := r.txns.GetMostRecentTransactionDate(); d != "" || err != nil {
		t.Fatalf("empty DB: got %q, %v", d, err)
	}
	acct := r.account(t, "A")
	r.txn(t, acct.AccountID, "1", time.Date(2025, 11, 3, 2, 0, 0, 0, est), -1, "a")
	r.txn(t, acct.AccountID, "2", time.Date(2025, 12, 31, 2, 0, 0, 0, est), -1, "b")
	r.txn(t, acct.AccountID, "3", time.Date(2025, 12, 1, 2, 0, 0, 0, est), -1, "c")

	got, err := r.txns.GetMostRecentTransactionDate()
	if err != nil {
		t.Fatal(err)
	}
	parsed, perr := time.Parse(time.RFC3339, got)
	if perr != nil {
		parsed, perr = time.Parse(time.DateTime, got)
	}
	if perr != nil || parsed.Format("2006-01-02") != "2025-12-31" {
		t.Fatalf("GetMostRecentTransactionDate = %q (parse err %v), want 2025-12-31", got, perr)
	}
}

// ---------- Import batches ----------

func TestImportBatchRepository(t *testing.T) {
	r := newRepos(t)
	acct := r.account(t, "Chequing")

	b1 := &model.ImportBatch{FileName: "nov.ofx", AccountID: acct.AccountID}
	b2 := &model.ImportBatch{FileName: "dec.ofx", AccountID: acct.AccountID}
	for _, b := range []*model.ImportBatch{b1, b2} {
		if err := r.batches.Create(b); err != nil {
			t.Fatal(err)
		}
	}

	got, err := r.batches.GetByID(b1.ImportBatchID)
	if err != nil || got == nil || got.FileName != "nov.ofx" || got.AccountName != "Chequing" {
		t.Fatalf("GetByID = %+v, %v", got, err)
	}
	if got.ImportedTransactions != nil {
		t.Error("stats should be NULL until updated")
	}

	got.ImportedTransactions, got.DuplicateTransactions, got.TotalAutoCategorized = IntPtr(46), IntPtr(0), IntPtr(12)
	if err := r.batches.Update(got); err != nil {
		t.Fatal(err)
	}
	got, _ = r.batches.GetByID(b1.ImportBatchID)
	if *got.ImportedTransactions != 46 || *got.DuplicateTransactions != 0 || *got.TotalAutoCategorized != 12 {
		t.Errorf("Update not persisted: %+v", got)
	}
	if err := r.batches.Update(&model.ImportBatch{ImportBatchID: 999}); err == nil {
		t.Error("Update(missing) should fail")
	}

	all, _ := r.batches.GetAll()
	if len(all) != 2 {
		t.Fatalf("GetAll = %d batches", len(all))
	}

	// Deleting a batch keeps its transactions but detaches them.
	txn := model.NewTransaction(acct.AccountID, "DEBIT", "1", time.Now(), -1, "x")
	txn.ImportBatchID = &b2.ImportBatchID
	if err := r.txns.Create(txn); err != nil {
		t.Fatal(err)
	}
	if err := r.batches.Delete(b2.ImportBatchID); err != nil {
		t.Fatal(err)
	}
	list, _ := r.txns.List(repository.TransactionFilter{})
	if len(list) != 1 || list[0].ImportBatchID != nil {
		t.Errorf("transaction should survive with NULL batch id: %+v", list)
	}
	if err := r.batches.Delete(b2.ImportBatchID); err == nil {
		t.Error("Delete(missing) should fail")
	}

	empty := newRepos(t)
	if all, _ := empty.batches.GetAll(); all == nil || len(all) != 0 {
		t.Errorf("GetAll on empty DB should return empty slice (JSON []), got %#v", all)
	}
}

// Banks often export date-only DTPOSTED values (e.g. "20251201"), which parse to
// midnight. Such transactions must be included when a range starts on that day.
func TestTransactionListDateRangeIncludesMidnightBoundaries(t *testing.T) {
	r := newRepos(t)
	acct := r.account(t, "A")
	startOfDec := r.txn(t, acct.AccountID, "1", time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC), -1, "first of month")
	endOfDec := r.txn(t, acct.AccountID, "2", time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC), -1, "last second")
	r.txn(t, acct.AccountID, "3", time.Date(2025, 11, 30, 23, 59, 59, 0, time.UTC), -1, "previous month")
	r.txn(t, acct.AccountID, "4", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), -1, "next month")

	start := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2025, 12, 31, 23, 59, 59, 999999999, time.UTC)
	list, err := r.txns.List(repository.TransactionFilter{StartDate: &start, EndDate: &end})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].TransactionID != endOfDec.TransactionID || list[1].TransactionID != startOfDec.TransactionID {
		got := []string{}
		for _, x := range list {
			got = append(got, x.TransactionDetails)
		}
		t.Fatalf("December range returned %v, want [last second, first of month]", got)
	}
}
