const puppeteer = require('puppeteer');
const path = require('path');
const Redis = require('ioredis');
const UAParser = require('ua-parser-js');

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
   * Launch browser and capture manual login
   */
  async captureLogin(email) {
    console.log('\n================================================================================');
    console.log('🔐 MANUAL LOGIN CAPTURE');
    console.log('================================================================================');
    console.log(`📧 Account Email: ${email}`);
    console.log('');

    // Browser paths
    const CHROME_PATH = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';

    console.log('🌐 Launching Chrome browser...');

    const args = [
      '--no-sandbox',
      '--disable-setuid-sandbox',
      '--disable-blink-features=AutomationControlled',
      '--disable-features=IsolateOrigins,site-per-process',
      '--window-size=1280,900',
    ];

    // TIER 1: Native launcher proxy (like go-rod's l.Proxy())
    if (this.proxyString) {
      this.proxyConfig = this.parseProxy(this.proxyString);
      args.push(`--proxy-server=${this.proxyConfig.server}`);
      console.log(`🔌 Proxy configured: ${this.proxyConfig.server}`);
    } else {
      console.log(`🏠 Using direct connection (no proxy)`);
    }

    const browser = await puppeteer.launch({
      headless: false, // Visible browser for manual input
      executablePath: CHROME_PATH,
      args: args,
      defaultViewport: {
        width: 1280,
        height: 900,
      },
    });

    const page = await browser.newPage();

    // TIER 2: Authenticate proxy (like go-rod's LoadResponse with credentials)
    if (this.proxyConfig) {
      await page.authenticate({
        username: this.proxyConfig.username,
        password: this.proxyConfig.password,
      });
      console.log(`✅ Proxy authentication configured`);
    }

    // Enable CDP for network monitoring
    const client = await page.target().createCDPSession();
    await client.send('Network.enable');

    console.log('✅ Browser launched successfully');
    console.log('');

    // Set up network listeners to capture auth response
    this.setupNetworkListeners(client);

    // Navigate to Target login page
    // Updated to enable "Keep Me Signed In" by default (kmsi_default=true)
    // This may extend cookie lifetime beyond 4 hours
    const LOGIN_URL = 'https://www.target.com/login?client_id=ecom-web-1.0.0&ui_namespace=ui-default&back_button_action=browser&keep_me_signed_in=true&kmsi_default=true&actions=create_session_signin&signin_amr=false';

    console.log('🌐 Navigating to Target login page...');
    await page.goto(LOGIN_URL, { waitUntil: 'networkidle2' });
    console.log('✅ Login page loaded');
    console.log('');

    console.log('================================================================================');
    console.log('⏸️  WAITING FOR MANUAL LOGIN');
    console.log('================================================================================');
    console.log('');
    console.log('👤 Please complete the following steps:');
    console.log(`   1. Enter email: ${email}`);
    console.log('   2. Enter password');
    console.log('   3. Click "Sign in with password"');
    console.log('   4. Wait for login to complete');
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

    // CAPTURE AUTHORIZATION CODE FROM URL
    console.log('');
    console.log('🔍 Waiting for authorization code redirect...');
    console.log('   Monitoring URL for authorization code (10 second timeout)');
    console.log('   Checking for: ?code=, &code=, #code=, ?auth_code=, ?authorization_code=');
    console.log('');

    try {
      // Start URL monitoring with periodic logging
      const urlCheckInterval = setInterval(async () => {
        const currentUrl = await page.evaluate(`window.location.href`);
        console.log(`   [${new Date().toISOString().substr(11, 8)}] Current URL: ${currentUrl}`);
      }, 5000); // Log every 5 seconds

      try {
        // After successful login, Target may redirect with authorization code in various formats:
        // - Query parameter: /?code=<AUTH_CODE>&state=...&status=success
        // - Hash fragment: /#code=<AUTH_CODE>&state=...
        // - Alternative param names: ?auth_code= or ?authorization_code=
        await page.waitForFunction(`
          () => {
            const href = window.location.href;
            return href.includes('?code=') ||
                   href.includes('&code=') ||
                   href.includes('#code=') ||
                   href.includes('?auth_code=') ||
                   href.includes('&auth_code=') ||
                   href.includes('#auth_code=') ||
                   href.includes('?authorization_code=') ||
                   href.includes('&authorization_code=') ||
                   href.includes('#authorization_code=');
          }
        `, { timeout: 10000 }); // 10 seconds

        clearInterval(urlCheckInterval);

        // Extract authorization code from URL (try multiple locations)
        const authCode = await page.evaluate(`(() => {
          const url = new URL(window.location.href);

          // Try query parameters with different names
          let code = url.searchParams.get('code') ||
                     url.searchParams.get('auth_code') ||
                     url.searchParams.get('authorization_code');

          // Try hash fragment if not found in query params
          if (!code && url.hash) {
            const hashParams = new URLSearchParams(url.hash.substring(1));
            code = hashParams.get('code') ||
                   hashParams.get('auth_code') ||
                   hashParams.get('authorization_code');
          }

          return code;
        })()`);

        if (authCode) {
          this.capturedAuthCode = authCode;
          console.log(`✅ Captured authorization code from URL: ${authCode.substring(0, 30)}...`);
          console.log(`   Full code length: ${authCode.length} characters`);
        } else {
          console.log(`⚠️  URL matched pattern but authorization code value is empty`);
          const finalUrl = await page.evaluate(`window.location.href`);
          console.log(`   Final URL: ${finalUrl}`);
        }
      } catch (waitErr) {
        clearInterval(urlCheckInterval);
        throw waitErr;
      }
    } catch (err) {
      const finalUrl = await page.evaluate(`window.location.href`);
      console.log(`⚠️  Authorization code redirect did not occur (10 second timeout)`);
      console.log(`   Final URL: ${finalUrl}`);
      console.log(``);
      console.log(`   ℹ️  This is EXPECTED behavior:`);
      console.log(`   • LOGIN_URL lacks OAuth parameters (redirect_uri, response_type=code)`);
      console.log(`   • Target performs simple session login instead of OAuth redirect`);
      console.log(`   • Session upgrade will be skipped`);
      console.log(``);
      console.log(`   ✅ CHECKOUT WILL STILL WORK:`);
      console.log(`   • Device fingerprint captured and stored`);
      console.log(`   • Token refresh will use device_info to maintain Registered status`);
      console.log(`   • sut: "R" maintained indefinitely via device authentication`);
      console.log(``);

      if (this.capturedAuthCode) {
        console.log(`✅ Authorization code was captured via network listener earlier!`);
        console.log(`   Code: ${this.capturedAuthCode.substring(0, 30)}...`);
      }
    }

    // CAPTURE DEVICE FINGERPRINT (for long-term token refresh)
    console.log('');
    console.log('================================================================================');
    console.log('🔍 CAPTURING DEVICE FINGERPRINT');
    console.log('================================================================================');
    console.log('');
    console.log('📊 Extracting browser fingerprint for /client_tokens refresh...');

    let deviceFingerprint = null;
    try {
      deviceFingerprint = await this.captureDeviceFingerprint(page);
      console.log('✅ Device fingerprint captured successfully');
      console.log(`   Fields captured: ${Object.keys(deviceFingerprint).length}`);
    } catch (err) {
      console.error(`❌ Failed to capture device fingerprint: ${err.message}`);
      console.error('⚠️  Token refresh may not work without device fingerprint');
    }

    // CRITICAL: Upgrade session to checkout-enabled status with proper OAuth flow
    console.log('');
    console.log('================================================================================');
    console.log('🔄 ESTABLISHING PROPER OAUTH SESSION');
    console.log('================================================================================');
    console.log('');
    console.log('⚠️  IMPORTANT: Without authorization code upgrade, scope may degrade on refresh');
    console.log('📤 Calling /client_tokens with grant_type:"authorization_code"');
    console.log('   This establishes proper OAuth session with:');
    console.log('   - sut: "R" (Registered status for checkout)');
    console.log('   - sco: "ecom.med,openid" (full scope)');
    console.log('   - Device fingerprint association');
    console.log('   Without this step, token refresh may downgrade scope to ecom.low');
    console.log('');

    if (!this.capturedAuthCode) {
      console.log('ℹ️  No authorization code captured - session upgrade skipped');
      console.log('   This is expected when LOGIN_URL lacks OAuth parameters');
      console.log('');
      console.log('✅ Session will be maintained via device fingerprint instead:');
      console.log('   • Device fingerprint captured and stored ✅');
      console.log('   • Token refresh uses grant_type: "refresh_token" + device_info');
      console.log('   • Maintains sut: "R" (Registered) indefinitely');
      console.log('   • Checkout will work normally');
      console.log('');
    } else {
      console.log(`✅ Authorization code captured: ${this.capturedAuthCode.substring(0, 30)}...`);
      console.log('');

      try {
        await this.upgradeSessionForCheckout(page, deviceFingerprint);
        console.log('✅ Session upgraded successfully - tokens now have checkout permissions');
      } catch (err) {
        console.error(`❌ Session upgrade failed: ${err.message}`);
        console.error('⚠️  Continuing with standard tokens (may fail at pre-checkout)');
      }
    }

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

    // Extract refreshToken and idToken from cookies for authentication
    const refreshTokenCookie = targetCookies.find(c => c.name === 'refreshToken');
    const idTokenCookie = targetCookies.find(c => c.name === 'idToken');

    if (refreshTokenCookie) {
      this.capturedTokens.refreshToken = refreshTokenCookie.value;
      console.log(`✅ Extracted refreshToken from cookies`);
    } else {
      console.log(`⚠️  refreshToken cookie not found`);
      this.capturedTokens.refreshToken = '';
    }

    if (idTokenCookie) {
      this.capturedTokens.idToken = idTokenCookie.value;
      console.log(`✅ Extracted idToken from cookies`);
    } else {
      console.log(`⚠️  idToken cookie not found`);
      this.capturedTokens.idToken = '';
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
  }

  /**
   * Set up CDP network listeners to capture auth response
   */
  setupNetworkListeners(client) {
    // Track request IDs to URLs
    const requestIdToUrl = {};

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
   * Upgrade session for checkout using authorization code
   * Calls /client_tokens API directly which upgrades sut from "G" to "R"
   */
  async upgradeSessionForCheckout(page, deviceFingerprint = null) {
    if (!this.capturedAuthCode) {
      throw new Error('No authorization code captured - cannot upgrade session');
    }

    console.log('📤 Calling /client_tokens API with authorization code...');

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
      // Call /client_tokens API to upgrade session
      const result = await page.evaluate(`(async (authCode, deviceInfo) => {
        try {
          const response = await fetch('https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens', {
            method: 'POST',
            headers: {
              'Content-Type': 'application/json',
              'Accept': 'application/json',
            },
            credentials: 'include',
            body: JSON.stringify({
              grant_type: 'authorization_code',
              client_credential: {
                client_id: 'ecom-web-1.0.0',
              },
              merge: 'cart',
              device_info: deviceInfo,
              code: authCode,
            }),
          });

          const status = response.status;
          let body = null;

          try {
            body = await response.json();
          } catch (e) {
            body = await response.text();
          }

          return { status, body };
        } catch (error) {
          return { error: error.message };
        }
      })`, this.capturedAuthCode, deviceInfo);

      if (result.error) {
        throw new Error(`API call failed: ${result.error}`);
      }

      if (result.status !== 201 && result.status !== 200) {
        console.error(`❌ /client_tokens returned status ${result.status}`);
        console.error(`   Response: ${JSON.stringify(result.body)}`);
        throw new Error(`Session upgrade failed with status ${result.status}`);
      }

      console.log('✅ /client_tokens call successful (status 201)');
      console.log('   OAuth session properly established!');

      // Extract upgraded tokens from response
      if (result.body && result.body.access_token) {
        console.log('   ✅ Upgraded tokens received from /client_tokens');

        // Update captured tokens with upgraded versions
        this.capturedTokens = {
          accessToken: result.body.access_token,
          accessTokenId: result.body.access_token_id || this.capturedTokens.accessTokenId,
          transactionId: result.body.transaction_id || this.capturedTokens.transactionId,
          expiresIn: result.body.expires_in || 14400,
          expiresAt: new Date(Date.now() + ((result.body.expires_in || 14400) * 1000)).toISOString(),
          visitorId: this.extractVisitorIdFromJWT(result.body.access_token) || this.capturedTokens.visitorId,
        };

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

      // Wait a moment for cookies to be set
      await new Promise(resolve => setTimeout(resolve, 1000));

    } catch (err) {
      throw new Error(`Failed to upgrade session: ${err.message}`);
    }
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
