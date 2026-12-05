package handler_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/oronno/privateledger/internal/config"
	"github.com/oronno/privateledger/internal/handler"
	"github.com/oronno/privateledger/internal/parser"
	"github.com/oronno/privateledger/internal/repository"
	"github.com/oronno/privateledger/internal/service"
	"github.com/oronno/privateledger/internal/testutil"
)

// newAPI builds the JSON API routes (pages need the embedded templates and are
// covered by the integration test in cmd/privateledger).
func newAPI(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testutil.NewDB(t)
	cfg := config.DefaultConfig()

	accountRepo := repository.NewAccountRepository(db)
	txnRepo := repository.NewTransactionRepository(db)
	catRepo := repository.NewCategoryRepository(db)
	patRepo := repository.NewCategoryPatternRepository(db)
	batchRepo := repository.NewImportBatchRepository(db)
	categorizer := service.NewCategorizer(patRepo, txnRepo)
	importSvc := service.NewImportService(parser.NewOFXParser(), txnRepo, accountRepo, categorizer, batchRepo)
	insights := service.NewInsightsService(txnRepo, catRepo, cfg)

	ah := handler.NewAccountHandler(accountRepo)
	th := handler.NewTransactionHandler(txnRepo)
	ch := handler.NewCategoryHandler(catRepo, patRepo, categorizer)
	ih := handler.NewImportHandler(importSvc)
	bh := handler.NewImportBatchHandler(batchRepo)
	sh := handler.NewInsightsHandler(insights, accountRepo)

	r := gin.New()
	api := r.Group("/api")
	api.GET("/accounts", ah.ListAccounts)
	api.GET("/accounts/:id", ah.GetAccount)
	api.POST("/accounts", ah.CreateAccount)
	api.PUT("/accounts/:id", ah.UpdateAccount)
	api.DELETE("/accounts/:id", ah.DeleteAccount)
	api.GET("/transactions", th.ListTransactions)
	api.GET("/transactions/:id", th.GetTransaction)
	api.PATCH("/transactions/:id/category", th.UpdateTransactionCategory)
	api.DELETE("/transactions/:id", th.DeleteTransaction)
	api.GET("/categories", ch.ListCategories)
	api.GET("/categories/:id", ch.GetCategory)
	api.POST("/categories", ch.CreateCategory)
	api.PUT("/categories/:id", ch.UpdateCategory)
	api.DELETE("/categories/:id", ch.DeleteCategory)
	api.POST("/categories/recategorize", ch.RecategorizeAll)
	api.POST("/categories/:id/patterns", ch.AddPattern)
	api.DELETE("/patterns/:id", ch.DeletePattern)
	api.POST("/import", ih.ImportOFX)
	api.POST("/import/validate", ih.ValidateOFX)
	api.POST("/import/history", bh.CreateBatch)
	api.GET("/import/history", bh.ListBatches)
	api.GET("/import/history/:id", bh.GetBatch)
	api.PUT("/import/history/:id", bh.UpdateBatch)
	api.DELETE("/import/history/:id", bh.DeleteBatch)
	api.GET("/insights/dashboard", sh.GetDashboard)
	api.GET("/insights/monthly", sh.GetMonthlySummary)
	api.GET("/insights/current-period", sh.GetCurrentPeriod)
	return r
}

func do(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		buf, _ := json.Marshal(b)
		rd = bytes.NewReader(buf)
	}
	req := httptest.NewRequest(method, path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func upload(t *testing.T, r http.Handler, path string, fields map[string]string, fileName string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if content != nil {
		fw, _ := mw.CreateFormFile("file", fileName)
		_, _ = fw.Write(content)
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

func expect(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("status = %d, want %d; body = %s", w.Code, code, w.Body.String())
	}
}

// ---------------------------------------------------------------- accounts

func TestAccountHandlers(t *testing.T) {
	r := newAPI(t)

	w := do(t, r, "POST", "/api/accounts", map[string]any{"names": []string{"Chequing", "", "Visa", "Chequing"}})
	expect(t, w, http.StatusCreated)
	created := decode[struct {
		Count  int      `json:"count"`
		Errors []string `json:"errors"`
	}](t, w)
	if created.Count != 2 || len(created.Errors) != 1 || !strings.Contains(created.Errors[0], "already exists") {
		t.Errorf("bulk create = %+v (empty names skipped, duplicate reported)", created)
	}

	expect(t, do(t, r, "POST", "/api/accounts", map[string]any{"names": []string{"Visa"}}), http.StatusBadRequest)
	expect(t, do(t, r, "POST", "/api/accounts", map[string]any{"names": []string{""}}), http.StatusBadRequest)
	expect(t, do(t, r, "POST", "/api/accounts", map[string]any{}), http.StatusBadRequest)
	expect(t, do(t, r, "POST", "/api/accounts", "{bad json"), http.StatusBadRequest)

	expect(t, do(t, r, "GET", "/api/accounts/1", nil), http.StatusOK)
	expect(t, do(t, r, "GET", "/api/accounts/999", nil), http.StatusNotFound)
	expect(t, do(t, r, "GET", "/api/accounts/abc", nil), http.StatusBadRequest)

	expect(t, do(t, r, "PUT", "/api/accounts/1", map[string]string{"name": "Visa"}), http.StatusConflict)
	expect(t, do(t, r, "PUT", "/api/accounts/1", map[string]string{"name": "Chequing"}), http.StatusOK) // same name on itself is fine
	expect(t, do(t, r, "PUT", "/api/accounts/1", map[string]string{"name": "Main"}), http.StatusOK)
	expect(t, do(t, r, "PUT", "/api/accounts/999", map[string]string{"name": "X"}), http.StatusNotFound)
	expect(t, do(t, r, "PUT", "/api/accounts/1", map[string]string{}), http.StatusBadRequest)

	list := decode[[]map[string]any](t, do(t, r, "GET", "/api/accounts", nil))
	if len(list) != 2 || list[0]["name"] != "Main" {
		t.Errorf("list = %+v", list)
	}

	expect(t, do(t, r, "DELETE", "/api/accounts/2", nil), http.StatusOK)
	expect(t, do(t, r, "DELETE", "/api/accounts/2", nil), http.StatusInternalServerError)
	expect(t, do(t, r, "DELETE", "/api/accounts/x", nil), http.StatusBadRequest)
}

// ---------------------------------------------------------------- categories

func TestCategoryHandlersAndPatternConflicts(t *testing.T) {
	r := newAPI(t)

	w := do(t, r, "POST", "/api/categories", map[string]any{"name": "Transport", "category_type": 2, "color": "#123456", "icon": "car-front", "patterns": []string{"zoomride", "", "hopcab"}})
	expect(t, w, http.StatusCreated)
	cat := decode[struct {
		CategoryID   int    `json:"category_id"`
		CategoryType int    `json:"category_type"`
		Color        string `json:"color"`
		Patterns     []struct {
			ID   int    `json:"category_pattern_id"`
			Name string `json:"pattern_name"`
		} `json:"patterns"`
	}](t, w)
	if cat.CategoryType != 2 || cat.Color != "#123456" || len(cat.Patterns) != 2 {
		t.Fatalf("created = %+v", cat)
	}

	// Default type is General.
	w = do(t, r, "POST", "/api/categories", map[string]any{"name": "Misc"})
	expect(t, w, http.StatusCreated)
	if got := decode[map[string]any](t, w)["category_type"]; got != float64(1) {
		t.Errorf("default category_type = %v, want 1", got)
	}

	expect(t, do(t, r, "POST", "/api/categories", map[string]any{"name": "Transport"}), http.StatusConflict)
	expect(t, do(t, r, "POST", "/api/categories", map[string]any{}), http.StatusBadRequest)

	// Pattern conflicts: substring in either direction, case-insensitive.
	for _, p := range []string{"ZOOMRIDE", "zoom", "zoomride/trip", "HopCab ride"} {
		w := do(t, r, "POST", "/api/categories/2/patterns", map[string]string{"pattern_name": p})
		expect(t, w, http.StatusConflict)
	}
	w = do(t, r, "POST", "/api/categories", map[string]any{"name": "Rides", "patterns": []string{"zoom"}})
	expect(t, w, http.StatusConflict)

	expect(t, do(t, r, "POST", "/api/categories/2/patterns", map[string]string{"pattern_name": "cinemaworld"}), http.StatusCreated)
	expect(t, do(t, r, "POST", "/api/categories/999/patterns", map[string]string{"pattern_name": "other"}), http.StatusNotFound)
	expect(t, do(t, r, "POST", "/api/categories/2/patterns", map[string]string{}), http.StatusBadRequest)

	got := decode[struct {
		Patterns []any `json:"patterns"`
	}](t, do(t, r, "GET", "/api/categories/1", nil))
	if len(got.Patterns) != 2 {
		t.Errorf("GET category patterns = %d, want 2", len(got.Patterns))
	}
	expect(t, do(t, r, "GET", "/api/categories/999", nil), http.StatusNotFound)
	expect(t, do(t, r, "GET", "/api/categories/x", nil), http.StatusBadRequest)

	expect(t, do(t, r, "PUT", "/api/categories/2", map[string]any{"name": "Transport"}), http.StatusConflict)
	expect(t, do(t, r, "PUT", "/api/categories/999", map[string]any{"name": "Z"}), http.StatusNotFound)
	w = do(t, r, "PUT", "/api/categories/2", map[string]any{"name": "Fun", "category_type": 2})
	expect(t, w, http.StatusOK)

	expect(t, do(t, r, "DELETE", "/api/patterns/"+itoa(cat.Patterns[0].ID), nil), http.StatusOK)
	expect(t, do(t, r, "DELETE", "/api/patterns/9999", nil), http.StatusInternalServerError)

	list := decode[[]map[string]any](t, do(t, r, "GET", "/api/categories", nil))
	if len(list) != 3 {
		t.Errorf("categories = %d, want 3", len(list))
	}

	expect(t, do(t, r, "DELETE", "/api/categories/2", nil), http.StatusOK)
	expect(t, do(t, r, "DELETE", "/api/categories/2", nil), http.StatusInternalServerError)
}

// ---------------------------------------------------------------- import

func TestImportHandlerValidation(t *testing.T) {
	r := newAPI(t)
	expect(t, do(t, r, "POST", "/api/accounts", map[string]any{"names": []string{"Chequing"}}), http.StatusCreated)
	ofx := testutil.ReadFixture(t, testutil.ChequingFixture)

	expect(t, upload(t, r, "/api/import", nil, "a.ofx", ofx), http.StatusBadRequest)                                             // no account
	expect(t, upload(t, r, "/api/import", map[string]string{"account_id": "x"}, "a.ofx", ofx), http.StatusBadRequest)            // bad account
	expect(t, upload(t, r, "/api/import", map[string]string{"account_id": "1"}, "", nil), http.StatusBadRequest)                 // no file
	expect(t, upload(t, r, "/api/import", map[string]string{"account_id": "99"}, "a.ofx", ofx), http.StatusBadRequest)           // unknown account
	expect(t, upload(t, r, "/api/import", map[string]string{"account_id": "1"}, "a.ofx", []byte("junk")), http.StatusBadRequest) // not OFX

	w := upload(t, r, "/api/import", map[string]string{"account_id": "1"}, "statement.qfx", ofx)
	expect(t, w, http.StatusOK)
	res := decode[service.ImportResult](t, w)
	if res.ImportedCount != 46 || res.DuplicateCount != 0 {
		t.Errorf("import = %+v", res)
	}

	w = upload(t, r, "/api/import/validate", nil, "a.ofx", testutil.ReadFixture(t, testutil.CreditCardFixture))
	expect(t, w, http.StatusOK)
	if v := decode[map[string]any](t, w)["valid"]; v != true {
		t.Errorf("valid = %v", v)
	}
	w = upload(t, r, "/api/import/validate", nil, "a.ofx", []byte("<html/>"))
	expect(t, w, http.StatusBadRequest)
	if v := decode[map[string]any](t, w)["valid"]; v != false {
		t.Errorf("valid = %v", v)
	}
	expect(t, upload(t, r, "/api/import/validate", nil, "", nil), http.StatusBadRequest)
}

func TestImportBatchHandlers(t *testing.T) {
	r := newAPI(t)
	expect(t, do(t, r, "POST", "/api/accounts", map[string]any{"names": []string{"Chequing"}}), http.StatusCreated)

	if list := decode[[]any](t, do(t, r, "GET", "/api/import/history", nil)); len(list) != 0 {
		t.Fatalf("empty history should be [], got %v", list)
	}

	expect(t, do(t, r, "POST", "/api/import/history", map[string]any{"file_name": "a.ofx"}), http.StatusBadRequest)
	expect(t, do(t, r, "POST", "/api/import/history", map[string]any{"file_name": "a.ofx", "account_id": 42}), http.StatusInternalServerError) // FK
	w := do(t, r, "POST", "/api/import/history", map[string]any{"file_name": "a.ofx", "account_id": 1})
	expect(t, w, http.StatusCreated)
	id := decode[struct {
		ID int `json:"import_batch_id"`
	}](t, w).ID

	w = do(t, r, "PUT", "/api/import/history/"+itoa(id), map[string]int{"imported_transactions": 10, "duplicate_transactions": 2, "total_auto_categorized": 5})
	expect(t, w, http.StatusOK)
	got := decode[map[string]any](t, do(t, r, "GET", "/api/import/history/"+itoa(id), nil))
	if got["imported_transactions"] != float64(10) || got["account_name"] != "Chequing" {
		t.Errorf("batch = %+v", got)
	}
	expect(t, do(t, r, "PUT", "/api/import/history/999", map[string]int{}), http.StatusNotFound)
	expect(t, do(t, r, "GET", "/api/import/history/999", nil), http.StatusNotFound)
	expect(t, do(t, r, "GET", "/api/import/history/x", nil), http.StatusBadRequest)
	expect(t, do(t, r, "DELETE", "/api/import/history/"+itoa(id), nil), http.StatusOK)
	expect(t, do(t, r, "DELETE", "/api/import/history/"+itoa(id), nil), http.StatusInternalServerError)
}

// ---------------------------------------------------------------- transactions & insights

func TestTransactionAndInsightsQueryValidation(t *testing.T) {
	r := newAPI(t)
	for _, q := range []string{
		"account_id=x", "category_id=x", "category_type=x", "batch_id=x",
		"start_date=2025/12/01", "end_date=12-31-2025", "limit=-1", "limit=x", "offset=-5",
	} {
		w := do(t, r, "GET", "/api/transactions?"+q, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("GET /api/transactions?%s = %d, want 400", q, w.Code)
		}
	}
	expect(t, do(t, r, "GET", "/api/transactions/x", nil), http.StatusBadRequest)
	expect(t, do(t, r, "GET", "/api/transactions/1", nil), http.StatusNotFound)
	expect(t, do(t, r, "PATCH", "/api/transactions/1/category", map[string]any{"category_id": 1}), http.StatusNotFound)
	expect(t, do(t, r, "PATCH", "/api/transactions/1/category", "{bad"), http.StatusBadRequest)
	expect(t, do(t, r, "DELETE", "/api/transactions/1", nil), http.StatusInternalServerError)

	for _, q := range []string{"year=x&month=1", "year=2025", "year=2025&month=13", "year=2025&month=0"} {
		w := do(t, r, "GET", "/api/insights/monthly?"+q, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("GET /api/insights/monthly?%s = %d, want 400", q, w.Code)
		}
	}
	expect(t, do(t, r, "GET", "/api/insights/monthly", nil), http.StatusOK)
	expect(t, do(t, r, "GET", "/api/insights/monthly?year=2025&month=12", nil), http.StatusOK)
	expect(t, do(t, r, "GET", "/api/insights/dashboard", nil), http.StatusOK)
	p := decode[map[string]any](t, do(t, r, "GET", "/api/insights/current-period", nil))
	if p["label"] == nil || p["start_date"] == nil {
		t.Errorf("current period = %+v", p)
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}
