package main

import (
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/oronno/privateledger/internal/config"
	"github.com/oronno/privateledger/internal/handler"
	"github.com/oronno/privateledger/internal/middleware"
	"github.com/oronno/privateledger/internal/parser"
	"github.com/oronno/privateledger/internal/repository"
	"github.com/oronno/privateledger/internal/service"
)

// newApp wires repositories, services and handlers together and returns the
// fully configured HTTP router. It is separated from main() so the complete
// application can be exercised by integration tests against a temporary DB.
func newApp(db *sql.DB, cfg *config.Config, version string) *gin.Engine {
	// Initialize repositories
	accountRepo := repository.NewAccountRepository(db)
	transactionRepo := repository.NewTransactionRepository(db)
	categoryRepo := repository.NewCategoryRepository(db)
	patternRepo := repository.NewCategoryPatternRepository(db)
	importBatchRepo := repository.NewImportBatchRepository(db)

	// Initialize services
	ofxParser := parser.NewOFXParser()
	categorizer := service.NewCategorizer(patternRepo, transactionRepo)
	importService := service.NewImportService(ofxParser, transactionRepo, accountRepo, categorizer, importBatchRepo)
	insightsService := service.NewInsightsService(transactionRepo, categoryRepo, cfg)

	// Load patterns for categorizer
	if err := categorizer.LoadPatterns(); err != nil {
		slog.Warn("Failed to load categorizer patterns", slog.String("error", err.Error()))
	}

	// Initialize handlers
	accountHandler := handler.NewAccountHandler(accountRepo)
	transactionHandler := handler.NewTransactionHandler(transactionRepo)
	categoryHandler := handler.NewCategoryHandler(categoryRepo, patternRepo, categorizer)
	importHandler := handler.NewImportHandler(importService)
	importBatchHandler := handler.NewImportBatchHandler(importBatchRepo)
	insightsHandler := handler.NewInsightsHandler(insightsService, accountRepo)
	pageHandler := handler.NewPageHandler(embeddedFiles, accountRepo, transactionRepo, categoryRepo, patternRepo, insightsService, version)

	router := gin.New()

	// Add global middleware
	router.Use(gin.Recovery())

	// API routes with logging middleware
	api := router.Group("/api")
	api.Use(middleware.LoggingMiddleware())
	{
		// Account routes
		api.GET("/accounts", accountHandler.ListAccounts)
		api.GET("/accounts/:id", accountHandler.GetAccount)
		api.POST("/accounts", accountHandler.CreateAccount)
		api.PUT("/accounts/:id", accountHandler.UpdateAccount)
		api.DELETE("/accounts/:id", accountHandler.DeleteAccount)

		// Transaction routes
		api.GET("/transactions", transactionHandler.ListTransactions)
		api.GET("/transactions/:id", transactionHandler.GetTransaction)
		api.PATCH("/transactions/:id/category", transactionHandler.UpdateTransactionCategory)
		api.DELETE("/transactions/:id", transactionHandler.DeleteTransaction)

		// Category routes
		api.GET("/categories", categoryHandler.ListCategories)
		api.GET("/categories/:id", categoryHandler.GetCategory)
		api.POST("/categories", categoryHandler.CreateCategory)
		api.PUT("/categories/:id", categoryHandler.UpdateCategory)
		api.DELETE("/categories/:id", categoryHandler.DeleteCategory)
		api.POST("/categories/recategorize", categoryHandler.RecategorizeAll)

		// Pattern routes
		api.POST("/categories/:id/patterns", categoryHandler.AddPattern)
		api.DELETE("/patterns/:id", categoryHandler.DeletePattern)

		// Import routes
		api.POST("/import", importHandler.ImportOFX)
		api.POST("/import/validate", importHandler.ValidateOFX)

		// Import batch/history routes
		api.POST("/import/history", importBatchHandler.CreateBatch)
		api.GET("/import/history", importBatchHandler.ListBatches)
		api.GET("/import/history/:id", importBatchHandler.GetBatch)
		api.PUT("/import/history/:id", importBatchHandler.UpdateBatch)
		api.DELETE("/import/history/:id", importBatchHandler.DeleteBatch)

		// Insights routes
		api.GET("/insights/dashboard", insightsHandler.GetDashboard)
		api.GET("/insights/monthly", insightsHandler.GetMonthlySummary)
		api.GET("/insights/current-period", insightsHandler.GetCurrentPeriod)
	}

	// Serve static files
	staticFS, _ := fs.Sub(embeddedFiles, "web/static")
	router.StaticFS("/static", http.FS(staticFS))

	// Page routes (HTML)
	router.GET("/", pageHandler.Dashboard)
	router.GET("/onboarding", pageHandler.Onboarding)
	router.GET("/accounts", pageHandler.Accounts)
	router.GET("/categories", pageHandler.Categories)
	router.GET("/transactions", pageHandler.Transactions)
	router.GET("/import", pageHandler.Import)
	router.GET("/how-to-download", pageHandler.HowToDownload)
	router.GET("/about", pageHandler.About)

	return router
}
