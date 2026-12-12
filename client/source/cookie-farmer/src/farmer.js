/**
 * Farm Manager - Core cookie farming logic
 * 
 * Handles:
 * - Browser pool management
 * - Shape sensor data collection
 * - Cookie quality scoring
 * - Concurrent farming operations
 */

const puppeteer = require('puppeteer-extra');
const StealthPlugin = require('puppeteer-extra-plugin-stealth');
const AnonymizePlugin = require('puppeteer-extra-plugin-anonymize-ua');
const UserAgent = require('user-agents');
const { v4: uuidv4 } = require('uuid');

const BrowserManager = require('./browsers/manager');
const ShapeSensor = require('./shape/sensor');
const FingerprintGenerator = require('./browsers/fingerprints');

// Add stealth plugin
puppeteer.use(StealthPlugin());
puppeteer.use(AnonymizePlugin());

class FarmManager {
  constructor(redisClient, logger) {
    this.redisClient = redisClient;
    this.logger = logger;
    this.browserManager = new BrowserManager(logger);
    this.shapeSensor = new ShapeSensor(logger);
    this.fingerprintGenerator = new FingerprintGenerator();
    
    this.isRunning = false;
    this.activeFarms = new Map();
    this.stats = {
      totalCookies: 0,
      successfulCookies: 0,
      failedCookies: 0,
      averageQuality: 0,
      lastRun: null,
      totalRuntime: 0
    };
    
    // Configuration
    this.config = {
      maxConcurrentBrowsers: parseInt(process.env.FARMER_CONCURRENT_BROWSERS) || 4,
      targetURL: 'https://www.target.com',
      farmingInterval: parseInt(process.env.FARMING_INTERVAL) || 900000, // 15 minutes
      minCookiePool: parseInt(process.env.FARMER_MIN_COOKIES) || 50,
      maxCookiePool: parseInt(process.env.FARMER_MAX_COOKIES) || 200,
      cookieMaxAge: parseInt(process.env.COOKIE_MAX_AGE) || 3600, // 1 hour
      qualityThreshold: parseFloat(process.env.COOKIE_QUALITY_THRESHOLD) || 0.7,
      browserTypes: (process.env.FARMER_BROWSER_TYPES || 'chrome,edge,brave').split(','),
      headless: process.env.FARMER_HEADLESS === 'true',
      proxyRotation: process.env.FARMER_PROXY_ROTATION === 'true'
    };
  }

  async initialize() {
    this.logger.info('Initializing Farm Manager...');
    
    try {
      await this.browserManager.initialize();
      await this.shapeSensor.initialize();
      
      this.logger.info('Farm Manager initialized successfully', {
        config: this.config
      });
    } catch (error) {
      this.logger.error('Failed to initialize Farm Manager:', error);
      throw error;
    }
  }

  async startFarming() {
    if (this.isRunning) {
      throw new Error('Farming is already running');
    }

    this.isRunning = true;
    this.logger.info('Starting cookie farming operation');

    // Initial farming cycle
    await this.runFarmingCycle();
    
    // Set up periodic farming
    this.farmingInterval = setInterval(async () => {
      try {
        await this.runFarmingCycle();
      } catch (error) {
        this.logger.error('Farming cycle error:', error);
      }
    }, this.config.farmingInterval);
  }

  async stopFarming() {
    this.isRunning = false;
    
    if (this.farmingInterval) {
      clearInterval(this.farmingInterval);
      this.farmingInterval = null;
    }

    // Stop all active farming operations
    for (const [farmId, farm] of this.activeFarms) {
      try {
        await farm.stop();
        this.activeFarms.delete(farmId);
      } catch (error) {
        this.logger.error(`Error stopping farm ${farmId}:`, error);
      }
    }

    this.logger.info('Cookie farming stopped');
  }

  async runFarmingCycle() {
    const startTime = Date.now();
    this.stats.lastRun = new Date();
    
    try {
      this.logger.info('Starting farming cycle');
      
      // Check current cookie pool status
      const poolStats = await this.redisClient.getCookiePoolStats();
      this.logger.info('Current cookie pool stats:', poolStats);

      // Determine how many cookies we need
      const targetCookies = Math.max(
        this.config.minCookiePool - poolStats.total,
        0
      );

      if (targetCookies === 0) {
        this.logger.info('Cookie pool is sufficiently stocked, skipping farming');
        return;
      }

      this.logger.info(`Need to generate ${targetCookies} cookies`);

      // Generate cookies concurrently
      const results = await this.generateCookies(targetCookies);
      
      // Update stats
      this.stats.totalCookies += results.success + results.failed;
      this.stats.successfulCookies += results.success;
      this.stats.failedCookies += results.failed;
      this.stats.totalRuntime += Date.now() - startTime;

      this.logger.info('Farming cycle completed', {
        duration: Date.now() - startTime,
        generated: results.success,
        failed: results.failed,
        stats: this.stats
      });

    } catch (error) {
      this.logger.error('Farming cycle failed:', error);
      throw error;
    }
  }

  async generateCookies(count, profileType = 'random') {
    const farmPromises = [];
    const batchSize = Math.min(count, this.config.maxConcurrentBrowsers);
    const results = {
      success: 0,
      failed: 0,
      results: []
    };

    this.logger.info(`Generating ${count} cookies in batches of ${batchSize}`);

    // Process in batches to avoid overwhelming the system
    for (let i = 0; i < count; i += batchSize) {
      const currentBatch = Math.min(batchSize, count - i);
      const batchPromises = [];

      for (let j = 0; j < currentBatch; j++) {
        batchPromises.push(this.farmSingleCookie(profileType));
      }

      try {
        const batchResults = await Promise.allSettled(batchPromises);
        
        for (const result of batchResults) {
          if (result.status === 'fulfilled' && result.value.success) {
            results.success++;
            results.results.push(result.value);
          } else {
            results.failed++;
            results.results.push({
              success: false,
              error: result.reason || result.value?.error
            });
          }
        }

        // Small delay between batches
        if (i + batchSize < count) {
          await this.delay(2000);
        }

      } catch (error) {
        this.logger.error(`Batch farming error:`, error);
        results.failed += currentBatch;
      }
    }

    this.logger.info('Cookie generation completed', results);
    return results;
  }

  async farmSingleCookie(profileType = 'random') {
    const farmId = uuidv4();
    const startTime = Date.now();
    
    let browser = null;
    let page = null;

    try {
      this.logger.debug(`Starting cookie farm ${farmId}`);

      // Generate random fingerprint and profile
      const profile = this.fingerprintGenerator.generateProfile(profileType);
      this.logger.debug(`Generated profile for farm ${farmId}:`, {
        browserType: profile.browserType,
        os: profile.os,
        userAgent: profile.userAgent.substring(0, 50) + '...'
      });

      // Launch browser with profile
      browser = await this.browserManager.createBrowser(profile);
      page = await browser.newPage();

      // Track this farm
      this.activeFarms.set(farmId, { browser, page, profile });

      // Set up page with fingerprint
      await this.setupPage(page, profile);

      // Navigate to Target and collect cookies
      const cookieResult = await this.collectCookies(page, farmId);

      if (!cookieResult.success) {
        throw new Error(cookieResult.error || 'Failed to collect cookies');
      }

      // Calculate quality score (pass authentication status)
      const qualityScore = await this.calculateQualityScore(cookieResult.cookies, cookieResult.authenticated);

      // Store cookies in Redis
      await this.storeCookies(cookieResult.cookies, qualityScore, profile, farmId);

      const duration = Date.now() - startTime;
      this.logger.info(`Farm ${farmId} completed successfully`, {
        duration,
        qualityScore,
        cookieCount: cookieResult.cookies.length
      });

      return {
        success: true,
        farmId,
        duration,
        qualityScore,
        cookieCount: cookieResult.cookies.length,
        profile: profile.browserType
      };

    } catch (error) {
      const duration = Date.now() - startTime;
      this.logger.error(`Farm ${farmId} failed:`, {
        error: error.message,
        duration
      });

      return {
        success: false,
        farmId,
        duration,
        error: error.message
      };

    } finally {
      // Cleanup
      try {
        if (page) await page.close();
        if (browser) await browser.close();
        this.activeFarms.delete(farmId);
      } catch (cleanupError) {
        this.logger.error(`Cleanup error for farm ${farmId}:`, cleanupError);
      }
    }
  }

  async setupPage(page, profile) {
    // Set user agent
    await page.setUserAgent(profile.userAgent);

    // Set viewport
    await page.setViewport({
      width: profile.viewport.width,
      height: profile.viewport.height,
      deviceScaleFactor: profile.viewport.deviceScaleFactor || 1
    });

    // Inject fingerprint overrides
    await page.evaluateOnNewDocument((fp) => {
      // Override navigator properties
      Object.defineProperty(navigator, 'language', {
        get: () => fp.language
      });
      
      Object.defineProperty(navigator, 'languages', {
        get: () => fp.languages
      });

      Object.defineProperty(navigator, 'platform', {
        get: () => fp.platform
      });

      // Override screen properties
      Object.defineProperty(screen, 'width', {
        get: () => fp.screen.width
      });
      
      Object.defineProperty(screen, 'height', {
        get: () => fp.screen.height
      });

      // Override WebGL fingerprint
      const getParameter = WebGLRenderingContext.prototype.getParameter;
      WebGLRenderingContext.prototype.getParameter = function(parameter) {
        if (parameter === 37445) return fp.webgl.vendor;
        if (parameter === 37446) return fp.webgl.renderer;
        return getParameter(parameter);
      };

    }, profile.fingerprint);

    // Set extra headers
    await page.setExtraHTTPHeaders({
      'Accept-Language': profile.fingerprint.language + ',en;q=0.9',
      'Accept-Encoding': 'gzip, deflate, br',
      'Accept': 'text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8',
      'Upgrade-Insecure-Requests': '1',
      'Sec-Fetch-Dest': 'document',
      'Sec-Fetch-Mode': 'navigate',
      'Sec-Fetch-Site': 'none'
    });
  }

  async collectCookies(page, farmId) {
    try {
      this.logger.debug(`Collecting cookies for farm ${farmId}`);

      // Navigate to Target homepage
      const response = await page.goto(this.config.targetURL, {
        waitUntil: 'networkidle2',
        timeout: 30000
      });

      if (!response.ok()) {
        throw new Error(`Navigation failed: ${response.status()}`);
      }

      // Wait for Shape to initialize
      await this.delay(5000);

      // Try to login for authenticated cookies (optional but better quality)
      const authCookies = await this.attemptAuthentication(page, farmId);
      
      // Collect Shape sensor data
      const shapeData = await this.shapeSensor.collectSensorData(page);
      
      // Simulate authenticated user behavior
      await this.simulateAuthenticatedUserBehavior(page);

      // Get all cookies
      const cookies = await page.cookies();
      
      // Filter for important cookies (Shape, session, auth, etc.)
      const importantCookies = cookies.filter(cookie => 
        cookie.name.includes('_abck') ||
        cookie.name.includes('bm_sz') ||
        cookie.name.includes('ak_bmsc') ||
        cookie.name.includes('bm_sv') ||
        cookie.name.includes('session') ||
        cookie.name.includes('target') ||
        cookie.name.includes('auth') ||
        cookie.name.includes('login') ||
        cookie.name.includes('user')
      );

      this.logger.debug(`Collected ${importantCookies.length} important cookies for farm ${farmId}`, {
        authenticated: authCookies.authenticated,
        shapeDataQuality: shapeData.quality
      });

      return {
        success: true,
        cookies: importantCookies,
        shapeData: shapeData,
        authenticated: authCookies.authenticated,
        timestamp: Date.now()
      };

    } catch (error) {
      this.logger.error(`Cookie collection failed for farm ${farmId}:`, error);
      return {
        success: false,
        error: error.message
      };
    }
  }

  async attemptAuthentication(page, farmId) {
    try {
      this.logger.debug(`Attempting authentication for farm ${farmId}`);

      // Check if we have account credentials available
      const account = this.getAccountCredentials();
      if (!account) {
        this.logger.debug('No account credentials available, using guest session');
        return { authenticated: false };
      }

      // Navigate to login page
      await page.goto(this.config.targetURL + '/account/login', {
        waitUntil: 'networkidle2',
        timeout: 20000
      });

      await this.delay(2000);

      // Look for login form elements
      const emailInput = await page.$('#username, input[name="username"], input[type="email"]');
      const passwordInput = await page.$('#password, input[name="password"], input[type="password"]');
      const loginButton = await page.$('#login, button[type="submit"], .login-button');

      if (!emailInput || !passwordInput || !loginButton) {
        this.logger.debug('Login form elements not found, continuing with guest session');
        return { authenticated: false };
      }

      // Fill login form
      await emailInput.click();
      await emailInput.type(account.email, { delay: 100 });
      await this.delay(500);

      await passwordInput.click(); 
      await passwordInput.type(account.password, { delay: 120 });
      await this.delay(1000);

      // Submit login form
      await loginButton.click();

      // Wait for login to complete
      await page.waitForNavigation({ 
        waitUntil: 'networkidle2', 
        timeout: 15000 
      }).catch(() => {
        this.logger.debug('Login navigation timeout, may still be successful');
      });

      // Check if login was successful
      const currentURL = page.url();
      const isLoggedIn = currentURL.includes('account') || 
                        currentURL === this.config.targetURL + '/' ||
                        !currentURL.includes('login');

      if (isLoggedIn) {
        this.logger.info(`Successfully logged in for farm ${farmId}`);
        
        // Navigate to account page to trigger more authenticated cookies
        await page.goto(this.config.targetURL + '/account', {
          waitUntil: 'networkidle2',
          timeout: 15000
        }).catch(() => {
          // Continue even if account page fails
        });
        
        await this.delay(3000);
        
        return { authenticated: true, account: account.email };
      } else {
        this.logger.debug(`Login failed for farm ${farmId}, continuing with guest session`);
        return { authenticated: false };
      }

    } catch (error) {
      this.logger.debug(`Authentication attempt failed for farm ${farmId}:`, error.message);
      return { authenticated: false, error: error.message };
    }
  }

  async simulateAuthenticatedUserBehavior(page) {
    try {
      // More sophisticated user behavior for authenticated session
      await this.delay(1000);

      // Random mouse movements
      await page.mouse.move(
        Math.random() * 1200,
        Math.random() * 800
      );
      
      await this.delay(1000 + Math.random() * 2000);

      // Scroll page randomly
      await page.evaluate(() => {
        window.scrollBy(0, Math.random() * 500 + 200);
      });

      await this.delay(2000 + Math.random() * 3000);

      // Try to interact with account-specific elements
      try {
        // Look for account menu or user-specific elements
        const accountMenu = await page.$('.account-menu, .user-menu, [data-test="account"]');
        if (accountMenu) {
          await accountMenu.hover();
          await this.delay(1000);
        }

        // Try to visit categories page
        const categoryLink = await page.$('a[href*="categories"], a[href*="/c/"]');
        if (categoryLink) {
          await categoryLink.click();
          await this.delay(3000);
          
          // Go back to main page
          await page.goBack();
          await this.delay(2000);
        }

        // Try a search (authenticated users get personalized results)
        const searchBox = await page.$('input[data-test="@web/Search/SearchInput"], #search');
        if (searchBox) {
          await searchBox.click();
          await this.delay(500);
          await searchBox.type('electronics', { delay: 100 });
          await this.delay(1000);
          
          // Clear search to avoid leaving page
          await searchBox.evaluate(el => el.value = '');
        }

      } catch (err) {
        // Ignore interaction errors
        this.logger.debug('Authenticated interaction error (non-critical):', err.message);
      }

      await this.delay(2000);

    } catch (error) {
      this.logger.debug('Authenticated user behavior simulation error (non-critical):', error.message);
    }
  }

  getAccountCredentials() {
    // Try to load account credentials from environment or config
    const email = process.env.TEST_ACCOUNT_EMAIL || 'account@example.com';
    const password = process.env.TEST_ACCOUNT_PASSWORD || 'Chimchar!1';

    if (!email || !password) {
      return null;
    }

    return {
      email: email,
      password: password
    };
  }

  async simulateUserBehavior(page) {
    try {
      // Random mouse movements
      await page.mouse.move(
        Math.random() * 1200,
        Math.random() * 800
      );
      
      await this.delay(1000 + Math.random() * 2000);

      // Scroll page randomly
      await page.evaluate(() => {
        window.scrollBy(0, Math.random() * 500 + 200);
      });

      await this.delay(2000 + Math.random() * 3000);

      // Try to interact with some elements
      try {
        const searchBox = await page.$('input[data-test="@web/Search/SearchInput"]');
        if (searchBox) {
          await searchBox.click();
          await this.delay(500);
          await searchBox.type('shoes', { delay: 100 });
          await this.delay(1000);
        }
      } catch (err) {
        // Ignore interaction errors
      }

      await this.delay(2000);

    } catch (error) {
      this.logger.debug('User behavior simulation error (non-critical):', error.message);
    }
  }

  async calculateQualityScore(cookies, isAuthenticated = false) {
    let score = 0;
    const maxScore = 100;

    // Check for essential Shape cookies
    const hasAbck = cookies.some(c => c.name.includes('_abck'));
    const hasBmSz = cookies.some(c => c.name.includes('bm_sz'));
    const hasSession = cookies.some(c => c.name.includes('session'));
    
    // Check for authentication cookies (higher value)
    const hasAuth = cookies.some(c => 
      c.name.includes('auth') || 
      c.name.includes('login') || 
      c.name.includes('user') ||
      c.name.includes('target_user')
    );

    // Shape cookies scoring
    if (hasAbck) score += 35; // Most important
    if (hasBmSz) score += 25;
    if (hasSession) score += 15;

    // Authentication bonus
    if (isAuthenticated || hasAuth) {
      score += 20; // Significant bonus for authenticated cookies
    }

    // Additional quality factors
    if (cookies.length > 15) score += 5; // Good cookie count
    if (cookies.length > 10) score += 3;

    // Check for Target-specific cookies
    const targetCookies = cookies.filter(c => 
      c.name.toLowerCase().includes('target') ||
      c.name.includes('ecom') ||
      c.name.includes('cart')
    );
    
    if (targetCookies.length > 0) score += 5;

    return Math.min(score, maxScore) / maxScore;
  }

  async storeCookies(cookies, qualityScore, profile, farmId) {
    const cookieData = {
      id: farmId,
      cookies: cookies,
      qualityScore: qualityScore,
      profile: {
        browserType: profile.browserType,
        userAgent: profile.userAgent,
        viewport: profile.viewport
      },
      createdAt: Date.now(),
      expiresAt: Date.now() + (this.config.cookieMaxAge * 1000),
      usageCount: 0,
      lastUsed: null,
      isActive: true
    };

    await this.redisClient.storeCookie(farmId, cookieData);
    
    this.logger.debug(`Stored cookies for farm ${farmId}`, {
      qualityScore,
      cookieCount: cookies.length
    });
  }

  async assessCookieQuality() {
    try {
      this.logger.debug('Running cookie quality assessment');
      
      const poolStats = await this.redisClient.getCookiePoolStats();
      
      if (poolStats.total === 0) {
        this.logger.info('No cookies to assess');
        return;
      }

      // Calculate average quality
      this.stats.averageQuality = poolStats.averageQuality || 0;
      
      // Remove low-quality cookies
      const removedCount = await this.redisClient.removeByQuality(
        this.config.qualityThreshold
      );

      if (removedCount > 0) {
        this.logger.info(`Removed ${removedCount} low-quality cookies`);
      }

    } catch (error) {
      this.logger.error('Cookie quality assessment failed:', error);
    }
  }

  async getStatus() {
    const poolStats = await this.redisClient.getCookiePoolStats();
    
    return {
      isRunning: this.isRunning,
      activeFarms: this.activeFarms.size,
      config: this.config,
      stats: this.stats,
      cookiePool: poolStats
    };
  }

  delay(ms) {
    return new Promise(resolve => setTimeout(resolve, ms));
  }

  async cleanup() {
    await this.stopFarming();
    await this.browserManager.cleanup();
  }
}

module.exports = FarmManager;