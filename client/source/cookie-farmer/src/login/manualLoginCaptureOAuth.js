const puppeteer = require('puppeteer');
const path = require('path');
const Redis = require('ioredis');
const UAParser = require('ua-parser-js');
const axios = require('axios');

// Shape Security headers to capture
const SHAPE_HEADERS = [
  'x-application-mouse-tool-key',
  'x-gyjwza5z-a',
  'x-gyjwza5z-a0',
  'x-gyjwza5z-b',
  'x-gyjwza5z-c',
  'x-gyjwza5z-d',
  'x-gyjwza5z-f',
  'x-gyjwza5z-z',
];

// Device fingerprint helper functions injected into page context
// Separated to avoid Puppeteer serialization issues with nested functions
const FINGERPRINT_HELPERS_SCRIPT = `
  window.__getCanvasFingerprint = function() {
    try {
      const canvas = document.createElement('canvas');
      const ctx = canvas.getContext('2d');
      const text = 'ClientJS,FingerPrint,1.0';
      ctx.textBaseline = 'top';
      ctx.font = "14px 'Arial'";
      ctx.textBaseline = 'alphabetic';
      ctx.fillStyle = '#f60';
      ctx.fillRect(125, 1, 62, 20);
      ctx.fillStyle = '#069';
      ctx.fillText(text, 2, 15);
      ctx.fillStyle = 'rgba(102, 204, 0, 0.7)';
      ctx.fillText(text, 4, 17);

      const dataURL = canvas.toDataURL();
      let hash = 0;
      for (let i = 0; i < dataURL.length; i++) {
        const char = dataURL.charCodeAt(i);
        hash = ((hash << 5) - hash) + char;
        hash = hash & hash;
      }
      return Math.abs(hash).toString(16);
    } catch (e) {
      return 'unknown';
    }
  };

  window.__getPluginString = function() {
    const plugins = [];
    for (let i = 0; i < navigator.plugins.length; i++) {
      const plugin = navigator.plugins[i];
      const mimes = [];
      for (let j = 0; j < plugin.length; j++) {
        const mime = plugin[j];
        if (mime) mimes.push((mime.type || '') + '~' + (mime.suffixes || ''));
      }
      plugins.push(plugin.name + '::' + plugin.description + '::' + mimes.join(','));
    }
    return JSON.stringify(plugins);
  };

  window.__getJSFonts = function() {
    const baseFonts = ['monospace', 'sans-serif', 'serif'];
    const testString = 'mmmmmmmmmmlli';
    const testSize = '72px';
    const h = document.getElementsByTagName('body')[0];
    const s = document.createElement('span');
    s.style.fontSize = testSize;
    s.innerHTML = testString;
    const defaultWidth = {};
    const defaultHeight = {};

    for (const baseFont of baseFonts) {
      s.style.fontFamily = baseFont;
      h.appendChild(s);
      defaultWidth[baseFont] = s.offsetWidth;
      defaultHeight[baseFont] = s.offsetHeight;
      h.removeChild(s);
    }

    const detect = (font) => {
      for (const baseFont of baseFonts) {
        s.style.fontFamily = "'" + font + "'," + baseFont;
        h.appendChild(s);
        const matched = (s.offsetWidth !== defaultWidth[baseFont] || s.offsetHeight !== defaultHeight[baseFont]);
        h.removeChild(s);
        if (matched) return true;
      }
      return false;
    };

    const fontList = [
      'Arial', 'Arial Black', 'Arial Narrow', 'Book Antiqua', 'Bookman Old Style',
      'Calibri', 'Cambria', 'Cambria Math', 'Century', 'Century Gothic',
      'Century Schoolbook', 'Comic Sans MS', 'Consolas', 'Courier', 'Courier New',
      'Georgia', 'Helvetica', 'Impact', 'Lucida Bright', 'Lucida Calligraphy',
      'Lucida Console', 'Lucida Fax', 'Lucida Handwriting', 'Lucida Sans',
      'Lucida Sans Typewriter', 'Lucida Sans Unicode', 'Microsoft Sans Serif',
      'Monotype Corsiva', 'MS Gothic', 'MS PGothic', 'MS Reference Sans Serif',
      'MS Sans Serif', 'MS Serif', 'Palatino Linotype', 'Segoe Print',
      'Segoe Script', 'Segoe UI', 'Segoe UI Light', 'Segoe UI Semibold',
      'Segoe UI Symbol', 'Tahoma', 'Times', 'Times New Roman', 'Trebuchet MS',
      'Verdana', 'Wingdings', 'Wingdings 2', 'Wingdings 3'
    ];

    const detectedFonts = fontList.filter(font => detect(font));
    return JSON.stringify(detectedFonts);
  };

  window.__getVisitorId = function() {
    const cookies = document.cookie.split(';');
    for (let cookie of cookies) {
      const parts = cookie.trim().split('=');
      const name = parts[0];
      const value = parts[1];
      if (name === 'visitorId' || name === 'visitor_id') {
        return value;
      }
    }
    // Generate fallback visitor_id
    return '019' + Math.random().toString(36).substring(2, 15).toUpperCase() +
           Math.random().toString(36).substring(2, 15).toUpperCase();
  };

  window.__getTealeafId = function() {
    const cookies = document.cookie.split(';');
    for (let cookie of cookies) {
      const parts = cookie.trim().split('=');
      const name = parts[0];
      const value = parts[1];
      if (name === 'TealeafAkaSid' || name === 'tealeaf_id') {
        return value;
      }
    }
    // Generate fallback tealeaf_id
    return Math.random().toString(36).substring(2, 15) +
           Math.random().toString(36).substring(2, 15);
  };

  window.__getWebGLInfo = function() {
    try {
      const canvas = document.createElement('canvas');
      const gl = canvas.getContext('webgl') || canvas.getContext('experimental-webgl');
      if (!gl) {
        return { renderer: 'unknown', vendor: 'unknown' };
      }
      const debugInfo = gl.getExtension('WEBGL_debug_renderer_info');
      if (!debugInfo) {
        return { renderer: 'unknown', vendor: 'unknown' };
      }
      return {
        renderer: gl.getParameter(debugInfo.UNMASKED_RENDERER_WEBGL) || 'unknown',
        vendor: gl.getParameter(debugInfo.UNMASKED_VENDOR_WEBGL) || 'unknown'
      };
    } catch (e) {
      return { renderer: 'unknown', vendor: 'unknown' };
    }
  };
`;

/**
 * Manual Login Capture
 *
 * Launches a browser, navigates to Target login page, and waits for manual login.
 * Captures authentication tokens, cookies, and Shape Security headers when login completes.
 */
class ManualLoginCapture {
  constructor(redisClient, options = {}) {
    this.redis = redisClient;
    this.proxyString = options.proxy || null; // "host:port:user:pass"
    this.proxyConfig = null; // Will hold parsed proxy config
    this.capturedTokens = null;
    this.capturedShapeHeaders = null;
    this.capturedAuthCode = null;
    this.loginCompleted = false;
    this.credentialValidationSuccess = false; // Track credential_validations 202 success
    this.cdpClient = null; // Store CDP client for use in immediate exchange
    this.deviceFingerprint = null; // Store fingerprint for immediate exchange
    this.exchangedTokens = null; // Tokens from our immediate exchange
    this.exchangedViaFetch = false; // Track if we successfully exchanged auth code via Fetch
    this.browserPath = options.browserPath || null; // Custom browser executable path
  }

  /**
   * Parse proxy string into configuration object
   */
  parseProxy(proxyString) {
    // Parse proxy string: host:port:username:password
    const [host, port, username, password] = proxyString.split(':');

    if (!host || !port || !username || !password) {
      throw new Error('Invalid proxy format - expected host:port:user:pass');
    }

    return {
      host,
      port,
      username,
      password,
      server: `${host}:${port}`, // For --proxy-server arg
    };
  }

  /**
   * Create a temporary Chrome extension that handles proxy authentication
   * via webRequest.onAuthRequired. More reliable than page.authenticate().
   */
  createProxyAuthExtension(proxyConfig) {
    const fs = require('fs');
    const os = require('os');
    const path = require('path');

    const extDir = path.join(os.tmpdir(), `proxy-auth-${Date.now()}`);
    fs.mkdirSync(extDir, { recursive: true });

    const manifest = {
      version: "1.0.0",
      manifest_version: 2,
      name: "Proxy Auth",
      permissions: ["proxy", "webRequest", "webRequestAuthProvider", "<all_urls>"],
      background: { scripts: ["background.js"] }
    };

    const background = `
      chrome.webRequest.onAuthRequired.addListener(
        function(details) {
          return {
            authCredentials: {
              username: ${JSON.stringify(proxyConfig.username)},
              password: ${JSON.stringify(proxyConfig.password)}
            }
          };
        },
        { urls: ["<all_urls>"] },
        ["blocking"]
      );
    `;

    fs.writeFileSync(path.join(extDir, 'manifest.json'), JSON.stringify(manifest));
    fs.writeFileSync(path.join(extDir, 'background.js'), background);

    return extDir;
  }

  /**
   * Launch browser and capture manual login
   */
  async captureLogin(email) {
    console.log('\n================================================================================');
    console.log('🔐 MANUAL LOGIN CAPTURE');
    console.log('================================================================================');
    console.log(`📧 Account Email: ${email}`);
    console.log('');

    // Browser paths
    const CHROME_PATH = this.browserPath || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';

    console.log('🌐 Launching Chrome browser...');

    const args = [
      '--no-sandbox',
      '--disable-setuid-sandbox',
      '--disable-blink-features=AutomationControlled',
      '--disable-features=IsolateOrigins,site-per-process',
      '--window-size=1280,900',
    ];

    // Proxy setup with Chrome extension auth (more reliable than page.authenticate)
    let proxyExtDir = null;
    if (this.proxyString) {
      this.proxyConfig = this.parseProxy(this.proxyString);
      args.push(`--proxy-server=${this.proxyConfig.server}`);

      if (this.proxyConfig.username && this.proxyConfig.password) {
        proxyExtDir = this.createProxyAuthExtension(this.proxyConfig);
        args.push(`--disable-extensions-except=${proxyExtDir}`);
        args.push(`--load-extension=${proxyExtDir}`);
        console.log(`🔌 Proxy configured: ${this.proxyConfig.server}`);
        console.log(`✅ Proxy auth extension loaded`);
      } else {
        console.log(`🔌 Proxy configured (no auth): ${this.proxyConfig.server}`);
      }
    } else {
      console.log(`🏠 Using direct connection (no proxy)`);
    }

    let browser;
    try {
    browser = await puppeteer.launch({
      headless: false, // Visible browser for manual input
      executablePath: CHROME_PATH,
      args: args,
      defaultViewport: {
        width: 1280,
        height: 900,
      },
    });

    const page = await browser.newPage();

    // Enable CDP for network monitoring
    const client = await page.target().createCDPSession();
    this.cdpClient = client; // Store for use in immediate exchange
    await client.send('Network.enable');

    // Enable Page domain for frame navigation events (to catch URL with code before cleanup)
    await client.send('Page.enable');

    // Enable Fetch interception for auth_codes responses to capture authorization code from redirect
    await client.send('Fetch.enable', {
      patterns: [
        { urlPattern: '*auth_codes*', requestStage: 'Response' }
      ]
    });

    console.log('✅ Browser launched successfully');
    console.log('   • CDP Network monitoring enabled');
    console.log('   • CDP Page frame tracking enabled');
    console.log('   • CDP Fetch interception enabled for auth_codes');
    console.log('');

    // Set up network listeners to capture auth response
    this.setupNetworkListeners(client);

    // NATURAL OAUTH FLOW: Start at target.com and let user navigate to sign in
    // CRITICAL: We must NOT inject our own OAuth state parameter!
    // Target's JavaScript manages the OAuth flow and state internally.
    // When we injected our own state, it caused duplicate auth_codes calls
    // with conflicting states, breaking the session binding.
    //
    // Evidence from HAR analysis:
    // 1. User clicks "Sign In" on target.com → auth_codes with TARGET's state
    // 2. After login, JS calls auth_codes (client_id only) → 302 with SAME state
    // 3. Server remembers the state from step 1, returns it in step 2
    //
    // When we injected our own state, Target's homepage JS created a NEW OAuth
    // session with a DIFFERENT state, causing the authorization code to bind
    // to the wrong session.

    console.log('🌐 Navigating to Target.com...');
    await page.goto('https://www.target.com/', { waitUntil: 'networkidle2' });
    console.log('✅ Loaded Target.com homepage');

    // Auto-dismiss Virginia Health Data Consent popup if present
    try {
      const consentBtn = await page.waitForXPath(
        "//button[contains(., 'Continue shopping')]",
        { timeout: 3000 }
      );
      if (consentBtn) {
        await consentBtn.click();
        console.log('✅ Dismissed Health Data Consent popup');
        await new Promise(resolve => setTimeout(resolve, 500));
      }
    } catch (e) {
      // No consent popup — continue normally
    }

    console.log('');

    // CAPTURE DEVICE FINGERPRINT EARLY (before login)
    // This is needed for immediate auth code exchange in Fetch interceptor
    console.log('🔍 Capturing device fingerprint BEFORE login (for immediate exchange)...');
    try {
      this.deviceFingerprint = await this.captureDeviceFingerprint(page);
      console.log('✅ Device fingerprint captured and ready for immediate exchange');
    } catch (err) {
      console.log(`⚠️  Could not capture device fingerprint early: ${err.message}`);
      console.log('   Will attempt to capture again after login');
    }
    console.log('');

    console.log('================================================================================');
    console.log('⏸️  WAITING FOR MANUAL LOGIN');
    console.log('================================================================================');
    console.log('');
    console.log('👤 Please complete the following steps:');
    console.log('   1. Click "Sign In" or the Account icon in the top right');
    console.log('   2. Click "Sign in" in the dropdown menu');
    console.log(`   3. Enter email: ${email}`);
    console.log('   4. Enter password');
    console.log('   5. Click "Sign in with password"');
    console.log('   6. Wait for login to complete');
    console.log('');
    console.log('ℹ️  IMPORTANT: Let Target\'s website handle the OAuth flow naturally.');
    console.log('   This ensures the authorization code binds correctly to your session.');
    console.log('');
    console.log('⏳ Script will automatically detect when login completes...');
    console.log('');

    // Wait for login to complete (tokens captured via CDP)
    await this.waitForLoginCompletion(600000); // 10 minute timeout

    if (!this.capturedTokens) {
      console.error('❌ Failed to capture authentication tokens');
      await browser.close();
      throw new Error('Login tokens not captured');
    }

    // Wait for JavaScript to complete OAuth flow (auth_codes redirect)
    // With the correct login page URL, this should happen automatically
    console.log('');
    console.log('================================================================================');
    console.log('🔍 WAITING FOR AUTHORIZATION CODE');
    console.log('================================================================================');
    console.log('');
    console.log('⏳ Waiting for JavaScript to complete OAuth flow...');
    console.log('   Login page will navigate to auth_codes endpoint automatically');
    console.log('   The 302 redirect contains the authorization code');
    console.log('');

    // Wait up to 15 seconds for the authorization code to be captured
    const authCodeStartTime = Date.now();
    const authCodeTimeout = 15000;

    while (!this.capturedAuthCode && (Date.now() - authCodeStartTime) < authCodeTimeout) {
      await new Promise(resolve => setTimeout(resolve, 500));

      // Check URL for code (backup method)
      try {
        const currentUrl = await page.evaluate('window.location.href');
        if (currentUrl.includes('code=')) {
          const urlObj = new URL(currentUrl);
          const code = urlObj.searchParams.get('code');
          if (code && !this.capturedAuthCode) {
            this.capturedAuthCode = code;
            console.log(`✅ Captured authorization code from URL: ${code.substring(0, 30)}...`);
          }
        }
      } catch (urlErr) {
        // Page may be navigating, ignore errors
      }
    }

    // Fallback: If code not captured, try manual navigation with frame tracking
    if (!this.capturedAuthCode) {
      console.log('⚠️  Authorization code not captured automatically');
      console.log('   Attempting manual auth_codes navigation as fallback...');
      console.log('   Using frame navigation tracking to catch code before URL cleanup');

      const authCodesUrl = 'https://gsp.target.com/gsp/authentications/v1/auth_codes?client_id=ecom-web-1.0.0';

      // Set up a one-time listener to catch the redirect URL with code
      const navigationPromise = new Promise((resolve) => {
        const handler = (params) => {
          if (params.frame.url.includes('code=')) {
            console.log(`🔍 [FALLBACK] Caught frame navigation: ${params.frame.url}`);
            resolve(params.frame.url);
          }
        };
        client.on('Page.frameNavigated', handler);

        // Clean up after timeout
        setTimeout(() => {
          client.off('Page.frameNavigated', handler);
          resolve(null);
        }, 10000);
      });

      try {
        // Start navigation (don't wait for networkidle, we want to catch the redirect)
        page.goto(authCodesUrl, { waitUntil: 'domcontentloaded', timeout: 10000 }).catch(() => {});

        // Wait for the frame navigation that contains the code
        const codeUrl = await navigationPromise;

        if (codeUrl && !this.capturedAuthCode) {
          try {
            const urlObj = new URL(codeUrl);
            const code = urlObj.searchParams.get('code');
            const state = urlObj.searchParams.get('state');
            if (code) {
              this.capturedAuthCode = code;
              console.log(`✅ Captured authorization code from fallback frame navigation!`);
              console.log(`   Code: ${code.substring(0, 30)}...`);
              console.log(`   State: ${state}`);
            }
          } catch (parseErr) {
            console.log(`   ⚠️  Could not parse fallback URL: ${parseErr.message}`);
          }
        }

        // Also check final URL as last resort (may be cleaned already)
        if (!this.capturedAuthCode) {
          const finalUrl = page.url();
          if (finalUrl.includes('code=')) {
            const urlObj = new URL(finalUrl);
            const code = urlObj.searchParams.get('code');
            if (code) {
              this.capturedAuthCode = code;
              console.log(`✅ Captured authorization code from final URL: ${code.substring(0, 30)}...`);
            }
          }
        }
      } catch (navErr) {
        console.log(`⚠️  Fallback navigation error: ${navErr.message}`);
      }
    }

    if (this.capturedAuthCode) {
      console.log(`✅ Authorization code captured successfully!`);
      console.log(`   Code: ${this.capturedAuthCode.substring(0, 30)}...`);
    } else {
      console.log(`⚠️  Authorization code not captured`);
      console.log(`   Token refresh may downgrade scope from ecom.med to ecom.low`);
    }

    // Wait for any pending navigations to settle
    try {
      await Promise.race([
        page.waitForNavigation({ timeout: 5000, waitUntil: 'networkidle2' }).catch(() => {}),
        new Promise(resolve => setTimeout(resolve, 3000))  // Fallback timeout
      ]);
    } catch (e) {
      // Navigation may have already completed, that's fine
    }

    // Give JavaScript time to set cookies and potentially call /client_tokens
    // Target's JS may need a few seconds to complete the OAuth flow
    console.log('⏳ Waiting for Target\'s JavaScript to complete OAuth flow...');
    console.log('   (Watching for /client_tokens calls...)');
    await new Promise(resolve => setTimeout(resolve, 5000));

    const currentUrl = await page.evaluate('window.location.href');
    console.log(`✅ Page stable at: ${currentUrl}`);

    // CAPTURE DEVICE FINGERPRINT (for long-term token refresh)
    console.log('');
    console.log('================================================================================');
    console.log('🔍 DEVICE FINGERPRINT STATUS');
    console.log('================================================================================');
    console.log('');

    let deviceFingerprint = this.deviceFingerprint; // Use fingerprint captured earlier

    if (deviceFingerprint) {
      console.log('✅ Device fingerprint was captured before login (used for immediate exchange)');
      console.log(`   Fields captured: ${Object.keys(deviceFingerprint).length}`);
    } else {
      // Fallback: capture fingerprint now
      console.log('📊 Extracting browser fingerprint for /client_tokens refresh...');
      try {
        deviceFingerprint = await this.captureDeviceFingerprint(page);
        this.deviceFingerprint = deviceFingerprint;
        console.log('✅ Device fingerprint captured successfully');
        console.log(`   Fields captured: ${Object.keys(deviceFingerprint).length}`);
      } catch (err) {
        console.error(`❌ Failed to capture device fingerprint: ${err.message}`);
        console.error('⚠️  Token refresh may not work without device fingerprint');
      }
    }

    // SKIP TOKEN EXCHANGE — Use browser tokens directly
    // Target's JS already exchanged the auth code during login (step 2 of OTP flow).
    // Our previous attempts to re-exchange caused token/session mismatch with login-session cookie:
    //   - auth_code exchange fails ("code already used") because Target's JS consumed it
    //   - refresh_token fallback succeeds but creates NEW tokens not bound to login-session
    //   - Result: login-session bound to step-2 tokens, but accessToken from our exchange → 401
    // HAR analysis confirms: browser authenticates with cookies only (no Bearer), all from same session.
    console.log('');
    console.log('================================================================================');
    console.log('USING BROWSER TOKENS DIRECTLY (no /client_tokens exchange)');
    console.log('================================================================================');
    console.log('');

    const currentTokenInfo = this.extractTokenInfo(this.capturedTokens.accessToken);
    console.log('Browser token info (from token_validations):');
    console.log(`   Scope: ${currentTokenInfo.scope}`);
    console.log(`   Status: ${currentTokenInfo.sut}`);
    console.log('   All cookies + tokens are from the same session as login-session');
    console.log('   Token refresh handled separately by refresh-token.exe');

    console.log('');
    console.log('================================================================================');
    console.log('🍪 CAPTURING COOKIES');
    console.log('================================================================================');
    console.log('');

    // Get all cookies from browser
    const cookies = await client.send('Network.getAllCookies');
    console.log(`✅ Captured ${cookies.cookies.length} cookies`);

    // Extract Target-specific cookies
    const targetCookies = cookies.cookies.filter(cookie =>
      cookie.domain.includes('target.com')
    );
    console.log(`✅ Found ${targetCookies.length} Target cookies`);

    // Extract refreshToken and idToken from browser cookies
    // These are from the same session as login-session — no mismatch
    const refreshTokenCookie = targetCookies.find(c => c.name === 'refreshToken');
    const idTokenCookie = targetCookies.find(c => c.name === 'idToken');

    if (refreshTokenCookie) {
      this.capturedTokens.refreshToken = refreshTokenCookie.value;
      console.log(`✅ Using refreshToken from browser cookie (same session as login-session)`);
    } else {
      console.log(`⚠️  refreshToken cookie not found`);
      this.capturedTokens.refreshToken = '';
    }

    if (idTokenCookie) {
      this.capturedTokens.idToken = idTokenCookie.value;
      console.log(`✅ Using idToken from browser cookie`);
    } else {
      console.log(`⚠️  idToken cookie not found`);
      this.capturedTokens.idToken = '';
    }

    // Use visitorId from browser cookie (hex format) for consistency with OTP flow
    const visitorIdCookie = targetCookies.find(c => c.name === 'visitorId');
    if (visitorIdCookie) {
      this.capturedTokens.visitorId = visitorIdCookie.value;
      console.log(`✅ Using visitorId from browser cookie: ${visitorIdCookie.value}`);
    }

    // accessToken from browser cookie — same session as login-session, no mismatch
    const accessTokenCookieVal = targetCookies.find(c => c.name === 'accessToken');
    if (accessTokenCookieVal) {
      this.capturedTokens.accessToken = accessTokenCookieVal.value;
      console.log('✅ Using accessToken from browser cookie (same session as login-session)');
    } else {
      console.log('⚠️  No accessToken cookie found — using token_validations value');
    }

    console.log('');
    console.log('🔍 DETAILED COOKIE ANALYSIS (for token refresh investigation):');
    console.log('━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');

    // Identify critical cookies for token refresh
    let accessTokenCookie = null;
    let loginSessionCookie = null;
    const longLivedCookies = [];
    const fourHourSeconds = 14400;

    targetCookies.forEach(cookie => {
      const expiresInSeconds = cookie.expires ? (cookie.expires - Date.now() / 1000) : 0;
      const expiresInHours = (expiresInSeconds / 3600).toFixed(1);

      // Flag for long-lived cookies
      const isLongLived = expiresInSeconds > fourHourSeconds;

      console.log(`\n📌 Cookie: ${cookie.name}`);
      console.log(`   Domain: ${cookie.domain}`);
      console.log(`   Path: ${cookie.path}`);
      console.log(`   Value Length: ${cookie.value ? cookie.value.length : 0} chars`);
      console.log(`   HttpOnly: ${cookie.httpOnly || false}`);
      console.log(`   Secure: ${cookie.secure || false}`);
      console.log(`   SameSite: ${cookie.sameSite || 'none'}`);

      if (cookie.expires) {
        const expiryDate = new Date(cookie.expires * 1000).toISOString();
        console.log(`   Expires: ${expiryDate} (${expiresInHours}h from now)`);
        if (isLongLived) {
          console.log(`   ⭐ LONG-LIVED (>${fourHourSeconds/3600}h)`);
        }
      } else {
        console.log(`   Expires: Session cookie`);
      }

      // Identify key cookies
      if (cookie.name === 'accessToken' || cookie.name === 'access_token') {
        accessTokenCookie = cookie;
        console.log(`   🔑 KEY COOKIE: accessToken (potential for token refresh)`);
      }

      if (cookie.name === 'login-session' || cookie.name === 'login_session') {
        loginSessionCookie = cookie;
        console.log(`   🔑 KEY COOKIE: login-session (may enable refresh)`);
      }

      if (isLongLived) {
        longLivedCookies.push({
          name: cookie.name,
          expiresInHours: expiresInHours,
          httpOnly: cookie.httpOnly,
          secure: cookie.secure
        });
      }
    });

    console.log('\n━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');
    console.log('📊 COOKIE ANALYSIS SUMMARY:');
    console.log(`   Total Target cookies: ${targetCookies.length}`);
    console.log(`   Long-lived cookies (>4h): ${longLivedCookies.length}`);
    console.log(`   accessToken cookie found: ${accessTokenCookie ? '✅ YES' : '❌ NO'}`);
    console.log(`   login-session cookie found: ${loginSessionCookie ? '✅ YES' : '❌ NO'}`);

    if (accessTokenCookie) {
      console.log(`\n   🔑 accessToken Cookie Details:`);
      console.log(`      Value length: ${accessTokenCookie.value.length} chars`);
      console.log(`      First 30 chars: ${accessTokenCookie.value.substring(0, 30)}...`);
      if (accessTokenCookie.expires) {
        const expiresInHours = ((accessTokenCookie.expires - Date.now() / 1000) / 3600).toFixed(1);
        console.log(`      Expires in: ${expiresInHours} hours`);
      }
    }

    if (loginSessionCookie) {
      console.log(`\n   🔑 login-session Cookie Details:`);
      console.log(`      Value length: ${loginSessionCookie.value.length} chars`);
      if (loginSessionCookie.expires) {
        const expiresInHours = ((loginSessionCookie.expires - Date.now() / 1000) / 3600).toFixed(1);
        console.log(`      Expires in: ${expiresInHours} hours`);
      }
    }

    if (longLivedCookies.length > 0) {
      console.log(`\n   ⭐ Long-lived cookies:`);
      longLivedCookies.forEach(c => {
        console.log(`      - ${c.name}: ${c.expiresInHours}h (HttpOnly: ${c.httpOnly}, Secure: ${c.secure})`);
      });
    }

    console.log('━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━');
    console.log('');

    // Build account data structure
    const accountData = {
      email: email,
      tokens: this.capturedTokens,
      cookies: targetCookies,
      shapeHeaders: this.capturedShapeHeaders || {},
      deviceFingerprint: deviceFingerprint,
      capturedAt: new Date().toISOString(),
      expiresAt: this.calculateExpiry(this.capturedTokens.accessToken),
      source: 'manual_login',
    };

    // Decode JWT token to show scope and status
    const tokenInfo = this.extractTokenInfo(this.capturedTokens.accessToken);

    console.log('');
    console.log('📊 Captured Tokens:');
    console.log(`   ✅ accessToken: ${this.capturedTokens.accessToken.substring(0, 30)}...`);
    console.log(`      🔍 JWT Scope (sco): ${tokenInfo.scope}`);
    console.log(`      🔍 JWT Status (sut): ${tokenInfo.sut}`);
    console.log(`      🔍 JWT Issuer: ${tokenInfo.iss}`);
    console.log(`      🔍 JWT Expires: ${tokenInfo.exp}`);
    console.log(`   ✅ refreshToken: ${this.capturedTokens.refreshToken ? this.capturedTokens.refreshToken.substring(0, 30) + '...' : 'N/A'}`);
    console.log(`   ✅ idToken: ${this.capturedTokens.idToken ? this.capturedTokens.idToken.substring(0, 30) + '...' : 'N/A'}`);
    console.log(`   ✅ accessTokenId: ${this.capturedTokens.accessTokenId}`);
    console.log(`   ✅ transactionId: ${this.capturedTokens.transactionId}`);
    console.log(`   ✅ visitorId: ${this.capturedTokens.visitorId}`);
    console.log(`   ⏰ expiresIn: 4 hours (${this.capturedTokens.expiresIn} seconds)`);
    console.log(`   ⏱️  expiresAt: ${this.capturedTokens.expiresAt}`);
    console.log('');

    // Warn if scope is not ecom.med
    if (tokenInfo.scope && !tokenInfo.scope.includes('ecom.med')) {
      console.log('⚠️  WARNING: Token scope is NOT ecom.med!');
      console.log(`   Current scope: ${tokenInfo.scope}`);
      console.log('   This may indicate session upgrade did not work properly');
      console.log('   Token refresh will likely maintain this lower scope');
      console.log('');
    } else if (tokenInfo.scope && tokenInfo.scope.includes('ecom.med')) {
      console.log('✅ Token scope includes ecom.med - good!');
      if (this.capturedAuthCode) {
        console.log('✅ Session was upgraded with authorization code');
        console.log('   Token refresh should maintain ecom.med scope');
      } else {
        console.log('⚠️  Token has ecom.med but was NOT upgraded with authorization code');
        console.log('   Scope may degrade to ecom.low on refresh (security measure)');
      }
      console.log('');
    }

    // Display Shape headers status
    const shapeHeaderCount = this.capturedShapeHeaders ? Object.keys(this.capturedShapeHeaders).length : 0;
    if (shapeHeaderCount > 0) {
      console.log('🔐 Shape Security Headers:');
      console.log(`   ✅ Captured: ${shapeHeaderCount}/${SHAPE_HEADERS.length} headers`);
      console.log(`   ⏰ Valid for: 4 hours (same as access token)`);
      console.log('');
    } else {
      console.log('⚠️  Shape Security Headers:');
      console.log('   ❌ No Shape headers captured during login');
      console.log('   ⚠️  Profile setup may require Shape headers from cookie bank');
      console.log('');
    }

    console.log('ℹ️  Note: All 4 authentication cookies (accessToken, refreshToken, idToken, visitorId) required');

    // Save to Redis
    console.log('');
    console.log('================================================================================');
    console.log('💾 SAVING TO REDIS');
    console.log('================================================================================');
    console.log('');

    await this.saveToRedis(email, accountData);

    console.log('✅ Successfully saved to Redis');
    console.log('');
    console.log('================================================================================');
    console.log('✅ MANUAL LOGIN CAPTURE COMPLETE');
    console.log('================================================================================');
    console.log('');

    // Close browser
    await browser.close();
    console.log('🔒 Browser closed');

    return accountData;
    } finally {
      // Clean up proxy auth extension temp directory
      if (proxyExtDir) {
        try {
          const fs = require('fs');
          fs.rmSync(proxyExtDir, { recursive: true, force: true });
        } catch (e) { /* ignore cleanup errors */ }
      }
    }
  }

  /**
   * Set up CDP network listeners to capture auth response
   */
  setupNetworkListeners(client) {
    // Track request IDs to URLs
    const requestIdToUrl = {};

    // ==========================================================================
    // FETCH INTERCEPTION: Handle auth_codes and client_tokens
    // ==========================================================================
    // Capture authorization code from auth_codes redirect Location header
    client.on('Fetch.requestPaused', async (params) => {
      const url = params.request.url;

      // Handle auth_codes responses - capture authorization code
      if (url.includes('auth_codes')) {
        console.log(`🔍 [FETCH] Intercepted auth_codes response`);
        console.log(`   URL: ${url}`);
        console.log(`   Status: ${params.responseStatusCode}`);

        // Check if it's a redirect with authorization code
        if (params.responseStatusCode >= 300 && params.responseStatusCode < 400) {
          const locationHeader = params.responseHeaders?.find(
            h => h.name.toLowerCase() === 'location'
          );

          if (locationHeader && locationHeader.value.includes('code=')) {
            console.log(`✅ [FETCH] Found authorization code in redirect!`);
            console.log(`   Original Location: ${locationHeader.value}`);

            try {
              const redirectUrl = new URL(locationHeader.value, 'https://www.target.com');
              const code = redirectUrl.searchParams.get('code');
              const state = redirectUrl.searchParams.get('state');

              if (code && !this.capturedAuthCode) {
                this.capturedAuthCode = code;
                console.log(`✅ Captured authorization code via Fetch interception!`);
                console.log(`   Code: ${code.substring(0, 30)}...`);
                console.log(`   State: ${state}`);
                console.log(`   Will exchange AFTER login completes (letting Target's JS finish first)`);
              } else if (code) {
                console.log(`🔄 [FETCH] Another auth code detected (ignoring, already exchanged)`);
                console.log(`   Code: ${code.substring(0, 30)}...`);
              }
            } catch (err) {
              console.log(`   ⚠️ Could not parse Location URL: ${err.message}`);
            }
          }
        }

        // Handle spa_auth_codes JSON response (fallback path)
        if (url.includes('spa_auth_codes') && params.responseStatusCode === 200) {
          console.log(`🔍 [FETCH] Intercepted spa_auth_codes JSON response`);
          try {
            const body = await client.send('Fetch.getResponseBody', { requestId: params.requestId });
            if (body.body) {
              const decoded = body.base64Encoded ? Buffer.from(body.body, 'base64').toString() : body.body;
              const data = JSON.parse(decoded);

              const authCode = data.response_data?.auth_code || data.auth_code || data.code;
              if (authCode && !this.capturedAuthCode) {
                this.capturedAuthCode = authCode;
                console.log(`✅ [FETCH] Captured auth code from spa_auth_codes JSON!`);
                console.log(`   Code: ${authCode.substring(0, 30)}...`);
                console.log(`   Will exchange AFTER login completes`);
              }
            }
          } catch (err) {
            console.log(`   ⚠️ Could not parse spa_auth_codes response: ${err.message}`);
          }
        }
      }

      // Continue the request (don't block it) - let redirect proceed with ?code= intact
      // Target's JS will call /client_tokens which we intercept above
      try {
        await client.send('Fetch.continueRequest', { requestId: params.requestId });
      } catch (e) {
        // Request may have already been handled
      }
    });

    // ==========================================================================
    // PAGE FRAME NAVIGATION: Backup method to catch URL before JS cleanup
    // ==========================================================================
    // Listen for frame navigation to catch URL with code before Target's
    // homepage JavaScript cleans it from the URL.
    client.on('Page.frameNavigated', (params) => {
      const url = params.frame.url;
      if (url.includes('code=') && !this.capturedAuthCode) {
        console.log(`🔍 [FRAME] Caught navigation with code: ${url}`);
        try {
          const urlObj = new URL(url);
          const code = urlObj.searchParams.get('code');
          const state = urlObj.searchParams.get('state');
          if (code) {
            this.capturedAuthCode = code;
            console.log(`✅ Captured authorization code from frame navigation!`);
            console.log(`   Code: ${code.substring(0, 30)}...`);
            console.log(`   State: ${state}`);
          }
        } catch (e) {
          console.log(`   ⚠️ Could not parse URL: ${e.message}`);
        }
      }
    });

    client.on('Network.requestWillBeSent', (params) => {
      requestIdToUrl[params.requestId] = params.request.url;
    });

    // Capture response containing tokens
    client.on('Network.responseReceived', async (params) => {
      const url = requestIdToUrl[params.requestId] || params.response.url;

      // DEBUG: Log all GSP authentication endpoints and any OAuth-related URLs
      if (url.includes('gsp.target.com/gsp/')) {
        if (url.includes('auth') || url.includes('token') || url.includes('oauth')) {
          console.log(`🔍 [NETWORK] GSP endpoint: ${url}`);
          console.log(`   Status: ${params.response.status} ${params.response.statusText}`);
        }
      }

      // CRITICAL: Monitor /client_tokens calls - this is key for ecom.med scope binding
      if (url.includes('client_tokens')) {
        console.log(`🔑 [CLIENT_TOKENS] Target's JS called /client_tokens!`);
        console.log(`   URL: ${url}`);
        console.log(`   Status: ${params.response.status}`);

        // Try to get the request body to see what grant_type was used
        try {
          const responseBody = await client.send('Network.getResponseBody', {
            requestId: params.requestId,
          });
          if (responseBody.body) {
            const body = JSON.parse(responseBody.body);
            console.log(`   Response scope: ${body.scope || 'N/A'}`);
            if (body.access_token) {
              // Decode JWT to see scope
              const parts = body.access_token.split('.');
              if (parts.length === 3) {
                const payload = JSON.parse(Buffer.from(parts[1], 'base64').toString());
                console.log(`   Token scope (sco): ${payload.sco}`);
                console.log(`   Token status (sut): ${payload.sut}`);
              }
            }
          }
        } catch (e) {
          // Response body may not be available
        }
      }

      // Detect credential_validations success (202 = credentials accepted)
      if (url.includes('credential_validations') && params.response.status === 202) {
        console.log(`✅ [LOGIN] Credential validation successful!`);
        console.log(`   Now waiting for token_validations, then will trigger auth_codes navigation...`);
        this.credentialValidationSuccess = true;
      }

      // Track auth_codes endpoint requests (OAuth flow initiation)
      if (url.includes('authentications/v1/auth_codes')) {
        console.log(`🔍 [OAUTH] Auth codes endpoint: ${url}`);
        console.log(`   Status: ${params.response.status} ${params.response.statusText}`);

        // Check for redirect with authorization code
        if (params.response.status >= 300 && params.response.status < 400) {
          const location = params.response.headers['location'] || params.response.headers['Location'];
          if (location) {
            console.log(`🔀 [OAUTH] Redirect to: ${location}`);

            // Check if this is the authorization code redirect
            if (location.includes('?code=')) {
              console.log(`✅ Authorization code detected in redirect!`);

              // Try to extract code from redirect Location header
              try {
                const redirectUrl = new URL(location, 'https://www.target.com');
                const code = redirectUrl.searchParams.get('code');
                const state = redirectUrl.searchParams.get('state');
                const status = redirectUrl.searchParams.get('status');

                if (code && !this.capturedAuthCode) {
                  this.capturedAuthCode = code;
                  console.log(`✅ Captured authorization code from network: ${code.substring(0, 30)}...`);
                  console.log(`   State: ${state}`);
                  console.log(`   Status: ${status}`);
                }
              } catch (urlErr) {
                console.log(`   ⚠️  Could not parse redirect URL: ${urlErr.message}`);
              }
            }
          }
        }
      }

      // Also log any redirects that might contain authorization code
      if (params.response.status >= 300 && params.response.status < 400) {
        const location = params.response.headers['location'] || params.response.headers['Location'];
        if (location) {
          console.log(`🔀 [REDIRECT] ${params.response.status} → ${location}`);

          // Check if redirect URL contains authorization code
          if (location.includes('code=')) {
            console.log(`✅ Redirect URL contains authorization code!`);
            try {
              const redirectUrl = new URL(location, 'https://www.target.com');
              const code = redirectUrl.searchParams.get('code') ||
                          redirectUrl.searchParams.get('auth_code') ||
                          redirectUrl.searchParams.get('authorization_code');

              if (code && !this.capturedAuthCode) {
                this.capturedAuthCode = code;
                console.log(`✅ Captured authorization code from redirect: ${code.substring(0, 30)}...`);
              }
            } catch (urlErr) {
              console.log(`   ⚠️  Could not parse redirect URL: ${urlErr.message}`);
            }
          }
        }
      }

      // Look for spa_auth_codes endpoint (returns authorization code after login)
      if (url.includes('spa_auth_codes') || url.includes('auth_code') || url.includes('authorization')) {
        console.log(`🔍 Detected potential authorization code endpoint: ${url}`);

        try {
          // Get response body
          const response = await client.send('Network.getResponseBody', {
            requestId: params.requestId,
          });

          if (response.body) {
            console.log(`   Response status: ${params.response.status}`);
            console.log(`   Response body length: ${response.body.length} bytes`);

            try {
              const body = JSON.parse(response.body);
              console.log(`   Response keys: ${Object.keys(body).join(', ')}`);

              // Check if response contains authorization code (try multiple field names)
              const code = body.code || body.auth_code || body.authorization_code || body.authCode;

              if (code) {
                console.log('✅ Found authorization code in network response!');
                this.capturedAuthCode = code;
                console.log(`   Code: ${code.substring(0, 30)}...`);
                console.log(`   Code length: ${code.length} characters`);
              } else {
                console.log(`   ⚠️  Response body does not contain authorization code`);
                console.log(`   Body preview: ${JSON.stringify(body).substring(0, 200)}...`);
              }
            } catch (parseErr) {
              console.log(`   ⚠️  Response is not JSON: ${response.body.substring(0, 200)}...`);
            }
          } else {
            console.log(`   ⚠️  No response body available`);
          }
        } catch (err) {
          // Some responses may not have body, ignore
          if (!err.message.includes('No resource with given identifier')) {
            console.error(`⚠️  Error capturing auth code response: ${err.message}`);
          }
        }
      }

      // Look for token_validations endpoint (final step of login)
      if (url.includes('token_validations')) {
        console.log(`🔍 Detected auth response: ${url}`);

        try {
          // Get response body
          const response = await client.send('Network.getResponseBody', {
            requestId: params.requestId,
          });

          if (response.body) {
            const body = JSON.parse(response.body);

            // Check if response contains tokens
            if (body.access_token) {
              console.log('✅ Found authentication tokens in response!');

              // Capture actual token structure from Target API
              this.capturedTokens = {
                accessToken: body.access_token,
                accessTokenId: body.access_token_id,
                transactionId: body.transaction_id,
                expiresIn: 14400,  // 4 hours in seconds (from HAR analysis)
                expiresAt: new Date(Date.now() + (14400 * 1000)).toISOString(),
                visitorId: this.extractVisitorIdFromJWT(body.access_token) || 'unknown',
              };

              this.loginCompleted = true;
            }
          }
        } catch (err) {
          // Some responses may not have body, ignore
          if (!err.message.includes('No resource with given identifier')) {
            console.error(`⚠️  Error capturing response: ${err.message}`);
          }
        }
      }
    });

    // Capture Shape Security headers from requests
    // CRITICAL: Use requestWillBeSentExtraInfo instead of requestWillBeSent
    // ExtraInfo is guaranteed to have all headers including Shape headers added by JavaScript
    client.on('Network.requestWillBeSentExtraInfo', (params) => {
      const headers = params.headers;

      // Check if this request has Shape headers
      const hasShapeHeaders = SHAPE_HEADERS.some(h => headers[h]);

      if (hasShapeHeaders && !this.capturedShapeHeaders) {
        this.capturedShapeHeaders = {};

        // Extract all Shape headers
        SHAPE_HEADERS.forEach(headerName => {
          if (headers[headerName]) {
            this.capturedShapeHeaders[headerName] = headers[headerName];
          }
        });

        const capturedCount = Object.keys(this.capturedShapeHeaders).length;
        console.log(`🔐 Captured ${capturedCount}/${SHAPE_HEADERS.length} Shape Security headers`);

        // Display captured headers for debugging
        if (capturedCount > 0) {
          console.log('   Headers captured:');
          Object.keys(this.capturedShapeHeaders).forEach(key => {
            const value = this.capturedShapeHeaders[key];
            const preview = value.length > 30 ? value.substring(0, 30) + '...' : value;
            console.log(`   - ${key}: ${preview}`);
          });
        }
      }
    });
  }

  /**
   * Extract visitor ID from JWT access token payload
   */
  extractVisitorIdFromJWT(accessToken) {
    try {
      // JWT format: header.payload.signature
      const parts = accessToken.split('.');
      if (parts.length !== 3) {
        return 'unknown';
      }

      // Decode payload (base64)
      const payload = JSON.parse(Buffer.from(parts[1], 'base64').toString());

      // Extract visitor ID from payload (tv1 field or sub field)
      return payload.tv1 || payload.sub || 'unknown';
    } catch (err) {
      console.warn(`⚠️  Could not extract visitor ID from JWT: ${err.message}`);
      return 'unknown';
    }
  }

  /**
   * Extract and display token scope and status from JWT access token
   */
  extractTokenInfo(accessToken) {
    try {
      // JWT format: header.payload.signature
      const parts = accessToken.split('.');
      if (parts.length !== 3) {
        return { scope: 'unknown', sut: 'unknown' };
      }

      // Decode payload (base64)
      const payload = JSON.parse(Buffer.from(parts[1], 'base64').toString());

      // Extract scope (sco field) and sut (user type) field
      return {
        scope: payload.sco || 'unknown',
        sut: payload.sut || 'unknown',
        exp: payload.exp ? new Date(payload.exp * 1000).toISOString() : 'unknown',
        iss: payload.iss || 'unknown'
      };
    } catch (err) {
      console.warn(`⚠️  Could not parse JWT token: ${err.message}`);
      return { scope: 'unknown', sut: 'unknown' };
    }
  }

  /**
   * Capture complete device fingerprint from browser
   * Returns all 57 fields required for /client_tokens refresh endpoint
   */
  async captureDeviceFingerprint(page) {
    console.log('   🔍 Extracting device fingerprint from browser...');

    // STEP 1: Inject helper functions into the page
    await page.addScriptTag({ content: FINGERPRINT_HELPERS_SCRIPT });

    // STEP 2: Call page.evaluate() with a simple function that uses the helpers
    const fingerprintRaw = await page.evaluate(`(() => {
      // All helpers are now available as window.__helperName()
      const webglInfo = window.__getWebGLInfo();
      return {
        user_agent: navigator.userAgent,
        language: navigator.language || 'en-US',
        canvas: window.__getCanvasFingerprint(),
        color_depth: String(screen.colorDepth),
        device_memory: String(navigator.deviceMemory || 'unknown'),
        pixel_ratio: String(window.devicePixelRatio || 'unknown'),
        hardware_concurrency: String(navigator.hardwareConcurrency || 'unknown'),
        resolution: JSON.stringify([screen.width, screen.height]),
        available_resolution: JSON.stringify([screen.availWidth, screen.availHeight]),
        timezone_offset: String(new Date().getTimezoneOffset()),
        session_storage: '1',
        local_storage: '1',
        indexed_db: '1',
        add_behavior: 'unknown',
        open_database: 'unknown',
        cpu_class: 'unknown',
        navigator_platform: navigator.platform,
        do_not_track: String(navigator.doNotTrack || 'unknown'),
        regular_plugins: window.__getPluginString(),
        adblock: 'false',
        has_lied_languages: 'false',
        has_lied_resolution: 'false',
        has_lied_os: 'false',
        has_lied_browser: 'false',
        touch_support: JSON.stringify([
          navigator.maxTouchPoints || 0,
          'ontouchstart' in window,
          'TouchEvent' in window
        ]),
        js_fonts: window.__getJSFonts(),
        navigator_vendor: navigator.vendor || '',
        navigator_webdriver: String(navigator.webdriver || 'false'),
        navigator_app_name: navigator.appName || 'Netscape',
        navigator_app_code_name: navigator.appCodeName || 'Mozilla',
        navigator_app_version: navigator.appVersion || '',
        navigator_languages: JSON.stringify(navigator.languages || ['en-US']),
        navigator_cookies_enabled: String(navigator.cookieEnabled),
        navigator_java_enabled: String(navigator.javaEnabled ? navigator.javaEnabled() : 'false'),
        visitor_id: window.__getVisitorId(),
        tealeaf_id: window.__getTealeafId(),
        webgl: webglInfo.renderer,
        webgl_vendor: webglInfo.vendor
      };
    })()`);

    // STEP 3: Parse user agent to extract browser/OS/engine info
    const parser = new UAParser(fingerprintRaw.user_agent);
    const uaResult = parser.getResult();

    const fingerprint = {
      ...fingerprintRaw,
      browser_name: uaResult.browser.name || 'Unknown',
      browser_version: uaResult.browser.version || 'Unknown',
      engine_name: uaResult.engine.name || 'Unknown',
      engine_version: uaResult.engine.version || 'Unknown',
      os_name: uaResult.os.name || 'Unknown',
      os_version: uaResult.os.version || 'Unknown',
      cpu_architecture: uaResult.cpu.architecture || 'Unknown',
      device_vendor: uaResult.device.vendor || 'Unknown',
      device_model: uaResult.device.model || 'Unknown',
      device_type: uaResult.device.type || 'Unknown'
    };

    console.log(`   ✅ Captured ${Object.keys(fingerprint).length} fingerprint fields`);
    console.log(`      - canvas: ${fingerprint.canvas}`);
    console.log(`      - hardware_concurrency: ${fingerprint.hardware_concurrency}`);
    console.log(`      - resolution: ${fingerprint.resolution}`);
    console.log(`      - visitor_id: ${fingerprint.visitor_id}`);
    console.log(`      - tealeaf_id: ${fingerprint.tealeaf_id.substring(0, 20)}...`);
    console.log(`      - browser: ${fingerprint.browser_name} ${fingerprint.browser_version}`);
    console.log(`      - os: ${fingerprint.os_name} ${fingerprint.os_version}`);
    console.log(`      - engine: ${fingerprint.engine_name} ${fingerprint.engine_version}`);
    console.log(`      - webgl: ${fingerprint.webgl.substring(0, 30)}...`);

    return fingerprint;
  }

  /**
   * Exchange authorization code IMMEDIATELY during Fetch interception
   * Called synchronously before allowing redirect to continue
   * This ensures WE exchange the code first with OUR device fingerprint
   */
  async exchangeAuthCodeImmediately(code) {
    if (!this.cdpClient) {
      throw new Error('CDP client not available for immediate exchange');
    }

    // Get cookies from browser for the axios request
    const allCookies = await this.cdpClient.send('Network.getAllCookies');
    const targetCookies = allCookies.cookies.filter(c => c.domain.includes('target.com'));
    const cookieHeader = targetCookies.map(c => `${c.name}=${c.value}`).join('; ');

    console.log(`   📍 Including ${targetCookies.length} cookies from browser`);

    // Use device fingerprint if captured, otherwise minimal version
    const deviceInfo = this.deviceFingerprint || {
      visitor_id: `019${Math.random().toString(36).substring(2, 15).toUpperCase()}`,
      tealeaf_id: Math.random().toString(36).substring(2, 15),
    };

    // Get user agent from device fingerprint or use default
    const userAgent = this.deviceFingerprint?.user_agent ||
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36';

    const response = await axios.post(
      'https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens',
      {
        grant_type: 'authorization_code',
        client_credential: {
          client_id: 'ecom-web-1.0.0',
        },
        merge: 'cart',
        device_info: deviceInfo,
        code: code,
      },
      {
        headers: {
          'Content-Type': 'application/json',
          'Accept': 'application/json',
          'Cookie': cookieHeader,
          'User-Agent': userAgent,
          'Origin': 'https://www.target.com',
          'Referer': 'https://www.target.com/',
          'Accept-Language': 'en-US,en;q=0.9',
          'Accept-Encoding': 'gzip, deflate, br',
          'Sec-Fetch-Dest': 'empty',
          'Sec-Fetch-Mode': 'cors',
          'Sec-Fetch-Site': 'same-site'
        },
        validateStatus: (status) => status < 500 // Accept 2xx, 3xx, 4xx
      }
    );

    if (response.status === 201 || response.status === 200) {
      // Store the tokens from our exchange
      this.exchangedTokens = response.data;

      // Extract scope from the token
      const tokenInfo = this.extractTokenInfo(response.data.access_token);
      console.log(`   ✅ Immediate exchange successful!`);
      console.log(`   📊 Scope: ${tokenInfo.scope}`);
      console.log(`   📊 Status: ${tokenInfo.sut}`);
      console.log(`   📊 Response fields: ${Object.keys(response.data).join(', ')}`);

      // Log refresh_token status (CRITICAL for maintaining scope on refresh)
      if (response.data.refresh_token) {
        console.log(`   ✅ Got refresh_token from exchange: ${response.data.refresh_token.substring(0, 30)}...`);
        console.log(`   This refresh_token is bound to our device fingerprint!`);
      } else {
        console.log(`   ⚠️  No refresh_token in exchange response`);
        console.log(`   Will need to use browser cookie (may cause scope downgrade)`);
      }

      if (tokenInfo.scope && tokenInfo.scope.includes('ecom.med')) {
        console.log(`   ✅ Got ecom.med scope - device fingerprint bound to session!`);
      }
    } else {
      console.log(`   ⚠️ Exchange returned status ${response.status}`);
      console.log(`   Response: ${JSON.stringify(response.data)}`);
      throw new Error(`Exchange failed with status ${response.status}`);
    }
  }

  /**
   * Upgrade session for checkout using authorization code
   * Calls /client_tokens API directly via axios (not page.evaluate)
   * This avoids "Execution context destroyed" errors from page navigation
   */
  async upgradeSessionForCheckout(page, deviceFingerprint = null, cdpClient = null) {
    if (!this.capturedAuthCode) {
      throw new Error('No authorization code captured - cannot upgrade session');
    }

    console.log('📤 Calling /client_tokens API with authorization code...');
    console.log('   Using axios (direct HTTP) instead of page.evaluate() to avoid navigation issues');

    // Use full device fingerprint if available, otherwise use minimal version
    const deviceInfo = deviceFingerprint || {
      visitor_id: this.capturedTokens.visitorId,
      tealeaf_id: Math.random().toString(36).substring(2, 15),
    };

    if (deviceFingerprint) {
      console.log('   ✅ Using FULL device fingerprint (57 fields)');
    } else {
      console.log('   ⚠️  Using minimal device_info (visitor_id + tealeaf_id only)');
    }

    try {
      // Get cookies from the browser to include in the axios request
      let cookieHeader = '';
      if (cdpClient) {
        const allCookies = await cdpClient.send('Network.getAllCookies');
        const targetCookies = allCookies.cookies.filter(c => c.domain.includes('target.com'));

        // Build Cookie header string
        cookieHeader = targetCookies
          .map(c => `${c.name}=${c.value}`)
          .join('; ');

        console.log(`   📍 Including ${targetCookies.length} cookies from browser`);
      } else {
        console.log('   ⚠️  No CDP client - request may fail without cookies');
      }

      // Get user agent from device fingerprint or use default
      const userAgent = deviceFingerprint?.user_agent ||
        'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36';

      // Make the /client_tokens call via axios (outside browser context)
      const response = await axios.post(
        'https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens',
        {
          grant_type: 'authorization_code',
          client_credential: {
            client_id: 'ecom-web-1.0.0',
          },
          merge: 'cart',
          device_info: deviceInfo,
          code: this.capturedAuthCode,
        },
        {
          headers: {
            'Content-Type': 'application/json',
            'Accept': 'application/json',
            'Cookie': cookieHeader,
            'User-Agent': userAgent,
            'Origin': 'https://www.target.com',
            'Referer': 'https://www.target.com/',
            'Accept-Language': 'en-US,en;q=0.9',
            'Accept-Encoding': 'gzip, deflate, br',
            'Sec-Fetch-Dest': 'empty',
            'Sec-Fetch-Mode': 'cors',
            'Sec-Fetch-Site': 'same-site'
          },
          validateStatus: (status) => status < 500 // Accept 2xx, 3xx, 4xx
        }
      );

      const result = {
        status: response.status,
        body: response.data
      };

      if (result.status !== 201 && result.status !== 200) {
        console.error(`❌ /client_tokens returned status ${result.status}`);
        console.error(`   Response: ${JSON.stringify(result.body)}`);
        throw new Error(`Session upgrade failed with status ${result.status}`);
      }

      console.log(`✅ /client_tokens call successful (status ${result.status})`);
      console.log('   OAuth session properly established!');

      // Extract upgraded tokens from response
      if (result.body && result.body.access_token) {
        console.log('   ✅ Upgraded tokens received from /client_tokens');

        // Store full exchange response so cookie extraction can use refresh_token/id_token
        this.exchangedTokens = result.body;

        // Update captured tokens with upgraded versions
        this.capturedTokens = {
          accessToken: result.body.access_token,
          accessTokenId: result.body.access_token_id || this.capturedTokens.accessTokenId,
          transactionId: result.body.transaction_id || this.capturedTokens.transactionId,
          expiresIn: result.body.expires_in || 14400,
          expiresAt: new Date(Date.now() + ((result.body.expires_in || 14400) * 1000)).toISOString(),
          visitorId: this.capturedTokens.visitorId, // Preserve existing; overwritten below from cookie
        };

        // Use visitorId from browser cookie (hex format) — matches what working OTP flow uses
        // JWT tv1 field is numeric which causes mismatches
        const allCookies = await this.cdpClient.send('Network.getAllCookies');
        const visitorIdCookie = allCookies.cookies.find(c => c.name === 'visitorId' && c.domain.includes('target.com'));
        if (visitorIdCookie) {
          this.capturedTokens.visitorId = visitorIdCookie.value;
          console.log(`   ✅ Using visitorId from browser cookie: ${visitorIdCookie.value}`);
        }

        // Decode and display upgraded token info
        const upgradedInfo = this.extractTokenInfo(this.capturedTokens.accessToken);
        console.log('   📊 Upgraded Token Info:');
        console.log(`      - Scope (sco): ${upgradedInfo.scope}`);
        console.log(`      - Status (sut): ${upgradedInfo.sut}`);
        console.log(`      - Expires: ${upgradedInfo.exp}`);

        if (upgradedInfo.scope && upgradedInfo.scope.includes('ecom.med')) {
          console.log('   ✅ Confirmed: Tokens have sco:"ecom.med,openid" (full scope)');
        } else {
          console.log(`   ⚠️  Warning: Tokens have scope "${upgradedInfo.scope}" (expected ecom.med)`);
        }

        if (upgradedInfo.sut === 'R') {
          console.log('   ✅ Confirmed: Tokens have sut:"R" (Registered status)');
        } else {
          console.log(`   ⚠️  Warning: Tokens have sut:"${upgradedInfo.sut}" (expected R)`);
        }

        console.log('   ✅ Device fingerprint associated with session');
        console.log('   ✅ Token refresh should now maintain ecom.med scope');
      } else {
        console.log('   ⚠️  Response does not contain access_token field');
        console.log('   ⚠️  Using originally captured tokens (upgrade may not have worked)');
      }

      // Wait a moment for any side effects
      await new Promise(resolve => setTimeout(resolve, 500));

    } catch (err) {
      // Handle axios errors with more detail
      if (err.response) {
        console.error(`❌ /client_tokens HTTP error: ${err.response.status}`);
        console.error(`   Response: ${JSON.stringify(err.response.data)}`);
        throw new Error(`Session upgrade failed with status ${err.response.status}: ${JSON.stringify(err.response.data)}`);
      }
      throw new Error(`Failed to upgrade session: ${err.message}`);
    }
  }

  /**
   * Refresh tokens via /client_tokens with grant_type=refresh_token
   * This produces standalone tokens that work from any context (no 401).
   * Same request that refresh-token.exe makes every 4 hours.
   * (Reference: refresh_token_with_cookies_file.js lines 253-293)
   */
  async refreshTokenViaClientTokens(deviceFingerprint, cdpClient) {
    console.log('🔄 Refreshing token via /client_tokens (refresh_token grant)...');

    const deviceInfo = deviceFingerprint || {
      visitor_id: this.capturedTokens.visitorId,
    };

    // Get ALL cookies from browser (includes refreshToken as cookie, NOT in body)
    let cookieHeader = '';
    if (cdpClient) {
      const allCookies = await cdpClient.send('Network.getAllCookies');
      const targetCookies = allCookies.cookies.filter(c => c.domain.includes('target.com'));
      cookieHeader = targetCookies.map(c => `${c.name}=${c.value}`).join('; ');
      console.log(`   Including ${targetCookies.length} cookies from browser`);
    } else {
      console.log('   ⚠️  No CDP client - request may fail without cookies');
    }

    const userAgent = deviceFingerprint?.user_agent ||
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36';

    const bodyData = {
      grant_type: 'refresh_token',
      client_credential: {
        client_id: 'ecom-web-1.0.0',
      },
      device_info: deviceInfo,
    };
    const bodyString = JSON.stringify(bodyData);

    const response = await axios.post(
      'https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens',
      bodyString,
      {
        headers: {
          'Content-Type': 'application/json; charset=utf-8',
          'Content-Length': String(Buffer.from(bodyString, 'utf-8').length),
          'Accept': 'application/json',
          'Cookie': cookieHeader,
          'User-Agent': userAgent,
          'Origin': 'https://www.target.com',
          'Referer': 'https://www.target.com/',
          'Accept-Language': 'en-US,en;q=0.9',
          'Accept-Encoding': 'gzip, deflate, br',
          'Sec-Fetch-Dest': 'empty',
          'Sec-Fetch-Mode': 'cors',
          'Sec-Fetch-Site': 'same-site',
          'Connection': 'keep-alive',
        },
        validateStatus: (status) => status < 500,
      }
    );

    if (response.status !== 201 && response.status !== 200) {
      console.error(`❌ /client_tokens refresh returned status ${response.status}`);
      console.error(`   Response: ${JSON.stringify(response.data)}`);
      throw new Error(`Token refresh failed with status ${response.status}`);
    }

    const result = response.data;
    if (!result || !result.access_token) {
      console.error('❌ No access_token in refresh response');
      throw new Error('No access_token in refresh response');
    }

    console.log(`✅ Token refresh via /client_tokens successful! (status ${response.status})`);

    // Store exchange results (same structure as upgradeSessionForCheckout)
    this.exchangedTokens = result;

    // Update captured tokens
    this.capturedTokens = {
      accessToken: result.access_token,
      accessTokenId: result.access_token_id || this.capturedTokens.accessTokenId,
      transactionId: result.transaction_id || this.capturedTokens.transactionId,
      expiresIn: result.expires_in || 14400,
      expiresAt: new Date(Date.now() + ((result.expires_in || 14400) * 1000)).toISOString(),
      visitorId: this.capturedTokens.visitorId,
    };

    // Preserve visitorId from browser cookie
    if (cdpClient) {
      const allCookies2 = await cdpClient.send('Network.getAllCookies');
      const visitorIdCookie = allCookies2.cookies.find(c => c.name === 'visitorId' && c.domain.includes('target.com'));
      if (visitorIdCookie) {
        this.capturedTokens.visitorId = visitorIdCookie.value;
      }
    }

    // Log token details
    const tokenInfo = this.extractTokenInfo(result.access_token);
    console.log('   📊 Refreshed Token Info:');
    console.log(`      - Scope (sco): ${tokenInfo.scope}`);
    console.log(`      - Status (sut): ${tokenInfo.sut}`);
    console.log(`      - Expires: ${tokenInfo.exp}`);

    if (tokenInfo.scope && tokenInfo.scope.includes('ecom.med')) {
      console.log('   ✅ Confirmed: ecom.med scope preserved');
    } else {
      console.log(`   ⚠️  Scope is "${tokenInfo.scope}" (may be downgraded)`);
    }

    if (result.refresh_token) {
      console.log('   ✅ New refresh_token received (token rotation)');
    }

    await new Promise(resolve => setTimeout(resolve, 500));
  }

  /**
   * Wait for login to complete (tokens captured)
   */
  async waitForLoginCompletion(timeoutMs) {
    const startTime = Date.now();

    while (!this.loginCompleted) {
      // Check timeout
      if (Date.now() - startTime > timeoutMs) {
        throw new Error('Login timeout: Manual login not completed within 10 minutes');
      }

      // Wait 500ms before checking again
      await new Promise(resolve => setTimeout(resolve, 500));
    }
  }

  /**
   * Calculate token expiry from JWT
   */
  calculateExpiry(accessToken) {
    try {
      // JWT format: header.payload.signature
      const parts = accessToken.split('.');
      if (parts.length !== 3) {
        // Not a JWT, use default 1 hour expiry
        return new Date(Date.now() + 60 * 60 * 1000).toISOString();
      }

      // Decode payload (base64)
      const payload = JSON.parse(Buffer.from(parts[1], 'base64').toString());

      // Get exp claim (seconds since epoch)
      if (payload.exp) {
        return new Date(payload.exp * 1000).toISOString();
      }
    } catch (err) {
      console.warn(`⚠️  Could not parse token expiry: ${err.message}`);
    }

    // Default to 1 hour from now
    return new Date(Date.now() + 60 * 60 * 1000).toISOString();
  }

  /**
   * Save captured data to Redis
   */
  async saveToRedis(email, accountData) {
    // Save complete account data with cookies and tokens
    const cookiesKey = `account:${email}:cookies`;
    await this.redis.setex(
      cookiesKey,
      180 * 24 * 60 * 60, // 180 days
      JSON.stringify(accountData)
    );
    console.log(`✅ Saved to: ${cookiesKey}`);

    // Save expiry separately for easy checking
    const expiresAtKey = `account:${email}:expires_at`;
    await this.redis.setex(
      expiresAtKey,
      180 * 24 * 60 * 60,
      accountData.expiresAt
    );
    console.log(`✅ Saved expiry to: ${expiresAtKey}`);

    // Save cookies in Puppeteer-friendly format for token refresh testing
    // This format can be directly loaded with page.setCookie()
    const refreshCookiesKey = `account:${email}:refresh_cookies`;
    const refreshableCookies = accountData.cookies.map(cookie => ({
      name: cookie.name,
      value: cookie.value,
      domain: cookie.domain,
      path: cookie.path,
      expires: cookie.expires,
      httpOnly: cookie.httpOnly,
      secure: cookie.secure,
      sameSite: cookie.sameSite
    }));
    await this.redis.setex(
      refreshCookiesKey,
      180 * 24 * 60 * 60,
      JSON.stringify(refreshableCookies)
    );
    console.log(`✅ Saved refresh-friendly cookies to: ${refreshCookiesKey}`);

    // Save key cookies separately for quick access
    const accessTokenCookie = accountData.cookies.find(c => c.name === 'accessToken');
    const loginSessionCookie = accountData.cookies.find(c => c.name === 'login-session');

    if (accessTokenCookie) {
      const accessTokenCookieKey = `account:${email}:cookie:accessToken`;
      await this.redis.setex(
        accessTokenCookieKey,
        180 * 24 * 60 * 60,
        JSON.stringify(accessTokenCookie)
      );
      console.log(`✅ Saved accessToken cookie to: ${accessTokenCookieKey}`);
    }

    if (loginSessionCookie) {
      const loginSessionKey = `account:${email}:cookie:login_session`;
      await this.redis.setex(
        loginSessionKey,
        180 * 24 * 60 * 60,
        JSON.stringify(loginSessionCookie)
      );
      console.log(`✅ Saved login-session cookie to: ${loginSessionKey}`);
    }

    // Save Shape Security headers separately for Go to access
    // These headers are valid for 4 hours (same as access token)
    if (accountData.shapeHeaders && Object.keys(accountData.shapeHeaders).length > 0) {
      const shapeHeadersKey = `account:${email}:shape_headers`;
      await this.redis.setex(
        shapeHeadersKey,
        4 * 60 * 60, // 4 hours (same as access token)
        JSON.stringify(accountData.shapeHeaders)
      );
      console.log(`✅ Saved Shape headers to: ${shapeHeadersKey}`);
      console.log(`   Headers: ${Object.keys(accountData.shapeHeaders).join(', ')}`);
    } else {
      console.log(`⚠️  No Shape headers to save (none captured during login)`);
    }

    // Save device fingerprint separately for token refresh
    // This fingerprint is crucial for /client_tokens endpoint to maintain sut:"R" status
    if (accountData.deviceFingerprint) {
      const deviceFingerprintKey = `account:${email}:device_fingerprint`;
      await this.redis.setex(
        deviceFingerprintKey,
        180 * 24 * 60 * 60, // 180 days (long-lived like refresh token)
        JSON.stringify(accountData.deviceFingerprint)
      );
      console.log(`✅ Saved device fingerprint to: ${deviceFingerprintKey}`);
      console.log(`   Fields: ${Object.keys(accountData.deviceFingerprint).length}`);
      console.log(`   Canvas: ${accountData.deviceFingerprint.canvas}`);
      console.log(`   Visitor ID: ${accountData.deviceFingerprint.visitor_id}`);
      console.log(`   ⚠️  CRITICAL: This fingerprint MUST be sent with every /client_tokens refresh`);
      console.log(`   ⚠️  to maintain sut:"R" (Registered) status for checkout`);
    } else {
      console.log(`⚠️  No device fingerprint to save (capture may have failed)`);
      console.log(`⚠️  Token refresh may not work correctly without device fingerprint`);
    }
  }
}

module.exports = ManualLoginCapture;
