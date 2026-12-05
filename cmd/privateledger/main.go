package main

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/gin-gonic/gin"
	"github.com/oronno/privateledger/internal/config"
	"github.com/oronno/privateledger/internal/database"
	"github.com/oronno/privateledger/internal/logger"
)

const (
	defaultConfigFile = "config.json"
	defaultDBFile     = "privateledger.db"
)

var (
	// Version is the application version (injected at build time)
	Version = "dev"
	// BuildTime is the build timestamp (injected at build time)
	BuildTime = "unknown"
)

func main() {
	// Determine config and database paths (relative to executable)
	execPath, err := os.Executable()
	if err != nil {
		log.Fatalf("Failed to get executable path: %v", err)
	}
	execDir := filepath.Dir(execPath)
	configPath := filepath.Join(execDir, defaultConfigFile)
	dbPath := filepath.Join(execDir, defaultDBFile)

	// Load configuration
	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Setup structured logging
	logFile, err := logger.Setup(cfg, execDir)
	if err != nil {
		log.Fatalf("Failed to setup logger: %v", err)
	}
	if logFile != nil {
		defer logFile.Close()
	}

	slog.Info("PrivateLedger starting",
		slog.String("version", Version),
		slog.String("build_time", BuildTime),
		slog.String("config_path", configPath),
		slog.String("database_path", dbPath),
		slog.Bool("file_logging", cfg.Logging.EnableFileLogging),
		slog.String("log_level", cfg.Logging.LogLevel),
	)

	// Open database
	db, err := database.Open(database.Config{Path: dbPath})
	if err != nil {
		slog.Error("Failed to open database", slog.String("error", err.Error()))
		log.Fatalf("Failed to open database: %v", err)
	}
	defer database.Close(db)

	slog.Info("Database initialized successfully")

	// Initialize Gin router
	if cfg.DebugMode {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
		// Disable Gin's default logger output to console
		gin.DisableConsoleColor()
	}

	router := newApp(db, cfg, Version)

	// Start server
	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	serverURL := fmt.Sprintf("http://localhost%s", addr)

	slog.Info("Starting server",
		slog.String("address", addr),
		slog.String("url", serverURL),
		slog.Bool("auto_open_browser", cfg.Server.AutoOpenBrowser),
	)

	// Auto-open browser if configured
	if cfg.Server.AutoOpenBrowser {
		go openBrowser(serverURL)
	}

	if err := router.Run(addr); err != nil {
		slog.Error("Failed to start server", slog.String("error", err.Error()))
		log.Fatalf("Failed to start server: %v", err)
	}
}

// openBrowser attempts to open the default browser to the given URL
func openBrowser(url string) {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		slog.Warn("Unable to open browser", slog.String("os", runtime.GOOS))
		return
	}

	if err := cmd.Start(); err != nil {
		slog.Warn("Failed to open browser", slog.String("error", err.Error()))
	}
}
