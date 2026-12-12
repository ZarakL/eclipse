#!/usr/bin/env node

/**
 * Token Refresh with Cookies (File Storage Version)
 *
 * Modified from refresh_token_with_cookies_http.js to use file-based storage
 * instead of Redis. Compatible with Eclipse GUI's file-based account system.
 *
 * Attempts to refresh access_token using existing session cookies
 * without requiring password re-entry.
 *
 * This version uses pure HTTP (axios) and reads/writes from account JSON files.
 *
 * Usage: refresh_token_with_cookies_file.exe <email>
 *
 * Exit codes:
 *   0 - Success (new token obtained)
 *   1 - Failure (refresh not possible, manual login required)
 *
 * Output format (stdout):
 *   JSON object with new token data
 */

const fetch = require('node-fetch');
const fs = require('fs').promises;
const path = require('path');
const crypto = require('crypto');

class TokenRefresher {
  constructor() {
    // No Redis client needed
  }

  /**
   * Generates a complete device fingerprint on-the-fly (48+ fields)
   * This matches the structure captured by browser-based fingerprinting
   */
  generateDeviceFingerprint(email) {
    // Generate a consistent hash from email for reproducibility
    const hash = crypto.createHash('md5').update(email).digest('hex');

    // Generate consistent visitor_id and tealeaf_id from email
    const visitorHash = crypto.createHash('sha256').update(email + 'visitor').digest('hex');
    const tealeafHash = crypto.createHash('sha256').update(email + 'tealeaf').digest('hex');
    const visitorId = '019' + visitorHash.substring(0, 24).toUpperCase();
    const tealeafId = tealeafHash.substring(0, 26);

    // Complete device fingerprint with all 48+ fields that Target expects
    return {
      user_agent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      language: 'en-US',
      canvas: 'data:image/png;base64,' + Buffer.from(hash).toString('base64'),
      color_depth: '24',
      device_memory: '8',
      pixel_ratio: '1',
      hardware_concurrency: '8',
      resolution: JSON.stringify([1920, 1080]),
      available_resolution: JSON.stringify([1920, 1040]),
      timezone_offset: '360',
      session_storage: '1',
      local_storage: '1',
      indexed_db: '1',
      add_behavior: 'unknown',
      open_database: 'unknown',
      cpu_class: 'unknown',
      navigator_platform: 'Win32',
      do_not_track: 'unknown',
      regular_plugins: JSON.stringify([]),
      adblock: 'false',
      has_lied_languages: 'false',
      has_lied_resolution: 'false',
      has_lied_os: 'false',
      has_lied_browser: 'false',
      touch_support: JSON.stringify([0, false, false]),
      js_fonts: JSON.stringify(['Arial', 'Courier', 'Georgia', 'Times', 'Times New Roman', 'Verdana', 'Wingdings', 'Wingdings 2', 'Wingdings 3']),
      navigator_vendor: 'Google Inc.',
      navigator_webdriver: 'false',
      navigator_app_name: 'Netscape',
      navigator_app_code_name: 'Mozilla',
      navigator_app_version: '5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
      navigator_languages: JSON.stringify(['en-US', 'en']),
      navigator_cookies_enabled: 'true',
      navigator_java_enabled: 'false',
      visitor_id: visitorId,
      tealeaf_id: tealeafId,
      webgl: 'unknown',
      webgl_vendor: 'unknown',
      browser_name: 'Chrome',
      browser_version: '120.0.0.0',
      cpu_architecture: 'amd64',
      device_vendor: 'Unknown',
      device_model: 'Unknown',
      device_type: 'desktop',
      engine_name: 'Blink',
      engine_version: '120.0.0.0',
      os_name: 'Windows',
      os_version: '10'
    };
  }

  /**
   * Finds account file by email
   */
  async findAccountFile(email) {
    // Try multiple possible locations for account files
    const possiblePaths = [
      path.join(process.cwd(), 'data', 'accounts'),
      path.join(process.cwd(), 'shared', 'data', 'accounts'),
      path.join(process.cwd(), '..', 'shared', 'data', 'accounts'),
      path.join(process.cwd(), '..', '..', 'shared', 'data', 'accounts')
    ];

    for (const accountsDir of possiblePaths) {
      try {
        const files = await fs.readdir(accountsDir);

        for (const file of files) {
          if (file.endsWith('.json')) {
            const fullPath = path.join(accountsDir, file);
            const content = await fs.readFile(fullPath, 'utf8');
            const account = JSON.parse(content);

            if (account.email === email) {
              return { path: fullPath, account: account };
            }
          }
        }
      } catch (err) {
        // Directory doesn't exist or is inaccessible, try next path
        continue;
      }
    }

    return null;
  }

  /**
   * Converts account cookies to cookie array format
   * Uses all_cookies (42+ cookies from browser) if available, falls back to auth_cookies only
   */
  authCookiesToArray(accountObj) {
    // If all_cookies exists, use it (includes login-session, PerimeterX cookies, etc.)
    // HAR analysis shows browser sends ALL cookies, not just auth cookies
    if (accountObj.all_cookies && accountObj.all_cookies.length > 0) {
      const allCookies = accountObj.all_cookies
        .filter(c => c.domain && c.domain.includes('target.com'))
        .map(c => ({ name: c.name, value: c.value }));

      console.error(JSON.stringify({
        stage: 'COOKIE_SOURCE',
        cookieSource: 'all_cookies',
        totalCookies: allCookies.length,
        message: 'Using all_cookies from manual login capture (browser-complete set)'
      }));

      return allCookies;
    }

    // Fallback to auth_cookies only (minimal set - may cause issues)
    console.error(JSON.stringify({
      stage: 'COOKIE_SOURCE',
      cookieSource: 'auth_cookies_only',
      message: 'WARNING: Using auth_cookies only (minimal set). Consider re-capturing login to get all_cookies.'
    }));

    const authCookies = accountObj.auth_cookies;
    const cookies = [];

    if (authCookies.accessToken) {
      cookies.push({ name: 'accessToken', value: authCookies.accessToken });
    }
    if (authCookies.refreshToken) {
      cookies.push({ name: 'refreshToken', value: authCookies.refreshToken });
    }
    if (authCookies.idToken) {
      cookies.push({ name: 'idToken', value: authCookies.idToken });
    }
    if (authCookies.visitorId) {
      cookies.push({ name: 'visitorId', value: authCookies.visitorId });
    }
    if (authCookies.accessTokenId) {
      cookies.push({ name: 'accessTokenId', value: authCookies.accessTokenId });
    }

    return cookies;
  }

  async refreshToken(email) {
    try {
      // 1. Find and load account file
      const accountData = await this.findAccountFile(email);

      if (!accountData) {
        console.error(JSON.stringify({
          success: false,
          error: 'No account file found for this email',
          email: email,
          message: 'Make sure the account exists in data/accounts/ or shared/data/accounts/'
        }));
        return false;
      }

      const { path: accountFilePath, account: accountObj } = accountData;

      console.error(JSON.stringify({
        stage: 'ACCOUNT_LOADED',
        email: email,
        accountFile: accountFilePath,
        hasAuthCookies: !!accountObj.auth_cookies
      }));

      // 2. Generate device fingerprint on-the-fly
      const deviceFingerprint = this.generateDeviceFingerprint(email);

      console.error(JSON.stringify({
        stage: 'INPUT_DEVICE_FINGERPRINT',
        email: email,
        message: 'Generated device fingerprint from email hash',
        hasCanvas: !!deviceFingerprint.canvas
      }));

      // 3. Load cookies from account file
      if (!accountObj.auth_cookies || !accountObj.auth_cookies.refreshToken) {
        console.error(JSON.stringify({
          success: false,
          error: 'No refresh token found in account file',
          email: email
        }));
        return false;
      }

      const authCookies = accountObj.auth_cookies;
      const cookies = this.authCookiesToArray(accountObj);

      // Find critical cookies for debugging
      const refreshTokenCookie = cookies.find(c => c.name === 'refreshToken');
      const idTokenCookie = cookies.find(c => c.name === 'idToken');

      console.error(JSON.stringify({
        stage: 'INPUT_COOKIES',
        email: email,
        totalCookies: cookies.length,
        hasRefreshToken: !!refreshTokenCookie,
        hasIdToken: !!idTokenCookie,
        refreshTokenPreview: refreshTokenCookie ? (refreshTokenCookie.value.substring(0, 30) + '...') : 'N/A'
      }));

      // 4. Convert cookies to Cookie header
      const cookieHeader = cookies
        .map(c => `${c.name}=${c.value}`)
        .join('; ');

      // 5. Make direct HTTP POST request
      console.error(JSON.stringify({
        stage: 'HTTP_REQUEST',
        email: email,
        endpoint: 'https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens',
        method: 'POST',
        message: 'Making pure HTTP request with node-fetch (axios-compatible headers)'
      }));

      // Prepare request body - calculate Content-Length from buffer for accurate byte count
      const bodyString = JSON.stringify({
        grant_type: 'refresh_token',
        client_credential: {
          client_id: 'ecom-web-1.0.0'
        },
        device_info: deviceFingerprint
      });
      const bodyBuffer = Buffer.from(bodyString, 'utf-8');

      const response = await fetch(
        'https://gsp.target.com/gsp/oauth_tokens/v2/client_tokens',
        {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json; charset=utf-8',
            'Content-Length': String(bodyBuffer.length),
            'Accept': 'application/json',
            'Cookie': cookieHeader,
            'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
            'Connection': 'keep-alive',
            'Origin': 'https://www.target.com',
            'Referer': 'https://www.target.com/',
            'Accept-Language': 'en-US,en;q=0.9',
            'Accept-Encoding': 'gzip, compress, deflate, br',
            'Sec-Fetch-Dest': 'empty',
            'Sec-Fetch-Mode': 'cors',
            'Sec-Fetch-Site': 'same-site'
          },
          body: bodyBuffer
        }
      );

      // Parse JSON response
      const responseData = await response.json();

      console.error(JSON.stringify({
        stage: 'HTTP_RESPONSE',
        email: email,
        statusCode: response.status,
        hasData: !!responseData,
        hasAccessToken: !!(responseData && responseData.access_token)
      }));

      // 6. Handle response
      if (response.status !== 201 && response.status !== 200) {
        console.error(JSON.stringify({
          success: false,
          error: `/client_tokens returned HTTP ${response.status}`,
          details: responseData,
          message: 'Expected status 201 or 200 for successful token refresh'
        }));
        return false;
      }

      if (!responseData || !responseData.access_token) {
        console.error(JSON.stringify({
          success: false,
          error: 'No access_token in response',
          response: responseData
        }));
        return false;
      }

      // 7. Extract updated cookies from Set-Cookie headers (token rotation)
      const setCookieHeaders = response.headers.raw()['set-cookie'] || [];
      const updatedCookies = this.parseSetCookieHeaders(setCookieHeaders, cookies);

      // Find updated tokens
      const newRefreshTokenCookie = updatedCookies.find(c => c.name === 'refreshToken');
      const newIdTokenCookie = updatedCookies.find(c => c.name === 'idToken');

      console.error(JSON.stringify({
        stage: 'COOKIE_ROTATION',
        email: email,
        setCookieHeadersCount: setCookieHeaders.length,
        refreshTokenChanged: newRefreshTokenCookie && (!refreshTokenCookie || newRefreshTokenCookie.value !== refreshTokenCookie.value),
        idTokenChanged: newIdTokenCookie && (!idTokenCookie || newIdTokenCookie.value !== idTokenCookie.value),
        message: setCookieHeaders.length > 0 ? 'Token rotation detected' : 'No new cookies in Set-Cookie headers'
      }));

      // 8. Extract visitor ID from JWT
      const visitorId = this.extractVisitorIdFromJWT(responseData.access_token);

      // 9. Decode and log sut field for checkout status verification
      try {
        const jwtParts = responseData.access_token.split('.');
        if (jwtParts.length === 3) {
          const payload = JSON.parse(Buffer.from(jwtParts[1], 'base64').toString());
          console.error(JSON.stringify({
            stage: 'TOKEN_REFRESH_SUT_CHECK_FILE',
            email: email,
            endpoint: '/client_tokens (file-based storage)',
            sut: payload.sut,
            sutStatus: payload.sut === 'R' ? 'Registered (Checkout enabled)' : 'Guest (Checkout disabled)',
            scope: payload.scope,
            accessTokenId: payload.jti,
            message: payload.sut === 'R' ? '✅ SUCCESS: sut="R" maintained' : '❌ CRITICAL: Returned sut="G" - device_info may be incorrect'
          }));
        }
      } catch (err) {
        console.error(JSON.stringify({
          stage: 'TOKEN_REFRESH_SUT_CHECK',
          email: email,
          error: 'Failed to decode JWT for sut verification',
          details: err.message
        }));
      }

      // 10. Calculate expiry
      const expiresIn = 14400; // 4 hours
      const expiresAt = new Date(Date.now() + (expiresIn * 1000)).toISOString();

      // 11. Update account file with new tokens
      accountObj.auth_cookies = {
        accessToken: responseData.access_token,
        accessTokenId: responseData.access_token_id || accountObj.auth_cookies.accessTokenId || 'N/A',
        transactionId: responseData.transaction_id || accountObj.auth_cookies.transactionId || 'N/A',
        visitorId: visitorId,
        refreshToken: newRefreshTokenCookie ? newRefreshTokenCookie.value : accountObj.auth_cookies.refreshToken,
        idToken: newIdTokenCookie ? newIdTokenCookie.value : accountObj.auth_cookies.idToken,
        expiresIn: expiresIn,
        expiresAt: expiresAt
      };

      accountObj.updated_at = new Date().toISOString();

      // Write updated account back to file
      await fs.writeFile(accountFilePath, JSON.stringify(accountObj, null, 2), 'utf8');

      console.error(JSON.stringify({
        stage: 'FILE_UPDATE',
        email: email,
        accountFile: accountFilePath,
        message: 'Updated account file with new auth_cookies'
      }));

      // 12. Output success with new token data
      const tokenData = {
        success: true,
        accessToken: responseData.access_token,
        accessTokenId: responseData.access_token_id || 'N/A',
        transactionId: responseData.transaction_id || 'N/A',
        visitorId: visitorId,
        refreshToken: newRefreshTokenCookie ? newRefreshTokenCookie.value : (refreshTokenCookie ? refreshTokenCookie.value : ''),
        idToken: newIdTokenCookie ? newIdTokenCookie.value : (idTokenCookie ? idTokenCookie.value : ''),
        expiresIn: expiresIn,
        expiresAt: expiresAt,
        refreshedAt: new Date().toISOString()
      };

      console.log(JSON.stringify(tokenData));
      return true;

    } catch (error) {
      // Handle fetch errors
      if (error.type === 'request-timeout') {
        console.error(JSON.stringify({
          success: false,
          error: 'Request timeout',
          message: 'Target API request timed out',
          details: error.message
        }));
      } else if (error.type === 'system' || error.code === 'ECONNREFUSED' || error.code === 'ENOTFOUND') {
        console.error(JSON.stringify({
          success: false,
          error: 'Network error',
          message: 'Could not connect to Target API',
          details: error.message,
          code: error.code
        }));
      } else {
        console.error(JSON.stringify({
          success: false,
          error: error.message,
          stack: error.stack
        }));
      }
      return false;
    }
  }

  parseSetCookieHeaders(setCookieHeaders, existingCookies) {
    // Parse Set-Cookie headers and merge with existing cookies
    const updatedCookieMap = new Map();

    // Add existing cookies
    existingCookies.forEach(c => updatedCookieMap.set(c.name, c));

    // Update with new cookies from Set-Cookie headers
    setCookieHeaders.forEach(header => {
      const parts = header.split(';')[0].split('=');
      const name = parts[0].trim();
      const value = parts.slice(1).join('=').trim();

      if (updatedCookieMap.has(name)) {
        // Update existing cookie value
        updatedCookieMap.get(name).value = value;
      } else {
        // Add new cookie
        updatedCookieMap.set(name, {
          name: name,
          value: value,
          domain: '.target.com',
          path: '/',
          secure: true,
          httpOnly: true
        });
      }
    });

    return Array.from(updatedCookieMap.values());
  }

  extractVisitorIdFromJWT(accessToken) {
    try {
      const parts = accessToken.split('.');
      if (parts.length !== 3) {
        return 'unknown';
      }
      const payload = JSON.parse(Buffer.from(parts[1], 'base64').toString());
      return payload.tv1 || payload.sub || 'unknown';
    } catch (err) {
      return 'unknown';
    }
  }
}

// Main execution
(async () => {
  if (process.argv.length < 3) {
    console.error(JSON.stringify({
      success: false,
      error: 'Email argument required',
      usage: 'refresh_token_with_cookies_file.exe <email>'
    }));
    process.exit(1);
  }

  const email = process.argv[2];

  try {
    console.error(JSON.stringify({
      stage: 'START',
      email: email,
      version: 'File-based storage (no Redis)',
      message: 'Starting token refresh with file-based account storage'
    }));

    const refresher = new TokenRefresher();
    const success = await refresher.refreshToken(email);

    if (success) {
      console.error(JSON.stringify({
        stage: 'COMPLETE',
        email: email,
        message: '✅ Token refresh completed successfully via file storage'
      }));
    }

    process.exit(success ? 0 : 1);
  } catch (error) {
    console.error(JSON.stringify({
      success: false,
      error: error.message,
      stack: error.stack
    }));
    process.exit(1);
  }
})();
