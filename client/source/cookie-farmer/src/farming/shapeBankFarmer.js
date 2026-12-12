const puppeteer = require('puppeteer');
const Redis = require('ioredis');
const CookieBankManager = require('../storage/cookieBankManager');

/**
 * Shape Bank Farmer
 *
 * Farms Shape Security headers continuously into Redis cookie bank
 * - 2 concurrent browser instances
 * - Browser rotation: Chrome → Thorium → Aloha
 * - Network rotation: localhost (first) → proxy rotation
 * - Randomized fingerprints per cycle
 * - 30-second farming cycles
 * - 800 max cookies with 300s TTL
 */
class ShapeBankFarmer {
  constructor(redisClient, config = {}) {
    this.redis = redisClient;
    this.cookieBank = new CookieBankManager(redisClient, {
      maxBankSize: config.maxBankSize || 800,
      cookieTTL: config.cookieTTL || 300, // 5 minutes
    });

    // Browser paths
    this.browsers = [
      {
        name: 'Chrome',
        path: 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
      },
      {
        name: 'Thorium',
        path: 'C:\\Users\\zarak\\AppData\\Local\\Thorium\\Application\\thorium.exe',
      },
      {
        name: 'Aloha',
        path: 'C:\\Users\\zarak\\AppData\\Local\\Aloha Mobile\\Aloha\\Application\\aloha.exe',
      },
    ];

    // SKU rotation for testing (available products)
    this.testSkus = [
      '82780909',
      '1001683907',
      '1002908306',
      '94721103',
    ];

    // Proxy list
    this.proxies = config.proxies || [];
    this.currentProxyIndex = 0;

    // Browser rotation tracking
    this.currentBrowserIndex = 0;

    // Farm configuration
    this.concurrentBrowsers = 2;
    this.cycleInterval = 30000; // 30 seconds
    this.harvestsBeforeCycle = 10; // Browser cycling frequency

    // Worker state
    this.workers = [];
    this.isRunning = false;
    this.totalHarvested = 0;
    this.activeExtensions = []; // Track proxy extensions for cleanup

    // Fingerprint tracking (prevent back-to-back repeats)
    this.lastUserAgent = null;
    this.lastViewport = null;
  }

  /**
   * Start farming with 2 concurrent browsers
   */
  async startFarming() {
    console.log('================================================================================');
    console.log('🌱 SHAPE BANK FARMER - STARTING');
    console.log('================================================================================');
    console.log('');
    console.log(`🔧 Configuration:`);
    console.log(`   - Concurrent Browsers: ${this.concurrentBrowsers}`);
    console.log(`   - Cycle Interval: ${this.cycleInterval / 1000}s`);
    console.log(`   - Browser Rotation: ${this.browsers.map(b => b.name).join(' → ')}`);
    console.log(`   - Network: localhost (first) → ${this.proxies.length} proxies`);
    console.log(`   - Cookie Bank: Max ${this.cookieBank.maxBankSize}, TTL ${this.cookieBank.cookieTTL}s`);
    console.log('');

    this.isRunning = true;

    // Set up graceful shutdown handlers
    const shutdownHandler = async () => {
      console.log('\n🛑 Received SIGINT, stopping farmer...');
      await this.stopFarming();
      process.exit(0);
    };

    process.on('SIGINT', shutdownHandler);
    process.on('SIGTERM', shutdownHandler);

    // Start 2 concurrent farming workers
    for (let i = 0; i < this.concurrentBrowsers; i++) {
      this.workers.push(
        this.farmingWorker(i + 1)
      );
    }

    // Show initial cookie bank status
    await this.showBankStats();

    // Wait for all workers (runs forever)
    await Promise.all(this.workers);
  }

  /**
   * Stop all farming workers
   */
  async stopFarming() {
    console.log('🛑 Stopping Shape Bank Farmer...');
    this.isRunning = false;

    // Wait a bit for workers to finish current cycle
    await new Promise(resolve => setTimeout(resolve, 2000));

    console.log('✅ Shape Bank Farmer stopped');
  }

  /**
   * Farming worker - runs continuously
   */
  async farmingWorker(workerId) {
    console.log(`🚀 Worker ${workerId}: Starting...`);

    let browser = null;

    while (this.isRunning) {
      try {
        // Add random jitter (0-1000ms) to desynchronize workers
        const jitter = Math.random() * 1000;
        await new Promise(resolve => setTimeout(resolve, jitter));

        // Launch new browser for each harvest (rotate after every successful 2x harvest)
        if (!browser) {
          // Get next browser in rotation (with worker-specific tracking)
          const browserConfig = this.getNextBrowser(workerId);
          const network = this.getNextNetwork(workerId);
          const fingerprint = this.generateFingerprint(workerId);

          console.log('');
          console.log(`🌐 Worker ${workerId}: Launching ${browserConfig.name}`);
          console.log(`   Network: ${network.type === 'proxy' ? network.displayUrl : 'localhost'}`);
          console.log(`   User Agent: ${fingerprint.userAgent.substring(0, 60)}...`);

          // Launch new browser
          browser = await this.launchBrowser(browserConfig, network, fingerprint);

          // Store network config for page authentication
          browser._networkConfig = network;
        }

        // Harvest Shape headers
        const shapeHeaders = await this.harvestShapeHeaders(browser, workerId);

        if (shapeHeaders) {
          // Store in cookie bank
          const cookieId = await this.cookieBank.storeCookie(shapeHeaders, {
            browser: browser._browserName || 'unknown',
            workerId: workerId,
            userAgent: (await browser.pages())[0]?._client?._targetInfo?.targetInfo?.url || 'unknown',
            proxy: browser._networkConfig?.host || 'localhost',
          });

          this.totalHarvested++;

          console.log(`✅ Worker ${workerId}: Harvest #1 complete (Total: ${this.totalHarvested})`);

          // Close browser immediately for rotation (cycle after each 2x harvest)
          console.log(`🔄 Worker ${workerId}: Cycling browser (rotating to next type)`);
          await this.forceCloseBrowser(browser, workerId);
          browser = null;

          // Show bank stats every 5 harvests
          if (this.totalHarvested % 5 === 0) {
            await this.showBankStats();
          }
        } else {
          console.log(`⚠️  Worker ${workerId}: No Shape headers captured`);
        }

        // No wait - cycle immediately for maximum throughput

      } catch (error) {
        const errorMsg = error.message;

        // Handle soft ban - immediately relaunch browser
        if (errorMsg.includes('SOFT_BAN_DETECTED')) {
          console.log(`⚠️  Worker ${workerId}: Soft ban detected - relaunching browser immediately`);

          // Close browser and cleanup
          if (browser) {
            try {
              const fs = require('fs');

              // Clean up proxy extension directory
              if (browser._proxyExtDir) {
                fs.rmSync(browser._proxyExtDir, { recursive: true, force: true });
              }

              // Clean up user data directory
              if (browser._userDataDir) {
                fs.rmSync(browser._userDataDir, { recursive: true, force: true });
              }

              await this.forceCloseBrowser(browser, workerId);
            } catch (e) {
              // Ignore close errors
            }
          }

          // Reset browser to trigger fresh launch
          browser = null;

          // Don't wait - continue immediately to next cycle
          continue;
        }

        // Handle proxy errors
        if (errorMsg.includes('ERR_NO_SUPPORTED_PROXIES') ||
            errorMsg.includes('ERR_PROXY_CONNECTION_FAILED') ||
            errorMsg.includes('ERR_TUNNEL_CONNECTION_FAILED')) {
          console.error(`❌ Worker ${workerId}: Proxy error: ${errorMsg}`);

          // Close browser and cleanup
          if (browser) {
            try {
              const fs = require('fs');

              // Clean up proxy extension directory
              if (browser._proxyExtDir) {
                fs.rmSync(browser._proxyExtDir, { recursive: true, force: true });
              }

              // Clean up user data directory
              if (browser._userDataDir) {
                fs.rmSync(browser._userDataDir, { recursive: true, force: true });
              }

              await this.forceCloseBrowser(browser, workerId);
            } catch (e) {
              // Ignore close errors
            }
          }

          // Reset to trigger new browser/proxy
          browser = null;

          // Wait briefly before retry
          await new Promise(resolve => setTimeout(resolve, 2000));
          continue;
        }

        // Other errors
        console.error(`❌ Worker ${workerId} error: ${errorMsg}`);

        // Close browser and cleanup on error
        if (browser) {
          try {
            const fs = require('fs');

            // Clean up proxy extension directory
            if (browser._proxyExtDir) {
              fs.rmSync(browser._proxyExtDir, { recursive: true, force: true });
            }

            // Clean up user data directory
            if (browser._userDataDir) {
              fs.rmSync(browser._userDataDir, { recursive: true, force: true });
            }

            await this.forceCloseBrowser(browser, workerId);
          } catch (e) {
            // Ignore close errors
          }
          browser = null;
        }

        // Wait before retry
        await new Promise(resolve => setTimeout(resolve, 5000));
      }
    }

    // Cleanup
    if (browser) {
      try {
        const fs = require('fs');

        // Clean up proxy extension directory
        if (browser._proxyExtDir) {
          fs.rmSync(browser._proxyExtDir, { recursive: true, force: true });
        }

        // Clean up user data directory
        if (browser._userDataDir) {
          fs.rmSync(browser._userDataDir, { recursive: true, force: true });
        }
      } catch (e) {
        // Ignore cleanup errors
      }

      await this.forceCloseBrowser(browser, workerId);
    }

    console.log(`✅ Worker ${workerId}: Stopped`);
  }

  /**
   * Launch browser with configuration
   */
  async launchBrowser(browserConfig, network, fingerprint) {
    const fs = require('fs');
    const path = require('path');
    const os = require('os');

    // Create temporary user data directory for browser isolation
    // This ensures each browser has independent cookies/cart/localStorage
    const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'chrome-profile-'));

    const args = [
      '--no-sandbox',
      '--disable-setuid-sandbox',
      '--disable-blink-features=AutomationControlled',
      '--disable-features=IsolateOrigins,site-per-process',
      `--window-size=${fingerprint.viewport.width},${fingerprint.viewport.height}`,
      `--user-data-dir=${userDataDir}`, // Isolate browser profile
    ];

    let proxyExtDir = null;

    // Create and load proxy extension if using proxy
    if (network.type === 'proxy' && network.host) {
      proxyExtDir = this.createProxyExtension({
        host: network.host,
        port: network.port,
        username: network.username,
        password: network.password,
      });

      console.log(`   📁 Loading proxy extension from: ${proxyExtDir}`);
      args.push(`--disable-extensions-except=${proxyExtDir}`);
      args.push(`--load-extension=${proxyExtDir}`);
    }

    const browser = await puppeteer.launch({
      headless: false, // Visible for Shape challenge solving
      executablePath: browserConfig.path,
      args: args,
      defaultViewport: fingerprint.viewport,
      ignoreDefaultArgs: ['--enable-automation'],
    });

    // Store directories and metadata for cleanup and logging
    browser._proxyExtDir = proxyExtDir;
    browser._userDataDir = userDataDir;
    browser._browserName = browserConfig.name;

    // Wait for proxy extension to initialize
    if (proxyExtDir) {
      console.log(`   ⏳ Waiting 3 seconds for proxy extension to initialize...`);
      await new Promise(resolve => setTimeout(resolve, 3000));
      console.log(`   ✅ Proxy extension active`);
    }

    return browser;
  }

  /**
   * Create Chrome proxy extension for authentication
   */
  createProxyExtension(proxy) {
    const fs = require('fs');
    const path = require('path');
    const os = require('os');

    // Create temporary directory
    const extDir = fs.mkdtempSync(path.join(os.tmpdir(), 'proxy-ext-'));

    // manifest.json
    const manifest = {
      version: "1.0.0",
      manifest_version: 2,
      name: "Proxy Auth",
      permissions: [
        "proxy",
        "tabs",
        "unlimitedStorage",
        "storage",
        "<all_urls>",
        "webRequest",
        "webRequestBlocking"
      ],
      background: {
        scripts: ["background.js"]
      },
      minimum_chrome_version: "22.0.0"
    };

    // background.js - Chrome extension that handles proxy authentication
    const background = `
var config = {
    mode: "fixed_servers",
    rules: {
        singleProxy: {
            scheme: "http",
            host: "${proxy.host}",
            port: parseInt(${proxy.port})
        },
        bypassList: ["localhost"]
    }
};

chrome.proxy.settings.set({value: config, scope: "regular"}, function() {});

function callbackFn(details) {
    return {
        authCredentials: {
            username: "${proxy.username}",
            password: "${proxy.password}"
        }
    };
}

chrome.webRequest.onAuthRequired.addListener(
    callbackFn,
    {urls: ["<all_urls>"]},
    ['blocking']
);`;

    // Write extension files
    fs.writeFileSync(path.join(extDir, 'manifest.json'), JSON.stringify(manifest, null, 2));
    fs.writeFileSync(path.join(extDir, 'background.js'), background);

    return extDir;
  }

  /**
   * Harvest Shape headers from Target add-to-cart flow
   */
  async harvestShapeHeaders(browser, workerId) {
    const page = await browser.newPage();

    // Apply fingerprint evasions
    await this.applyFingerprintEvasions(page);

    // Enable CDP for network monitoring
    const client = await page.target().createCDPSession();
    await client.send('Network.enable');

    let capturedHeaders = {};
    let headersCaptured = false;
    const requestIdToUrl = {}; // Track request IDs to URLs for ExtraInfo correlation

    // Set up network listener to track request IDs (initial event)
    // This matches shapeLoginFarmer.js pattern for robust header capture
    client.on('Network.requestWillBeSent', (params) => {
      const requestId = params.requestId;
      const url = params.request.url;
      const method = params.request.method;

      // Store URL for this request ID (for correlation with ExtraInfo event)
      requestIdToUrl[requestId] = { url, method };
    });

    // Listen for requestWillBeSentExtraInfo (GUARANTEED to have all headers including Shape headers)
    // Shape Security adds headers via JavaScript AFTER initial request, so we need ExtraInfo event
    client.on('Network.requestWillBeSentExtraInfo', (params) => {
      const requestId = params.requestId;
      const requestInfo = requestIdToUrl[requestId];

      if (!requestInfo) return; // Unknown request

      const { url, method } = requestInfo;

      // Look for cart_items POST (Shape headers present)
      if (url.includes('cart_items') && method === 'POST' && !headersCaptured) {
        console.log(`   ✅ Worker ${workerId}: Found cart_items POST in ExtraInfo! URL: ${url}`);

        // Capture ALL headers from ExtraInfo event (GUARANTEED complete headers)
        const headers = params.headers;
        for (const [key, value] of Object.entries(headers)) {
          capturedHeaders[key] = value;
        }

        headersCaptured = true;

        // Count Shape-specific headers for logging
        const shapeHeaderCount = Object.keys(capturedHeaders).filter(
          k => k.startsWith('x-gyjwza5z-') || k === 'x-application-mouse-tool-key'
        ).length;

        // Log sample of header keys for debugging
        const headerKeys = Object.keys(capturedHeaders);
        const sampleKeys = headerKeys.slice(0, 5).join(', ');

        console.log(`🔍 Worker ${workerId}: Captured ${headerKeys.length} total headers (${shapeHeaderCount} Shape headers)`);
        console.log(`   📋 Sample header keys: ${sampleKeys}${headerKeys.length > 5 ? '...' : ''}`);

        // If no Shape headers, log all header keys for debugging
        if (shapeHeaderCount === 0) {
          console.log(`   ⚠️  All header keys: ${headerKeys.join(', ')}`);
        }
      }
    });

    try {
      // Get random SKU for this harvest (using crypto for true randomness)
      const sku = this.getRandomSku(workerId);
      const productUrl = `https://www.target.com/p/pokemon-tcg-sv2a-scarlet-violet-151-booster-pack-3-pack-japanese-version/-/A-${sku}#lnk=sametab`;
      console.log(`🌐 Worker ${workerId}: Navigating to ${productUrl} (SKU: ${sku})`);

      await page.goto(productUrl, {
        waitUntil: 'networkidle2',
        timeout: 30000,
      });

      // Wait for page to fully load
      await new Promise(resolve => setTimeout(resolve, 3000));

      // PRIORITY CHECK: Try to find Add to Cart button FIRST before assuming soft ban
      // This prevents false positives from generic "not available" text on the page
      const addToCartSelectors = [
        'button[data-test="shipItButton"]',
        'button[data-test="orderPickupButton"]',
        'button[id*="addToCartButton"]',
        '[data-test="addToCartButton"]',
        'button[data-test*="addToCart"]',
        'button:has-text("Add to cart")',
      ];

      let buttonFound = false;
      let foundSelector = null;
      for (const selector of addToCartSelectors) {
        try {
          const element = await page.$(selector);
          if (element) {
            buttonFound = true;
            foundSelector = selector;
            break;
          }
        } catch (e) {
          // Try next selector
        }
      }

      // If button found, item is available - proceed with harvest
      if (buttonFound) {
        console.log(`✅ Worker ${workerId}: Item available (found button: ${foundSelector})`);

        // Step 1: Try to click "Shipping" button if it exists (for some products)
        const shippingSelectors = [
          'button[data-test="shippingButton"]',
          'button:has-text("Shipping")',
          '[data-test*="shipping"]',
        ];

        let shippingClicked = false;
        for (const selector of shippingSelectors) {
          try {
            await page.waitForSelector(selector, { timeout: 3000 });
            await page.click(selector);
            shippingClicked = true;
            console.log(`✅ Worker ${workerId}: Clicked Shipping button (${selector})`);

            // Wait for page to update after shipping selection
            await new Promise(resolve => setTimeout(resolve, 1000));
            break;
          } catch (e) {
            // Shipping button not found - that's okay, not all products need it
          }
        }

        // Step 2: Click the Add to Cart button we found
        try {
          await page.waitForSelector(foundSelector, { timeout: 5000 });
          await page.click(foundSelector);
          console.log(`✅ Worker ${workerId}: Clicked Add to Cart (${foundSelector})`);
        } catch (e) {
          console.log(`⚠️  Worker ${workerId}: Button found but click failed: ${e.message}`);
          return null;
        }
      } else {
        // Button NOT found - NOW check if it's a soft ban
        console.log(`⚠️  Worker ${workerId}: Add to Cart button not found (tried ${addToCartSelectors.length} selectors)`);
        console.log(`⚠️  Worker ${workerId}: Checking for soft ban...`);

        const softBanDetected = await this.checkForSoftBan(page);
        if (softBanDetected) {
          console.log(`⚠️  Worker ${workerId}: Soft ban confirmed - "This item is not available"`);
          // Don't close page here - let outer handler close entire browser with all tabs
          throw new Error('SOFT_BAN_DETECTED');
        } else {
          console.log(`⚠️  Worker ${workerId}: No soft ban detected, but button not found - possible page load issue`);
          return null;
        }
      }

      // Wait for network request to complete and Shape headers to be generated
      // Increased to 5 seconds to ensure x-gyjwza5z-a0 header is captured
      await new Promise(resolve => setTimeout(resolve, 5000));

      // ============================================================================
      // SECOND HARVEST: Remove from cart and click Add to Cart again
      // ============================================================================

      console.log(`🔄 Worker ${workerId}: Starting second harvest (removing from cart)`);

      // Store first harvest headers
      const firstHarvestHeaders = { ...capturedHeaders };
      const firstHarvestComplete = Object.keys(firstHarvestHeaders).length > 0;

      if (firstHarvestComplete) {
        // Store first harvest to cookie bank immediately
        try {
          await this.cookieBank.storeCookie(firstHarvestHeaders, {
            browser: this.browsers[this.currentBrowserIndex].name,
            workerId: workerId,
            proxy: this.proxies[this.currentProxyIndex]?.host || 'localhost',
          });
          console.log(`✅ Worker ${workerId}: First harvest stored to cookie bank`);
        } catch (storeError) {
          console.log(`⚠️  Worker ${workerId}: Failed to store first harvest: ${storeError.message}`);
        }

        // Now attempt second harvest
        try {
          // Reset capture variables for second harvest
          // Clear object without reassigning (CDP listeners reference this object)
          Object.keys(capturedHeaders).forEach(key => delete capturedHeaders[key]);
          headersCaptured = false;

          // Step 1: Close the "Added to cart" overlay by clicking X button
          const closeButtonSelectors = [
            'button[aria-label="close"]',
            'button.styles_ndsIconButtonClose__jkE_I',
            'button[class*="ndsIconButtonClose"]',
            'button[class*="close"]',
          ];

          let overlayCloseClicked = false;
          for (const selector of closeButtonSelectors) {
            try {
              await page.waitForSelector(selector, { timeout: 5000 });
              await page.click(selector);
              overlayCloseClicked = true;
              console.log(`✅ Worker ${workerId}: Closed "Added to cart" overlay (${selector})`);
              await new Promise(resolve => setTimeout(resolve, 2000));
              break;
            } catch (e) {
              // Try next selector
            }
          }

          if (!overlayCloseClicked) {
            throw new Error('Could not close "Added to cart" overlay');
          }

          // Step 2: Click the quantity button ("1 in cart")
          const quantityButton = await page.waitForSelector('button[data-test="custom-quantity-picker"]', { timeout: 5000 });
          await quantityButton.click();
          console.log(`✅ Worker ${workerId}: Clicked "1 in cart" button`);
          await new Promise(resolve => setTimeout(resolve, 1000));

          // Step 3: Wait for dropdown to appear and click "0" to remove item
          await page.waitForSelector('div[data-test="@nicollet/SelectCustom/Popover"]', { timeout: 5000 });
          const removeButton = await page.waitForSelector('a[aria-label="0"]', { timeout: 3000 });
          await removeButton.click();
          console.log(`✅ Worker ${workerId}: Clicked "0" to remove from cart`);
          await new Promise(resolve => setTimeout(resolve, 2000));

          // Step 4: Click Add to Cart again for second harvest
          clicked = false;
          for (const selector of addToCartSelectors) {
            try {
              await page.waitForSelector(selector, { timeout: 5000 });
              await page.click(selector);
              clicked = true;
              console.log(`✅ Worker ${workerId}: Clicked Add to Cart (SECOND HARVEST) (${selector})`);
              break;
            } catch (e) {
              // Try next selector
            }
          }

          if (clicked) {
            // Wait for second capture
            await new Promise(resolve => setTimeout(resolve, 5000));

            // Check if second harvest was successful
            if (Object.keys(capturedHeaders).length > 0) {
              console.log(`✅ Worker ${workerId}: Second harvest captured ${Object.keys(capturedHeaders).length} headers`);
            } else {
              console.log(`⚠️  Worker ${workerId}: Second harvest failed, keeping first harvest only`);
              // Restore first harvest headers (copy back into capturedHeaders object)
              Object.assign(capturedHeaders, firstHarvestHeaders);
            }
          } else {
            console.log(`⚠️  Worker ${workerId}: Could not click Add to Cart for second harvest`);
            // Restore first harvest headers (copy back into capturedHeaders object)
            Object.assign(capturedHeaders, firstHarvestHeaders);
          }

        } catch (error) {
          console.log(`⚠️  Worker ${workerId}: Second harvest error: ${error.message} - keeping first harvest`);
          // Restore first harvest headers on any error (copy back into capturedHeaders object)
          Object.assign(capturedHeaders, firstHarvestHeaders);
          // Don't close page here - let outer handler close entire browser with all tabs
        }
      } else {
        console.log(`⚠️  Worker ${workerId}: First harvest failed, skipping second harvest`);
      }

      // Don't close page here - let outer handler close entire browser with all tabs
      // This prevents leaving zombie about:blank tabs open

      // Check if we captured all required headers
      const requiredHeaders = [
        'x-gyjwza5z-a',
        'x-gyjwza5z-a0',
        'x-gyjwza5z-b',
        'x-gyjwza5z-c',
        'x-gyjwza5z-d',
        'x-gyjwza5z-f',
        'x-gyjwza5z-z',
      ];

      const missingHeaders = requiredHeaders.filter(h => !capturedHeaders[h]);

      if (missingHeaders.length > 0) {
        console.log(`⚠️  Worker ${workerId}: Missing headers: ${missingHeaders.join(', ')}`);
      }

      return Object.keys(capturedHeaders).length > 0 ? capturedHeaders : null;

    } catch (error) {
      console.error(`❌ Worker ${workerId}: Harvest error: ${error.message}`);

      // Don't close individual pages - let outer handler close entire browser with all tabs
      // This prevents leaving zombie about:blank tabs open

      // Re-throw error so outer handler can close browser
      throw error;
    }
  }

  /**
   * Force close browser - kills process if graceful close fails
   * Handles hung or zombie browser processes
   */
  async forceCloseBrowser(browser, workerId) {
    if (!browser) return;

    try {
      const browserProcess = browser.process();

      // Try graceful close with 2 second timeout
      const closePromise = browser.close();
      const timeoutPromise = new Promise((resolve) => setTimeout(resolve, 2000));

      await Promise.race([closePromise, timeoutPromise]);

      // If process still alive, force kill it
      if (browserProcess && !browserProcess.killed) {
        console.log(`⚠️  Worker ${workerId}: Browser process hung, force killing...`);
        browserProcess.kill('SIGKILL');

        // Wait briefly for process to die
        await new Promise((resolve) => setTimeout(resolve, 500));
      }
    } catch (e) {
      // If close fails, try to kill process directly
      try {
        const browserProcess = browser.process();
        if (browserProcess && !browserProcess.killed) {
          console.log(`⚠️  Worker ${workerId}: Killing unresponsive browser process...`);
          browserProcess.kill('SIGKILL');
        }
      } catch (killError) {
        console.error(`❌ Worker ${workerId}: Could not kill browser process:`, killError.message);
      }
    }
  }

  /**
   * Apply fingerprint evasions
   */
  async applyFingerprintEvasions(page) {
    // Hide webdriver
    await page.evaluateOnNewDocument(() => {
      Object.defineProperty(navigator, 'webdriver', {
        get: () => false,
      });
    });

    // Mock plugins
    await page.evaluateOnNewDocument(() => {
      Object.defineProperty(navigator, 'plugins', {
        get: () => [1, 2, 3, 4, 5],
      });
    });

    // Mock languages
    await page.evaluateOnNewDocument(() => {
      Object.defineProperty(navigator, 'languages', {
        get: () => ['en-US', 'en'],
      });
    });
  }

  /**
   * Check for soft ban indicators
   * ONLY checks specific error messages to avoid false positives
   */
  async checkForSoftBan(page) {
    try {
      // Check for SPECIFIC "This item is not available" text
      // Removed generic patterns like "Not available" to prevent false positives
      // (e.g. "Size not available", "Color not available", etc.)
      const pageContent = await page.content();

      if (pageContent.includes('This item is not available') ||
          pageContent.includes('This item isn\'t available')) {
        return true;
      }

      // Check for unavailable selectors
      const unavailableSelectors = [
        '[data-test="product-unavailable"]',
        '.styles__StyledErrorMessageContainer',
        '[data-test="error-message"]',
      ];

      for (const selector of unavailableSelectors) {
        const element = await page.$(selector);
        if (element) {
          return true;
        }
      }

      return false;
    } catch (error) {
      // If error checking, assume no ban
      return false;
    }
  }

  /**
   * Get next browser in sequence (Chrome → Thorium → Aloha → Chrome...)
   * Each worker maintains its own rotation sequence
   */
  getNextBrowser(workerId) {
    // Initialize worker-specific browser indices if not exists
    if (!this.workerBrowserIndices) {
      this.workerBrowserIndices = Array(this.concurrentBrowsers).fill(0);
    }

    const workerIndex = workerId - 1; // Convert to 0-based index
    const browserIndex = this.workerBrowserIndices[workerIndex];

    // Advance to next browser for this worker
    this.workerBrowserIndices[workerIndex] = (browserIndex + 1) % this.browsers.length;

    return this.browsers[browserIndex];
  }

  /**
   * Get next network configuration (localhost first, then proxies)
   * Each worker uses unique proxies (no sharing between concurrent workers)
   */
  getNextNetwork(workerId) {
    // Initialize worker-specific proxy indices if not exists
    if (!this.workerProxyIndices) {
      this.workerProxyIndices = Array(this.concurrentBrowsers).fill(0);
    }

    const workerIndex = workerId - 1; // Convert to 0-based index

    // First request per worker: localhost
    if (this.workerProxyIndices[workerIndex] === 0 && this.proxies.length > 0) {
      // Each worker starts at different proxy: Worker 1 → proxy 1, Worker 2 → proxy 2, etc.
      this.workerProxyIndices[workerIndex] = workerIndex + 1;
      return { type: 'localhost' };
    }

    // If no proxies, always localhost
    if (this.proxies.length === 0) {
      return { type: 'localhost' };
    }

    // Get current proxy for this worker
    const proxyIndex = this.workerProxyIndices[workerIndex] % this.proxies.length;
    const proxy = this.proxies[proxyIndex];

    // Advance by number of workers to avoid conflicts
    // Worker 1: 1→3→5→7... Worker 2: 2→4→6→8...
    this.workerProxyIndices[workerIndex] += this.concurrentBrowsers;

    // Return proxy configuration with auth details separate
    return {
      type: 'proxy',
      host: proxy.host,
      port: proxy.port,
      username: proxy.username || null,
      password: proxy.password || null,
      // Format for display only (DO NOT use in --proxy-server)
      displayUrl: proxy.username
        ? `${proxy.host}:${proxy.port} (authenticated)`
        : `${proxy.host}:${proxy.port}`,
    };
  }

  /**
   * Generate randomized fingerprint (prevents back-to-back repeats per worker)
   * Each worker maintains its own fingerprint history to avoid race conditions
   */
  generateFingerprint(workerId) {
    const userAgents = [
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/119.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:122.0) Gecko/20100101 Firefox/122.0',
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_2) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15',
    ];

    const viewports = [
      { width: 1920, height: 1080 },
      { width: 1366, height: 768 },
      { width: 1536, height: 864 },
      { width: 1280, height: 720 },
    ];

    // Initialize worker-specific fingerprint tracking if not exists
    if (!this.workerLastUA) {
      this.workerLastUA = Array(this.concurrentBrowsers).fill(null);
      this.workerLastViewport = Array(this.concurrentBrowsers).fill(null);
    }

    const workerIndex = workerId - 1; // Convert to 0-based index

    // Prevent back-to-back repeats of same user agent for THIS worker
    let userAgent;
    do {
      userAgent = userAgents[Math.floor(Math.random() * userAgents.length)];
    } while (this.workerLastUA[workerIndex] && userAgent === this.workerLastUA[workerIndex]);

    // Prevent back-to-back repeats of same viewport for THIS worker
    let viewport;
    do {
      viewport = viewports[Math.floor(Math.random() * viewports.length)];
    } while (this.workerLastViewport[workerIndex] && viewport.width === this.workerLastViewport[workerIndex].width);

    // Store for next comparison (per worker)
    this.workerLastUA[workerIndex] = userAgent;
    this.workerLastViewport[workerIndex] = viewport;

    return {
      userAgent,
      viewport,
    };
  }

  /**
   * Get random SKU from test list
   * Uses crypto for true randomness to avoid worker synchronization
   */
  getRandomSku(workerId) {
    const crypto = require('crypto');
    const randomBytes = crypto.randomBytes(4);
    const randomValue = randomBytes.readUInt32BE(0);
    const index = randomValue % this.testSkus.length;
    return this.testSkus[index];
  }

  /**
   * Show cookie bank statistics with detailed info
   */
  async showBankStats() {
    const stats = await this.cookieBank.getBankStats();

    if (stats) {
      console.log('');
      console.log('━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');
      console.log('🍪 COOKIE BANK STATUS');
      console.log('━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');

      // Capacity and quality
      const utilizationBar = '█'.repeat(Math.floor(stats.utilizationPercent / 5)) + '░'.repeat(20 - Math.floor(stats.utilizationPercent / 5));
      console.log(`📊 Capacity: ${stats.totalCookies}/${stats.maxBankSize} [${utilizationBar}] ${stats.utilizationPercent}%`);

      // Format quality score (show N/A when bank is empty)
      const qualityStr = stats.totalCookies > 0 && !isNaN(stats.avgQuality)
        ? stats.avgQuality.toFixed(2)
        : 'N/A';
      console.log(`⭐ Avg Quality: ${qualityStr}/1.00`);

      // Usage stats
      const usedCount = stats.totalCookies - stats.unusedCookies;
      console.log(`🆕 Unused: ${stats.unusedCookies} | 🔄 Used: ${usedCount}`);

      // Expiration tracking
      if (stats.avgTtl > 0) {
        const ttlMinutes = Math.floor(stats.avgTtl / 60);
        const ttlSeconds = stats.avgTtl % 60;
        console.log(`⌛ Avg TTL: ${ttlMinutes}m ${ttlSeconds}s | ⏰ Expiring Soon (<60s): ${stats.expiringCount}`);
      }

      if (stats.usageStats.totalRequests > 0) {
        console.log(`✅ Success Rate: ${stats.usageStats.successRate}% (${stats.usageStats.totalSuccess}/${stats.usageStats.totalRequests} requests)`);
      } else {
        console.log(`✅ Success Rate: N/A (no usage yet)`);
      }

      // Browser distribution
      if (Object.keys(stats.browserCounts).length > 0) {
        console.log('');
        console.log('🌐 Browser Distribution:');
        for (const [browser, count] of Object.entries(stats.browserCounts)) {
          const percentage = ((count / stats.totalCookies) * 100).toFixed(0);
          console.log(`   - ${browser}: ${count} (${percentage}%)`);
        }
      }

      // Warnings
      if (stats.avgQuality < 0.7 && stats.totalCookies > 0) {
        console.log('');
        console.log(`⚠️  WARNING: Low average quality (${stats.avgQuality.toFixed(2)}) - cookies may be less effective`);
      }

      if (stats.utilizationPercent > 90) {
        console.log('');
        console.log(`⚠️  WARNING: Bank nearly full (${stats.utilizationPercent}%) - old cookies will expire soon`);
      }

      console.log('━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');
      console.log('');
    }
  }

  /**
   * Load proxies from proxiesMain.txt
   */
  static async loadProxies() {
    const fs = require('fs');

    try {
      const proxyFile = 'C:\\Users\\zarak\\Desktop\\automatecookies\\target_checkout_bot\\proxiesMain.txt';
      const content = fs.readFileSync(proxyFile, 'utf-8');

      const proxies = [];
      const lines = content.split('\n');

      for (const line of lines) {
        const trimmed = line.trim();
        if (!trimmed || trimmed.startsWith('#')) continue;

        const parts = trimmed.split(':');

        if (parts.length === 4) {
          // Format: host:port:username:password
          proxies.push({
            host: parts[0],
            port: parts[1],
            username: parts[2],
            password: parts[3],
          });
        } else if (parts.length === 2) {
          // Format: host:port
          proxies.push({
            host: parts[0],
            port: parts[1],
          });
        }
      }

      console.log(`✅ Loaded ${proxies.length} proxies from proxiesMain.txt`);
      return proxies;

    } catch (error) {
      console.warn(`⚠️  Could not load proxiesMain.txt: ${error.message}`);
      console.log('📌 Using localhost only');
      return [];
    }
  }
}

module.exports = ShapeBankFarmer;
