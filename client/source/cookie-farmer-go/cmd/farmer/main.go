package main

import (
	"cookie-farmer-go/internal/browser"
	"cookie-farmer-go/internal/config"
	"cookie-farmer-go/internal/fingerprint"
	"cookie-farmer-go/internal/harvest"
	"cookie-farmer-go/internal/storage"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.uber.org/zap"
)

func main() {
	// Parse command line flags
	configPath := flag.String("config", "configs/farmer.yaml", "Path to configuration file")
	flag.Parse()

	// Initialize logger
	logger, _ := zap.NewProduction()
	defer logger.Sync()

	logger.Info("🌾 TARGET COOKIE FARMER v2.0 (Go + BrowserForge)")

	// Load configuration
	cfg, err := config.LoadConfig(*configPath)
	if err != nil {
		logger.Fatal("Failed to load config", zap.Error(err))
	}

	logger.Info("Configuration loaded",
		zap.Int("concurrent_browsers", cfg.Farmer.ConcurrentBrowsers),
		zap.Int("cycle_after", cfg.Farmer.CycleAfterHarvests),
		zap.Bool("headless", cfg.Farmer.Headless))

	// Connect to Redis
	redisClient, err := storage.NewRedisClient(&cfg.Redis, logger)
	if err != nil {
		logger.Fatal("Failed to connect to Redis", zap.Error(err))
	}
	defer redisClient.Close()

	// Check initial pool size
	poolSize, _ := redisClient.GetPoolSize()
	logger.Info("Current cookie pool size", zap.Int64("count", poolSize))

	// Create fingerprint generator
	fpGen, err := fingerprint.NewGenerator()
	if err != nil {
		logger.Fatal("Failed to create fingerprint generator", zap.Error(err))
	}

	logger.Info("BrowserForge fingerprint generator initialized")

	// Create browser manager
	browserMgr := browser.NewManager(&cfg.Browser, cfg.Farmer.CycleAfterHarvests, cfg.Farmer.Headless, logger)

	// Create harvester
	harvester := harvest.NewHarvester(cfg.Target.BaseURL, logger)

	// Setup graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Start farming goroutines
	var wg sync.WaitGroup
	stopChan := make(chan struct{})

	for i := 0; i < cfg.Farmer.ConcurrentBrowsers; i++ {
		wg.Add(1)
		go func(farmerID int) {
			defer wg.Done()
			runFarmer(farmerID, fpGen, browserMgr, harvester, redisClient, stopChan, logger)
		}(i)
	}

	logger.Info("Farming started",
		zap.Int("farmers", cfg.Farmer.ConcurrentBrowsers))

	// Wait for shutdown signal
	<-sigChan
	logger.Info("Shutdown signal received, stopping farmers...")

	// Stop farmers
	close(stopChan)

	// Wait for farmers to finish
	wg.Wait()

	// Close all browsers
	browserMgr.CloseAll()

	logger.Info("Cookie farmer shutdown complete")
}

// runFarmer runs a single farmer goroutine
func runFarmer(
	id int,
	fpGen *fingerprint.Generator,
	browserMgr *browser.Manager,
	harvester *harvest.Harvester,
	redisClient *storage.RedisClient,
	stopChan <-chan struct{},
	logger *zap.Logger,
) {
	logger.Info("Farmer started", zap.Int("farmer_id", id))

	var currentBrowser *browser.BrowserInstance

	for {
		select {
		case <-stopChan:
			// Shutdown requested
			if currentBrowser != nil {
				browserMgr.CloseBrowser(currentBrowser)
			}
			logger.Info("Farmer stopped", zap.Int("farmer_id", id))
			return

		default:
			// Check if we need to create/cycle browser
			if currentBrowser == nil {
				// Create new browser with fresh fingerprint
				fp, err := fpGen.Generate()
				if err != nil {
					logger.Error("Failed to generate fingerprint",
						zap.Int("farmer_id", id),
						zap.Error(err))
					time.Sleep(5 * time.Second)
					continue
				}

				currentBrowser, err = browserMgr.CreateBrowser(fp)
				if err != nil {
					logger.Error("Failed to create browser",
						zap.Int("farmer_id", id),
						zap.Error(err))
					time.Sleep(5 * time.Second)
					continue
				}

				logger.Info("New browser created",
					zap.Int("farmer_id", id),
					zap.String("browser_id", currentBrowser.ID))
			}

			// Perform harvest
			err := performHarvest(id, currentBrowser, browserMgr, harvester, redisClient, logger)
			if err != nil {
				logger.Error("Harvest failed",
					zap.Int("farmer_id", id),
					zap.Error(err))

				// Close failed browser
				browserMgr.CloseBrowser(currentBrowser)
				currentBrowser = nil
				time.Sleep(5 * time.Second)
				continue
			}

			// Check if we should cycle browser
			shouldCycle := browserMgr.IncrementHarvestCount(currentBrowser)
			if shouldCycle {
				logger.Info("Cycling browser",
					zap.Int("farmer_id", id),
					zap.String("browser_id", currentBrowser.ID),
					zap.Int("harvests", currentBrowser.HarvestCount))

				browserMgr.CloseBrowser(currentBrowser)
				currentBrowser = nil
			}

			// Wait before next harvest
			time.Sleep(time.Duration(10+id*2) * time.Second)
		}
	}
}

// performHarvest executes a single harvest operation
func performHarvest(
	farmerID int,
	browserInstance *browser.BrowserInstance,
	browserMgr *browser.Manager,
	harvester *harvest.Harvester,
	redisClient *storage.RedisClient,
	logger *zap.Logger,
) error {
	logger.Info("Starting harvest",
		zap.Int("farmer_id", farmerID),
		zap.String("browser_id", browserInstance.ID))

	// Get new page
	page, err := browserMgr.GetPage(browserInstance)
	if err != nil {
		return fmt.Errorf("failed to get page: %w", err)
	}
	defer page.Close()

	// Perform harvest
	result, err := harvester.Harvest(page)
	if err != nil {
		return fmt.Errorf("harvest failed: %w", err)
	}

	if !result.Success {
		return fmt.Errorf("harvest unsuccessful")
	}

	// Store cookies with fingerprint
	cookieData := &storage.CookieData{
		Cookies:     result.Cookies,
		Fingerprint: browserInstance.Fingerprint,
		Proxy:       nil, // TODO: Add proxy info when proxy rotation implemented
		SensorData:  result.SensorData,
		Metadata: storage.CookieMetadata{
			Source: fmt.Sprintf("farmer_%d", farmerID),
		},
	}

	err = redisClient.StoreCookie(cookieData)
	if err != nil {
		return fmt.Errorf("failed to store cookies: %w", err)
	}

	logger.Info("Harvest successful",
		zap.Int("farmer_id", farmerID),
		zap.Int("cookies_collected", len(result.Cookies)),
		zap.Float64("quality", cookieData.Metadata.QualityScore))

	return nil
}
