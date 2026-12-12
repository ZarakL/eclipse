/**
 * Shape Login Farmer - Matching test_add_to_cart.go Pattern
 * Harvests Shape Security headers with browser rotation, proxy rotation, and fingerprint randomization
 */

const puppeteer = require('puppeteer');
const { v4: uuidv4 } = require('uuid');
const Redis = require('ioredis');
const fs = require('fs');
const path = require('path');
const os = require('os');

const TARGET_HOME_URL = 'https://www.target.com';

const SHAPE_HEADERS = [
  'x-application-mouse-tool-key',
  'x-gyjwza5z-a',
  'x-gyjwza5z-a0',  // Additional variant found in HAR files
  'x-gyjwza5z-b',
  'x-gyjwza5z-c',
  'x-gyjwza5z-d',
  'x-gyjwza5z-f',
  'x-gyjwza5z-z',
];

// Browser paths (Windows format - only Chrome, Thorium, and Aloha)
const BROWSER_PATHS = {
  chrome: 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  thorium: 'C:\\Users\\zarak\\AppData\\Local\\Thorium\\Application\\thorium.exe',
  aloha: 'C:\\Users\\zarak\\AppData\\Local\\Aloha Mobile\\Aloha\\Application\\aloha.exe',
};

// Fingerprint data
const RESOLUTIONS = [
  [1920, 1080],
  [1366, 768],
  [1440, 900],
  [1536, 864],
  [2560, 1440],
  [1280, 720],
  [1600, 900],
];

const USER_AGENTS = [
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36',
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36',
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
];

const EMAIL_DOMAINS = ['gmail.com', 'hotmail.com', 'outlook.com', 'yahoo.com'];

class ShapeLoginFarmer {
  constructor(config = {}) {
    this.projectRoot = config.projectRoot || process.cwd();
    this.redis = new Redis({
      host: config.redisHost || 'localhost',
      port: config.redisPort || 6379,
    });
    this.proxies = [];
    this.browsers = [];
  }

  /**
   * Detect available browsers
   */
  detectBrowsers() {
    const browsers = [];

    for (const [name, execPath] of Object.entries(BROWSER_PATHS)) {
      if (fs.existsSync(execPath)) {
        browsers.push({ name, execPath });
        console.log(`✅ Detected: ${name}`);
      }
    }

    if (browsers.length === 0) {
      throw new Error('No browsers found! Please install Chrome, Brave, Thorium, or Aloha');
    }

    console.log(`📋 ${browsers.length} browser(s) available for rotation`);
    return browsers;
  }

  /**
   * Load proxies from file (searches multiple locations)
   */
  loadProxies() {
    // Try multiple possible locations for proxies.txt
    const possiblePaths = [
      path.join(this.projectRoot, 'proxies.txt'),
      path.join(this.projectRoot, '..', 'proxies.txt'),
      path.join(this.projectRoot, 'target_checkout_bot', 'proxies.txt'),
      'C:\\Users\\zarak\\Desktop\\automatecookies\\target_checkout_bot\\proxies.txt',
      'C:\\Users\\zarak\\Desktop\\automatecookies\\proxies.txt',
    ];

    let proxyFile = null;
    for (const filePath of possiblePaths) {
      if (fs.existsSync(filePath)) {
        proxyFile = filePath;
        console.log(`📁 Found proxies.txt at: ${filePath}`);
        break;
      }
    }

    if (!proxyFile) {
      console.log('⚠️  No proxies.txt found in any location, will use direct connection');
      console.log(`   Searched locations:`);
      possiblePaths.forEach(p => console.log(`      - ${p}`));
      return [];
    }

    const content = fs.readFileSync(proxyFile, 'utf-8');
    const lines = content.split('\n');
    const proxies = [];

    for (const line of lines) {
      const trimmed = line.trim();
      if (!trimmed || trimmed.startsWith('#')) continue;

      const parts = trimmed.split(':');
      if (parts.length !== 4) continue;

      proxies.push({
        host: parts[0],
        port: parts[1],
        username: parts[2],
        password: parts[3],
      });
    }

    console.log(`📋 Loaded ${proxies.length} proxies from file`);
    return proxies;
  }

  /**
   * Create Chrome proxy authentication extension
   */
  createProxyExtension(proxy) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'proxy-ext-'));

    const manifest = {
      version: '1.0.0',
      manifest_version: 2,
      name: 'Proxy Auth',
      permissions: [
        'proxy',
        'tabs',
        'unlimitedStorage',
        'storage',
        '<all_urls>',
        'webRequest',
        'webRequestBlocking',
      ],
      background: {
        scripts: ['background.js'],
      },
      minimum_chrome_version: '22.0.0',
    };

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
);
`;

    fs.writeFileSync(path.join(tmpDir, 'manifest.json'), JSON.stringify(manifest, null, 2));
    fs.writeFileSync(path.join(tmpDir, 'background.js'), background);

    return tmpDir;
  }

  /**
   * Clean up proxy extension
   */
  cleanupProxyExtension(extPath) {
    if (extPath && fs.existsSync(extPath)) {
      try {
        fs.rmSync(extPath, { recursive: true, force: true });
      } catch (e) {
        // Ignore cleanup errors
      }
    }
  }

  /**
   * Generate random email
   */
  generateRandomEmail() {
    const randomString = () => Math.random().toString(36).substring(2, 12);
    const domain = EMAIL_DOMAINS[Math.floor(Math.random() * EMAIL_DOMAINS.length)];
    return `${randomString()}${randomString()}@${domain}`;
  }

  /**
   * Generate random valid password (8+ chars, alphanumeric + special char + number)
   */
  generateRandomPassword() {
    const letters = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ';
    const numbers = '0123456789';
    const specials = '!@#$%';

    // Ensure at least 1 letter, 1 number, 1 special
    let password = '';
    password += letters[Math.floor(Math.random() * letters.length)];
    password += numbers[Math.floor(Math.random() * numbers.length)];
    password += specials[Math.floor(Math.random() * specials.length)];

    // Fill rest with random mix (total 8-12 chars)
    const allChars = letters + numbers + specials;
    const length = 8 + Math.floor(Math.random() * 5); // 8-12 chars
    for (let i = password.length; i < length; i++) {
      password += allChars[Math.floor(Math.random() * allChars.length)];
    }

    // Shuffle the password
    return password.split('').sort(() => Math.random() - 0.5).join('');
  }

  /**
   * Get random fingerprint
   */
  getRandomFingerprint() {
    const resolution = RESOLUTIONS[Math.floor(Math.random() * RESOLUTIONS.length)];
    const userAgent = USER_AGENTS[Math.floor(Math.random() * USER_AGENTS.length)];
    return { resolution, userAgent };
  }

  /**
   * Launch browser with proxy and fingerprint (EXACT match to test_add_to_cart.go)
   */
  async launchBrowser(browser, proxy, fingerprint) {
    // Create unique temp directory for this browser instance
    const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'target-shape-'));

    // Match exact browser args from test_add_to_cart.go (lines 257-268)
    const args = [
      '--disable-blink-features=AutomationControlled',
      '--excludeSwitches=enable-automation',
      '--disable-infobars',
      '--disable-dev-shm-usage',
      '--no-first-run',
      '--no-default-browser-check',
      `--window-size=${fingerprint.resolution[0]},${fingerprint.resolution[1]}`,
      `--user-data-dir=${tempDir}`, // Needed for Windows writable directory
    ];

    let proxyExtDir = null;

    if (proxy) {
      console.log(`   🔌 Creating proxy extension for ${proxy.host}:${proxy.port}...`);
      proxyExtDir = this.createProxyExtension(proxy);
      console.log(`   📁 Extension directory: ${proxyExtDir}`);

      // Verify extension files exist
      const manifestPath = path.join(proxyExtDir, 'manifest.json');
      const backgroundPath = path.join(proxyExtDir, 'background.js');

      if (fs.existsSync(manifestPath) && fs.existsSync(backgroundPath)) {
        console.log('   ✅ Extension files created successfully');
      } else {
        console.log('   ⚠️  WARNING: Extension files may not have been created properly');
      }

      args.push(`--disable-extensions-except=${proxyExtDir}`);
      args.push(`--load-extension=${proxyExtDir}`);
      console.log(`   🔧 Added extension flags to browser args`);
    } else {
      console.log('   🏠 No proxy - using direct connection');
    }

    console.log(`   🚀 Launching ${browser.name}...`);
    const browserInstance = await puppeteer.launch({
      executablePath: browser.execPath,
      headless: false, // Visible mode (matching Go's Flag("headless", false))
      args: args,
      ignoreDefaultArgs: ['--enable-automation'],
    });
    console.log('   ✅ Browser launched successfully');

    // Wait for proxy extension to initialize (3 seconds for stability)
    if (proxyExtDir) {
      console.log('   ⏳ Waiting 3 seconds for proxy extension to initialize...');
      await new Promise(resolve => setTimeout(resolve, 3000));
      console.log('   ✅ Proxy extension should now be active');
    }

    return { browserInstance, proxyExtDir, tempDir };
  }

  /**
   * Harvest Shape headers with single attempt
   */
  async harvestHeadersAttempt(browser, proxy, fingerprint) {
    const { browserInstance, proxyExtDir, tempDir } = await this.launchBrowser(browser, proxy, fingerprint);

    try {
      const page = await browserInstance.newPage();
      await page.setUserAgent(fingerprint.userAgent);
      await page.setViewport({
        width: fingerprint.resolution[0],
        height: fingerprint.resolution[1],
      });

      const capturedHeaders = {};
      let headersCaptured = false;
      const requestIdToUrl = {}; // Track request IDs to correlate events

      // Set up CDP session to capture network requests (like test_add_to_cart)
      const client = await page.target().createCDPSession();
      await client.send('Network.enable');

      // Listen for credential_validations API request (initial event - may have empty headers)
      client.on('Network.requestWillBeSent', (params) => {
        const requestId = params.requestId;
        const url = params.request.url;
        const method = params.request.method;

        // Store URL for this request ID (for correlation with ExtraInfo event)
        requestIdToUrl[requestId] = url;

        // Filter to credential_validations POST
        const isTargetEndpoint = url.includes('credential_validations') && method === 'POST';

        if (isTargetEndpoint) {
          console.log(`\n   📡 DETECTED: credential_validations POST request (requestWillBeSent)`);
          console.log(`   🌐 URL: ${url}`);
          console.log(`   🆔 Request ID: ${requestId}`);
          console.log(`   📋 Attempting to capture Shape headers from request.headers...`);

          const headers = params.request.headers;
          const headerCount = Object.keys(headers).length;
          console.log(`   📊 Headers object has ${headerCount} keys`);

          // Try to capture from request.headers (may be empty in Puppeteer)
          let shapeCount = 0;
          const capturedList = [];

          // Capture ALL headers starting with x-gyjwza5z- (prefix matching for future-proofing)
          for (const [headerName, headerValue] of Object.entries(headers)) {
            const lowerKey = headerName.toLowerCase();

            // Capture mouse tool key
            if (lowerKey === 'x-application-mouse-tool-key') {
              capturedHeaders[headerName] = headerValue;
              shapeCount++;
              headersCaptured = true;
              const truncated = headerValue.substring(0, 40);
              capturedList.push(`      ${headerName}: ${truncated}${headerValue.length > 40 ? '...' : ''}`);
            }

            // Capture ALL x-gyjwza5z-* headers (a, a0, a1, b, c, d, f, z, etc.)
            if (lowerKey.startsWith('x-gyjwza5z-')) {
              capturedHeaders[headerName] = headerValue;
              shapeCount++;
              headersCaptured = true;
              const truncated = headerValue.substring(0, 40);
              capturedList.push(`      ${headerName}: ${truncated}${headerValue.length > 40 ? '...' : ''}`);
            }
          }

          if (shapeCount > 0) {
            console.log(`   ✅ Captured ${shapeCount} Shape headers from requestWillBeSent:`);
            capturedList.forEach(line => console.log(line));
          } else {
            console.log(`   ⚠️  No Shape headers in requestWillBeSent (waiting for ExtraInfo event...)`);
          }
        }
      });

      // Listen for requestWillBeSentExtraInfo (GUARANTEED to have all headers)
      client.on('Network.requestWillBeSentExtraInfo', (params) => {
        const requestId = params.requestId;
        const url = requestIdToUrl[requestId]; // Look up URL from previous event

        if (!url) return; // Unknown request

        // Filter to credential_validations POST
        const isTargetEndpoint = url.includes('credential_validations');

        if (isTargetEndpoint) {
          console.log(`\n   📡 EXTRA INFO EVENT: credential_validations (requestId: ${requestId})`);
          console.log(`   🌐 URL: ${url}`);
          console.log(`   📋 Capturing Shape headers from ExtraInfo.headers...`);

          const headers = params.headers; // Headers are directly in params.headers
          const headerCount = Object.keys(headers).length;
          console.log(`   📊 Headers object has ${headerCount} keys`);

          let shapeCount = 0;
          const capturedList = [];

          // Capture ALL headers starting with x-gyjwza5z- (prefix matching for future-proofing)
          for (const [headerName, headerValue] of Object.entries(headers)) {
            const lowerKey = headerName.toLowerCase();

            // Capture mouse tool key
            if (lowerKey === 'x-application-mouse-tool-key') {
              capturedHeaders[headerName] = headerValue;
              shapeCount++;
              headersCaptured = true;
              const truncated = headerValue.substring(0, 40);
              capturedList.push(`      ${headerName}: ${truncated}${headerValue.length > 40 ? '...' : ''}`);
            }

            // Capture ALL x-gyjwza5z-* headers (a, a0, a1, b, c, d, f, z, etc.)
            if (lowerKey.startsWith('x-gyjwza5z-')) {
              capturedHeaders[headerName] = headerValue;
              shapeCount++;
              headersCaptured = true;
              const truncated = headerValue.substring(0, 40);
              capturedList.push(`      ${headerName}: ${truncated}${headerValue.length > 40 ? '...' : ''}`);
            }
          }

          if (shapeCount > 0) {
            console.log(`   ✅ Captured ${shapeCount} Shape headers from ExtraInfo:`);
            capturedList.forEach(line => console.log(line));
          } else {
            console.log(`   ⚠️  Still no Shape headers found in ExtraInfo`);
            console.log(`   🔍 Available headers:`, Object.keys(headers).filter(k => k.startsWith('x-')).join(', '));
          }
        }
      });

      // Navigate to Target homepage
      console.log('\n   🌐 Navigating to Target homepage...');
      await page.goto(TARGET_HOME_URL, {
        waitUntil: 'networkidle2',
        timeout: 30000,
      });
      console.log('   ✅ Page loaded successfully');

      await page.waitForTimeout(2000);

      // Simulate human behavior
      console.log('   🤖 Simulating human behavior (mouse movements, scroll)...');
      await this.simulateHumanBehavior(page);

      // Find and click "Sign in" button (first click)
      console.log('\n   🔍 Looking for "Sign in" button...');
      const signInSelectors = [
        'a[href*="/account"]',
        '[data-test="@web/AccountLink"]',
        '#account',
      ];

      for (const selector of signInSelectors) {
        try {
          await page.waitForSelector(selector, { timeout: 3000 });
          await page.click(selector);
          console.log('   🖱️  Clicked account button (opens menu)');
          break;
        } catch (e) {
          continue;
        }
      }

      // Wait for menu, then click again
      await page.waitForTimeout(1000);

      const secondClickSelectors = [
        'a[href*="/login"]',
        '[data-test*="signIn"]',
      ];

      for (const selector of secondClickSelectors) {
        try {
          await page.waitForSelector(selector, { timeout: 3000 });
          await page.click(selector);
          console.log('   🖱️  Clicked "Sign in" in menu (navigates to login page)');
          break;
        } catch (e) {
          continue;
        }
      }

      // Wait 1 second, then navigate to special login URL to show both email + password fields
      await page.waitForTimeout(1000);

      const LOGIN_URL = 'https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_signin&signin_amr=false';

      console.log('\n   🔄 Navigating to login URL with query params...');
      console.log(`   🌐 URL: ${LOGIN_URL}`);
      await page.goto(LOGIN_URL, {
        waitUntil: 'networkidle2',
        timeout: 30000,
      });
      console.log('   ✅ Login page loaded with both email + password fields');

      await page.waitForTimeout(2000);

      // Wait for both username and password fields to be visible
      console.log('\n   🔍 Waiting for login form fields...');
      await page.waitForSelector('#username', { timeout: 10000 });
      await page.waitForSelector('#password', { timeout: 10000 });
      console.log('   ✅ Login form ready (email + password fields visible)');

      // Generate random email and password
      const randomEmail = this.generateRandomEmail();
      const randomPassword = this.generateRandomPassword();
      console.log(`   📧 Generated random email: ${randomEmail}`);
      console.log(`   🔑 Generated random password: ${randomPassword}`);

      // Type email
      console.log('\n   ⌨️  Typing email into username field...');
      await page.click('#username');
      await page.waitForTimeout(500);
      await page.type('#username', randomEmail, { delay: 100 });
      await page.waitForTimeout(500);
      console.log('   ✅ Email entered');

      // Type password
      console.log('   ⌨️  Typing password into password field...');
      await page.click('#password');
      await page.waitForTimeout(500);
      await page.type('#password', randomPassword, { delay: 100 });
      await page.waitForTimeout(500);
      console.log('   ✅ Password entered');

      // Click "Sign in with password" button (THIS TRIGGERS credential_validations API)
      console.log('\n   🔍 Looking for "Sign in with password" button...');
      const signInButtonSelectors = ['button[type="submit"]', 'button'];

      let buttonClicked = false;
      for (const selector of signInButtonSelectors) {
        try {
          const elements = await page.$$(selector);
          for (const el of elements) {
            const text = await page.evaluate(e => e.textContent, el);
            if (text && (text.toLowerCase().includes('sign in') || text.toLowerCase().includes('password'))) {
              console.log('   🖱️  CLICKING "Sign in with password" - This triggers credential_validations API!');
              await el.click();
              buttonClicked = true;
              break;
            }
          }
          if (buttonClicked) break;
        } catch (e) {
          continue;
        }
      }

      if (!buttonClicked) {
        console.log('   ⚠️  Could not find sign-in button, trying submit button...');
        await page.keyboard.press('Enter');
      }

      // Wait for Shape headers to be captured from credential_validations API call
      console.log('   ⏳ Waiting for Shape headers from API response...');
      await page.waitForTimeout(3000);

      await page.close();

      // Check if we captured headers
      const capturedCount = Object.keys(capturedHeaders).length;
      console.log(`📊 Captured ${capturedCount} Shape header values`);

      if (!headersCaptured || capturedCount === 0) {
        throw new Error('No Shape headers captured from credential_validations');
      }

      // CRITICAL: Validate headers actually work with Target API before saving
      console.log('\n   🧪 Testing captured headers with username_validations API...');
      const isValid = await this.validateShapeHeaders(capturedHeaders, randomEmail);

      if (!isValid) {
        throw new Error('Shape headers failed validation (got 401 AUTH_DENIED) - likely Shape block');
      }

      console.log('   ✅ Headers validated successfully with Target API!');
      return capturedHeaders;

    } finally {
      // Ensure browser is fully closed
      try {
        await browserInstance.close();
      } catch (e) {
        console.error('⚠️  Error closing browser:', e.message);
      }

      // Clean up proxy extension
      if (proxyExtDir) {
        try {
          this.cleanupProxyExtension(proxyExtDir);
        } catch (e) {
          console.error('⚠️  Error cleaning proxy extension:', e.message);
        }
      }

      // Clean up temp directory
      if (tempDir && fs.existsSync(tempDir)) {
        try {
          fs.rmSync(tempDir, { recursive: true, force: true });
        } catch (e) {
          console.error('⚠️  Error cleaning temp directory:', e.message);
        }
      }
    }
  }

  /**
   * Validate Shape headers by making test request to username_validations API
   */
  async validateShapeHeaders(headers, testEmail) {
    const https = require('https');
    const http = require('http');

    // Build validation request
    const url = 'https://gsp.target.com/gsp/authentications/v1/username_validations?client_id=ecom-web-1.0.0&signin_amr=true';

    const requestHeaders = {
      'accept': 'application/json',
      'accept-language': 'en-US,en;q=0.9',
      'accept-encoding': 'gzip, deflate, br',
      'content-type': 'application/json',
      'user-agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36',
      'origin': 'https://www.target.com',
      'referer': 'https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=false&actions=create_session_request_username&signin_amr=true',
      'sec-ch-ua': '"Google Chrome";v="120", "Not?A_Brand";v="8", "Chromium";v="120"',
      'sec-ch-ua-mobile': '?0',
      'sec-ch-ua-platform': '"Windows"',
      'sec-fetch-dest': 'empty',
      'sec-fetch-mode': 'cors',
      'sec-fetch-site': 'same-site',
      // Add captured Shape headers
      ...headers,
    };

    // Generate minimal device_info for validation test
    const deviceInfo = {
      user_agent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      language: 'en-US',
      canvas: 'a1b2c3d4e5f6g7h8i9j0k1l2m3n4o5p6',
      color_depth: '24',
      device_memory: '8',
      hardware_concurrency: '8',
      resolution: '1920x1080',
      timezone_offset: '300',
      js_fonts: ['Arial', 'Courier New', 'Georgia', 'Times New Roman', 'Verdana'],
      platform: 'Win32',
    };

    const requestBody = JSON.stringify({
      username: testEmail,
      device_info: deviceInfo,
    });

    console.log(`   📤 Sending test request to username_validations...`);
    console.log(`   📧 Test email: ${testEmail}`);

    return new Promise((resolve) => {
      const urlObj = new URL(url);
      const options = {
        hostname: urlObj.hostname,
        port: urlObj.port || 443,
        path: urlObj.pathname + urlObj.search,
        method: 'POST',
        headers: {
          ...requestHeaders,
          'Content-Length': Buffer.byteLength(requestBody),
        },
      };

      const req = https.request(options, (res) => {
        let data = '';

        res.on('data', (chunk) => {
          data += chunk;
        });

        res.on('end', () => {
          console.log(`   📥 Validation response: HTTP ${res.statusCode}`);

          if (res.statusCode === 202) {
            console.log(`   ✅ SUCCESS: Headers accepted by Target API (202)`);
            resolve(true);
          } else if (res.statusCode === 401) {
            console.log(`   ❌ BLOCKED: Got 401 AUTH_DENIED - Shape blocked these headers`);
            try {
              const body = JSON.parse(data);
              console.log(`   🔍 Error: ${body.errorKey || body.errorCode}`);
            } catch (e) {
              // Ignore parse error
            }
            resolve(false);
          } else {
            console.log(`   ⚠️  Unexpected status ${res.statusCode}, treating as invalid`);
            resolve(false);
          }
        });
      });

      req.on('error', (error) => {
        console.error(`   ❌ Request error: ${error.message}`);
        resolve(false);
      });

      req.write(requestBody);
      req.end();
    });
  }

  /**
   * Harvest headers with retry logic (matching test_add_to_cart pattern)
   */
  async harvestHeaders() {
    // Detect browsers and load proxies
    this.browsers = this.detectBrowsers();
    this.proxies = this.loadProxies();

    let attemptNum = 0;

    console.log('\n================================================================================');
    console.log('🚀 STARTING SHAPE HEADER HARVESTING (ATC PATTERN)');
    console.log('================================================================================\n');

    while (true) {
      attemptNum++;

      // Sequential browser rotation (matching test_add_to_cart)
      const browser = this.browsers[(attemptNum - 1) % this.browsers.length];

      // Sequential proxy rotation (matching test_add_to_cart) - first attempt: no proxy, then rotate
      const proxy = attemptNum > 1 && this.proxies.length > 0
        ? this.proxies[(attemptNum - 2) % this.proxies.length]
        : null;

      // Random fingerprint
      const fingerprint = this.getRandomFingerprint();

      console.log(`\n🔄 Attempt #${attemptNum}`);
      console.log('─'.repeat(80));
      console.log(`   Browser: ${browser.name}`);
      if (proxy) {
        console.log(`   Proxy: ${proxy.host}:${proxy.port}`);
      } else {
        console.log(`   Proxy: Direct connection`);
      }
      console.log(`   Resolution: ${fingerprint.resolution[0]}x${fingerprint.resolution[1]}`);
      console.log(`   User Agent: ${fingerprint.userAgent.substring(0, 50)}...`);
      console.log();

      try {
        const capturedHeaders = await this.harvestHeadersAttempt(browser, proxy, fingerprint);

        // Validate we have actual Shape headers (now including a0 variant)
        const shapeHeaders = {
          'x-application-mouse-tool-key': capturedHeaders['x-application-mouse-tool-key'] || '',
          'x-gyjwza5z-a': capturedHeaders['x-gyjwza5z-a'] || '',
          'x-gyjwza5z-a0': capturedHeaders['x-gyjwza5z-a0'] || '',
          'x-gyjwza5z-b': capturedHeaders['x-gyjwza5z-b'] || '',
          'x-gyjwza5z-c': capturedHeaders['x-gyjwza5z-c'] || '',
          'x-gyjwza5z-d': capturedHeaders['x-gyjwza5z-d'] || '',
          'x-gyjwza5z-f': capturedHeaders['x-gyjwza5z-f'] || '',
          'x-gyjwza5z-z': capturedHeaders['x-gyjwza5z-z'] || '',
          harvested_at: new Date().toISOString(),
        };

        // Count all x-gyjwza5z-* headers dynamically (prefix matching)
        const gyjwzaHeaders = Object.keys(shapeHeaders).filter(key =>
          key.toLowerCase().startsWith('x-gyjwza5z-')
        );
        const populatedCount = gyjwzaHeaders.length;

        console.log(`\n🔍 Validation: ${populatedCount} Shape headers captured`);

        // Require at least 5 x-gyjwza5z-* headers
        if (populatedCount < 5) {
          throw new Error(`Insufficient Shape headers: only ${populatedCount} captured (need at least 5)`);
        }

        // Success! Save to Redis
        const shapeId = uuidv4();
        const redisKey = `shape:login:${shapeId}`;
        await this.redis.setex(redisKey, 300, JSON.stringify(shapeHeaders));

        console.log('\n================================================================================');
        console.log('✅ SHAPE HEADERS SUCCESSFULLY HARVESTED AND SAVED');
        console.log('================================================================================');
        console.log(`📋 Shape ID: ${shapeId}`);
        console.log(`🔑 Redis Key: ${redisKey}`);
        console.log(`⏰ Expiry: 5 minutes (300 seconds)`);
        console.log(`🔄 Attempts taken: ${attemptNum}`);
        console.log(`🌐 Browser used: ${browser.name}`);
        console.log('\n📊 Captured Headers:');
        for (const [key, value] of Object.entries(shapeHeaders)) {
          if (key !== 'harvested_at' && value) {
            console.log(`   ${key}: ${value.substring(0, 50)}${value.length > 50 ? '...' : ''}`);
          }
        }
        console.log(`\n⏱️  Harvested at: ${shapeHeaders.harvested_at}`);
        console.log('================================================================================\n');

        return {
          shapeId,
          headers: shapeHeaders,
        };

      } catch (error) {
        console.error(`❌ Attempt #${attemptNum} failed: ${error.message}`);
        console.log('   🔄 Retrying with new browser/proxy/fingerprint...');
        console.log('   ⏳ Waiting 2 seconds before retry...\n');
        await new Promise(resolve => setTimeout(resolve, 2000));
        continue;
      }
    }
  }

  /**
   * Simulate human-like behavior
   */
  async simulateHumanBehavior(page) {
    const maxX = 1200;
    const maxY = 800;

    for (let i = 0; i < 3; i++) {
      const x = Math.floor(Math.random() * maxX);
      const y = Math.floor(Math.random() * maxY);
      await page.mouse.move(x, y);
      await page.waitForTimeout(Math.random() * 500 + 200);
    }

    await page.evaluate(() => {
      window.scrollBy(0, Math.random() * 300);
    });

    await page.waitForTimeout(500);
  }

  /**
   * Close connections
   */
  async close() {
    await this.redis.quit();
  }
}

module.exports = ShapeLoginFarmer;

// CLI usage
if (require.main === module) {
  const projectRoot = process.env.PROJECT_ROOT || process.cwd();

  (async () => {
    const farmer = new ShapeLoginFarmer({ projectRoot });

    try {
      const result = await farmer.harvestHeaders();
      console.log(`✅ Shape ID: ${result.shapeId}`);
      process.exit(0);
    } catch (error) {
      console.error(`\n❌ Fatal error: ${error.message}`);
      process.exit(1);
    } finally {
      await farmer.close();
    }
  })();
}
