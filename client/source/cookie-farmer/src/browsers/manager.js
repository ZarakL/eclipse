/**
 * Browser Manager - Professional Chrome Browser Pool Management
 * 
 * Handles:
 * - Multiple Chrome instances with unique fingerprints
 * - Browser cycling (close/reopen for fresh fingerprints)
 * - Resource management and cleanup
 * - Windows Chrome executable path detection
 */

const puppeteer = require('puppeteer-extra');
const path = require('path');
const fs = require('fs');
const os = require('os');

class BrowserManager {
  constructor(logger) {
    this.logger = logger;
    this.activeBrowsers = new Map();
    this.browserPool = [];
    this.maxConcurrentBrowsers = 2; // As requested by user
    this.browserCycleCount = 0;
    this.maxCyclesBeforeRestart = 10; // Restart browser after 10 cookie harvests
    
    // Chrome executable paths for different systems
    this.chromeExecutablePaths = this.detectChromeExecutable();
    
    // Browser configuration
    this.browserConfig = {
      headless: process.env.FARMER_HEADLESS !== 'false', // Default to headless
      defaultViewport: null,
      args: [
        '--no-sandbox',
        '--disable-setuid-sandbox',
        '--disable-dev-shm-usage',
        '--disable-accelerated-2d-canvas',
        '--no-first-run',
        '--no-zygote',
        '--single-process', // Important for Windows
        '--disable-gpu',
        '--disable-blink-features=AutomationControlled',
        '--disable-features=VizDisplayCompositor',
        '--disable-web-security',
        '--disable-features=TranslateUI',
        '--disable-ipc-flooding-protection',
        '--window-size=1366,768',
        '--user-agent=Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36'
      ]
    };

    this.logger.info('Browser Manager initialized', {
      maxConcurrentBrowsers: this.maxConcurrentBrowsers,
      chromeExecutable: this.chromeExecutablePaths.chrome,
      headless: this.browserConfig.headless
    });
  }

  /**
   * Detect Chrome executable paths across different systems
   */
  detectChromeExecutable() {
    const possiblePaths = {
      windows: [
        'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe', // User specified path
        'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
        path.join(os.homedir(), 'AppData\\Local\\Google\\Chrome\\Application\\chrome.exe')
      ],
      linux: [
        '/usr/bin/google-chrome',
        '/usr/bin/google-chrome-stable',
        '/usr/bin/chromium-browser',
        '/snap/bin/chromium'
      ],
      darwin: [
        '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
      ]
    };

    const platform = process.platform;
    let paths = [];

    if (platform === 'win32') {
      paths = possiblePaths.windows;
    } else if (platform === 'linux') {
      paths = possiblePaths.linux;
    } else if (platform === 'darwin') {
      paths = possiblePaths.darwin;
    }

    // Find the first existing executable
    for (const execPath of paths) {
      try {
        if (fs.existsSync(execPath)) {
          this.logger.info(`Found Chrome executable at: ${execPath}`);
          return {
            chrome: execPath,
            platform: platform
          };
        }
      } catch (error) {
        this.logger.debug(`Could not access ${execPath}:`, error.message);
      }
    }

    // If no Chrome found, log warning but continue (Puppeteer will use bundled Chromium)
    this.logger.warn('Chrome executable not found, will use bundled Chromium');
    return {
      chrome: null,
      platform: platform
    };
  }

  async initialize() {
    try {
      this.logger.info('Initializing Browser Manager...');

      // Test browser launch
      const testBrowser = await this.createSingleBrowser('test');
      if (testBrowser) {
        await testBrowser.close();
        this.logger.info('Browser test successful');
      }

      this.logger.info('Browser Manager initialized successfully');
    } catch (error) {
      this.logger.error('Failed to initialize Browser Manager:', error);
      throw error;
    }
  }

  /**
   * Create a browser instance with specified profile
   */
  async createBrowser(profile) {
    const browserId = `browser_${Date.now()}_${Math.random().toString(36).substr(2, 9)}`;
    
    try {
      this.logger.debug(`Creating browser instance: ${browserId}`);

      const browser = await this.createSingleBrowser(browserId, profile);
      
      // Track this browser
      this.activeBrowsers.set(browserId, {
        browser: browser,
        profile: profile,
        createdAt: Date.now(),
        cycleCount: 0
      });

      this.logger.debug(`Browser ${browserId} created successfully`);
      return browser;

    } catch (error) {
      this.logger.error(`Failed to create browser ${browserId}:`, error);
      throw error;
    }
  }

  /**
   * Create a single browser instance with configuration
   */
  async createSingleBrowser(browserId, profile = null) {
    const config = { ...this.browserConfig };

    // Use Chrome executable if available
    if (this.chromeExecutablePaths.chrome) {
      config.executablePath = this.chromeExecutablePaths.chrome;
    }

    // Create unique user data directory for each browser
    const tempDir = os.tmpdir();
    const userDataDir = path.join(tempDir, `chrome_${browserId}`);
    config.args.push(`--user-data-dir=${userDataDir}`);

    // Apply profile-specific settings
    if (profile) {
      // Custom viewport
      if (profile.viewport) {
        config.args.push(`--window-size=${profile.viewport.width},${profile.viewport.height}`);
      }

      // Custom user agent
      if (profile.userAgent) {
        config.args.push(`--user-agent=${profile.userAgent}`);
      }

      // Proxy support (for future implementation)
      if (profile.proxy) {
        config.args.push(`--proxy-server=${profile.proxy}`);
      }
    }

    // Additional args for professional cookie farming
    config.args.push(
      '--disable-backgrounding-occluded-windows',
      '--disable-renderer-backgrounding',
      '--disable-features=TranslateUI',
      '--disable-features=Translate',
      '--no-default-browser-check',
      '--disable-extensions',
      '--disable-plugins',
      '--mute-audio'
    );

    this.logger.debug(`Launching browser with config:`, {
      executablePath: config.executablePath || 'bundled',
      headless: config.headless,
      userDataDir: userDataDir.substring(userDataDir.lastIndexOf(path.sep) + 1),
      argsCount: config.args.length
    });

    const browser = await puppeteer.launch(config);

    // Set up browser event handlers
    browser.on('disconnected', () => {
      this.logger.debug(`Browser ${browserId} disconnected`);
      this.activeBrowsers.delete(browserId);
    });

    return browser;
  }

  /**
   * Get or create browsers for concurrent farming
   */
  async getBrowsers(count = 2) {
    const browsers = [];

    // Clean up any dead browsers
    await this.cleanupDeadBrowsers();

    // Create browsers up to the requested count
    for (let i = 0; i < count; i++) {
      try {
        // Generate unique profile for each browser
        const profile = this.generateUniqueProfile();
        const browser = await this.createBrowser(profile);
        browsers.push({
          browser: browser,
          profile: profile,
          id: `farming_${i}_${Date.now()}`
        });

        // Small delay between browser launches
        if (i < count - 1) {
          await this.delay(1000);
        }

      } catch (error) {
        this.logger.error(`Failed to create browser ${i}:`, error);
        // Continue with other browsers
      }
    }

    this.logger.info(`Created ${browsers.length} browsers for farming`);
    return browsers;
  }

  /**
   * Generate unique browser profile for fingerprint diversity
   */
  generateUniqueProfile() {
    const userAgents = [
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/119.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36',
      'Mozilla/5.0 (Windows NT 11.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36'
    ];

    const viewports = [
      { width: 1366, height: 768 },
      { width: 1920, height: 1080 },
      { width: 1440, height: 900 },
      { width: 1536, height: 864 }
    ];

    return {
      browserType: 'chrome',
      userAgent: userAgents[Math.floor(Math.random() * userAgents.length)],
      viewport: viewports[Math.floor(Math.random() * viewports.length)],
      fingerprint: this.generateFingerprint(),
      createdAt: Date.now()
    };
  }

  /**
   * Generate random fingerprint data
   */
  generateFingerprint() {
    const languages = ['en-US', 'en', 'en-GB'];
    const platforms = ['Win32', 'Win64'];
    
    const screens = [
      { width: 1366, height: 768 },
      { width: 1920, height: 1080 },
      { width: 1440, height: 900 },
      { width: 1536, height: 864 }
    ];

    const webglVendors = [
      'Google Inc. (Intel)',
      'Google Inc. (NVIDIA)',
      'Google Inc. (AMD)'
    ];

    const webglRenderers = [
      'ANGLE (Intel, Intel(R) HD Graphics Family Direct3D11 vs_5_0 ps_5_0, D3D11)',
      'ANGLE (NVIDIA, NVIDIA GeForce GTX 1060 6GB Direct3D11 vs_5_0 ps_5_0, D3D11)',
      'ANGLE (AMD, AMD Radeon RX 580 Series Direct3D11 vs_5_0 ps_5_0, D3D11)'
    ];

    const screen = screens[Math.floor(Math.random() * screens.length)];

    return {
      language: languages[Math.floor(Math.random() * languages.length)],
      languages: languages,
      platform: platforms[Math.floor(Math.random() * platforms.length)],
      screen: screen,
      webgl: {
        vendor: webglVendors[Math.floor(Math.random() * webglVendors.length)],
        renderer: webglRenderers[Math.floor(Math.random() * webglRenderers.length)]
      },
      timezone: 'America/New_York',
      cookieEnabled: true,
      doNotTrack: null
    };
  }

  /**
   * Cycle browsers - close old ones and create fresh instances
   */
  async cycleBrowsers(browsers) {
    this.logger.info('Starting browser cycling for fresh fingerprints');
    
    const newBrowsers = [];

    // Close existing browsers
    for (const browserInfo of browsers) {
      try {
        await browserInfo.browser.close();
        this.logger.debug(`Closed browser ${browserInfo.id}`);
      } catch (error) {
        this.logger.warn(`Error closing browser ${browserInfo.id}:`, error.message);
      }
    }

    // Small delay before creating new browsers
    await this.delay(2000);

    // Create fresh browsers
    const freshBrowsers = await this.getBrowsers(browsers.length);
    
    this.browserCycleCount++;
    this.logger.info(`Browser cycling completed. Cycle count: ${this.browserCycleCount}`);
    
    return freshBrowsers;
  }

  /**
   * Clean up dead or disconnected browsers
   */
  async cleanupDeadBrowsers() {
    const deadBrowserIds = [];

    for (const [browserId, browserInfo] of this.activeBrowsers) {
      try {
        const isConnected = browserInfo.browser.isConnected();
        if (!isConnected) {
          deadBrowserIds.push(browserId);
        }
      } catch (error) {
        deadBrowserIds.push(browserId);
      }
    }

    for (const browserId of deadBrowserIds) {
      this.activeBrowsers.delete(browserId);
      this.logger.debug(`Removed dead browser: ${browserId}`);
    }

    if (deadBrowserIds.length > 0) {
      this.logger.info(`Cleaned up ${deadBrowserIds.length} dead browsers`);
    }
  }

  /**
   * Check if browsers need cycling based on usage
   */
  shouldCycleBrowsers() {
    return this.browserCycleCount > 0 && 
           this.browserCycleCount % this.maxCyclesBeforeRestart === 0;
  }

  /**
   * Get browser manager status
   */
  getStatus() {
    return {
      activeBrowsers: this.activeBrowsers.size,
      maxConcurrentBrowsers: this.maxConcurrentBrowsers,
      browserCycleCount: this.browserCycleCount,
      chromeExecutable: this.chromeExecutablePaths.chrome,
      platform: this.chromeExecutablePaths.platform,
      headless: this.browserConfig.headless
    };
  }

  /**
   * Cleanup all browsers and resources
   */
  async cleanup() {
    this.logger.info('Cleaning up Browser Manager...');

    const cleanupPromises = [];
    
    for (const [browserId, browserInfo] of this.activeBrowsers) {
      cleanupPromises.push(
        browserInfo.browser.close().catch(error => {
          this.logger.warn(`Error closing browser ${browserId}:`, error.message);
        })
      );
    }

    await Promise.all(cleanupPromises);
    this.activeBrowsers.clear();

    this.logger.info('Browser Manager cleanup completed');
  }

  delay(ms) {
    return new Promise(resolve => setTimeout(resolve, ms));
  }
}

module.exports = BrowserManager;