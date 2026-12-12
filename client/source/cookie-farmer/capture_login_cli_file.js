#!/usr/bin/env node

/**
 * CLI Wrapper for Manual Login Capture (File-Based Storage)
 *
 * Usage: node capture_login_cli_file.js <email> [--proxy <host:port:user:pass>] [--browser <path>]
 * Example: node capture_login_cli_file.js user@example.com
 * Example: node capture_login_cli_file.js user@example.com --proxy 107.155.219.63:60099:user:pass
 * Example: node capture_login_cli_file.js user@example.com --browser "C:\Program Files\BraveSoftware\Brave-Browser\Application\brave.exe"
 *
 * This script is called by the Go task manager to capture login cookies.
 * FILE-BASED VERSION: Uses account JSON files instead of Redis.
 */

// TESTING: Using OAuth version
const ManualLoginCapture = require('./src/login/manualLoginCaptureOAuth');
// Original: const ManualLoginCapture = require('./src/login/manualLoginCapture');
const fs = require('fs').promises;
const path = require('path');

// Check command line arguments
if (process.argv.length < 3) {
  console.error('❌ Error: Email argument required');
  console.error('Usage: node capture_login_cli_file.js <email> [--proxy <host:port:user:pass>]');
  process.exit(1);
}

const email = process.argv[2];

// Parse optional arguments (--proxy, --browser)
let proxyArg = null;
let browserArg = null;
for (let i = 3; i < process.argv.length; i++) {
  if (process.argv[i] === '--proxy' && process.argv[i + 1]) {
    proxyArg = process.argv[++i];
  } else if (process.argv[i] === '--browser' && process.argv[i + 1]) {
    browserArg = process.argv[++i];
  }
}

// Validate email format
if (!email.includes('@')) {
  console.error('❌ Error: Invalid email format');
  process.exit(1);
}

/**
 * Finds account file by email
 */
async function findAccountFile(email) {
  // PRIMARY location (expected)
  const primaryPath = path.join(process.cwd(), 'data', 'accounts');

  // FALLBACK locations (should warn if used)
  const possiblePaths = [
    primaryPath,
    path.join(process.cwd(), 'shared', 'data', 'accounts'),
    path.join(process.cwd(), '..', 'shared', 'data', 'accounts'),
    path.join(process.cwd(), '..', '..', 'shared', 'data', 'accounts')
  ];

  let pathIndex = 0;
  for (const accountsDir of possiblePaths) {
    try {
      const files = await fs.readdir(accountsDir);

      for (const file of files) {
        if (file.endsWith('.json')) {
          const fullPath = path.join(accountsDir, file);
          const content = await fs.readFile(fullPath, 'utf8');
          const account = JSON.parse(content);

          if (account.email === email) {
            // Log which path was used
            if (pathIndex === 0) {
              console.error(`✅ Found account in PRIMARY location: ${fullPath}`);
            } else {
              console.error(`⚠️⚠️⚠️  WARNING: Found account in FALLBACK location: ${fullPath}`);
              console.error(`⚠️⚠️⚠️  This may indicate a directory configuration issue!`);
              console.error(`⚠️⚠️⚠️  Expected location: ${primaryPath}`);
            }
            return { path: fullPath, account: account };
          }
        }
      }
    } catch (err) {
      // Directory doesn't exist or is inaccessible
      if (pathIndex === 0) {
        console.error(`⚠️  PRIMARY account directory not found or inaccessible: ${accountsDir}`);
        console.error(`⚠️  Error: ${err.message}`);
      }
      pathIndex++;
      continue;
    }
    pathIndex++;
  }

  return null;
}

/**
 * Save captured login data to account file
 * Preserves Eclipse account JSON format
 */
async function saveToAccountFile(email, accountData) {
  console.log('');
  console.log('================================================================================');
  console.log('💾 SAVING TO ACCOUNT FILE');
  console.log('================================================================================');
  console.log('');

  // Find existing account file
  const accountFileData = await findAccountFile(email);

  if (!accountFileData) {
    console.error('❌ Error: No account file found for this email');
    console.error('   Make sure the account exists in data/accounts/ or shared/data/accounts/');
    throw new Error('Account file not found');
  }

  const { path: accountFilePath, account: existingAccount } = accountFileData;

  console.log(`📁 Found account file: ${accountFilePath}`);
  console.log('');

  // Build auth_cookies in Eclipse format
  const authCookies = {
    accessToken: accountData.tokens.accessToken,
    accessTokenId: accountData.tokens.accessTokenId || 'N/A',
    transactionId: accountData.tokens.transactionId || 'N/A',
    visitorId: accountData.tokens.visitorId,
    refreshToken: accountData.tokens.refreshToken || '',
    idToken: accountData.tokens.idToken || '',
    expiresIn: accountData.tokens.expiresIn || 14400,
    expiresAt: accountData.tokens.expiresAt
  };

  // Build shape_headers in Eclipse format (convert header names to uppercase format)
  const shapeHeaders = {};
  if (accountData.shapeHeaders && Object.keys(accountData.shapeHeaders).length > 0) {
    Object.keys(accountData.shapeHeaders).forEach(key => {
      // Convert to uppercase format expected by Eclipse
      const normalizedKey = key.split('-').map((part, i) =>
        i === 0 ? part.toUpperCase() : part.charAt(0).toUpperCase() + part.slice(1).toLowerCase()
      ).join('-');
      shapeHeaders[normalizedKey] = accountData.shapeHeaders[key];
    });
  }

  // Calculate shape_expires_at (4 hours from now)
  const shapeExpiresAt = new Date(Date.now() + (4 * 60 * 60 * 1000)).toISOString();

  // Update account with new data (preserve critical fields)
  const updatedAccount = {
    ...existingAccount, // Preserve all existing fields
    status: 'logged_in', // Update status
    updated_at: new Date().toISOString(), // Update timestamp
    auth_cookies: authCookies, // Replace auth_cookies
    all_cookies: accountData.cookies || [], // Store ALL browser cookies (42+) for token refresh
    shape_headers: shapeHeaders, // Replace shape_headers
    shape_headers_source: 'manual_login', // Update source
    shape_expires_at: shapeExpiresAt, // Update expiry
    last_login_at: new Date().toISOString() // Update last login
  };

  // Safety net: Sync refreshToken in all_cookies with auth_cookies
  // Should be no-ops now (browser tokens used directly, no exchange),
  // but kept as a safeguard in case values ever diverge.
  if (authCookies.refreshToken && updatedAccount.all_cookies) {
    const refreshIndex = updatedAccount.all_cookies.findIndex(c => c.name === 'refreshToken');
    if (refreshIndex !== -1) {
      const oldValue = updatedAccount.all_cookies[refreshIndex].value;
      updatedAccount.all_cookies[refreshIndex].value = authCookies.refreshToken;
      console.log(`🔄 Synced refreshToken in all_cookies:`);
      console.log(`   Old (all_cookies): ${oldValue.substring(0, 30)}...`);
      console.log(`   New (auth_cookies): ${authCookies.refreshToken.substring(0, 30)}...`);
    } else {
      // No refreshToken cookie exists, add it
      updatedAccount.all_cookies.push({
        name: 'refreshToken',
        value: authCookies.refreshToken,
        domain: '.target.com',
        path: '/',
        httpOnly: true,
        secure: true,
        sameSite: 'None'
      });
      console.log(`🔄 Added refreshToken cookie to all_cookies`);
    }
  }

  // Sync accessToken in all_cookies with auth_cookies (same logic as refreshToken above)
  if (authCookies.accessToken && updatedAccount.all_cookies) {
    const accessIndex = updatedAccount.all_cookies.findIndex(c => c.name === 'accessToken');
    if (accessIndex !== -1) {
      const oldValue = updatedAccount.all_cookies[accessIndex].value;
      updatedAccount.all_cookies[accessIndex].value = authCookies.accessToken;
      console.log(`🔄 Synced accessToken in all_cookies:`);
      console.log(`   Old (all_cookies): ${oldValue.substring(0, 30)}...`);
      console.log(`   New (auth_cookies): ${authCookies.accessToken.substring(0, 30)}...`);
    } else {
      updatedAccount.all_cookies.push({
        name: 'accessToken',
        value: authCookies.accessToken,
        domain: '.target.com',
        path: '/',
        httpOnly: false,
        secure: true,
        sameSite: 'None'
      });
      console.log(`🔄 Added accessToken cookie to all_cookies`);
    }
  }

  // Sync idToken in all_cookies with auth_cookies
  if (authCookies.idToken && updatedAccount.all_cookies) {
    const idIndex = updatedAccount.all_cookies.findIndex(c => c.name === 'idToken');
    if (idIndex !== -1) {
      const oldValue = updatedAccount.all_cookies[idIndex].value;
      updatedAccount.all_cookies[idIndex].value = authCookies.idToken;
      console.log(`🔄 Synced idToken in all_cookies:`);
      console.log(`   Old (all_cookies): ${oldValue.substring(0, 30)}...`);
      console.log(`   New (auth_cookies): ${authCookies.idToken.substring(0, 30)}...`);
    } else {
      updatedAccount.all_cookies.push({
        name: 'idToken',
        value: authCookies.idToken,
        domain: '.target.com',
        path: '/',
        httpOnly: false,
        secure: true,
        sameSite: 'None'
      });
      console.log(`🔄 Added idToken cookie to all_cookies`);
    }
  }

  // CRITICAL: Always save device fingerprint for token refresh
  // Token refresh REQUIRES the same fingerprint to maintain ecom.med scope
  if (accountData.deviceFingerprint) {
    updatedAccount.device_fingerprint = accountData.deviceFingerprint;
    console.log('📊 Device fingerprint saved (48+ fields for token refresh)');
    console.log(`   • Fields: ${Object.keys(accountData.deviceFingerprint).length}`);
    console.log(`   • Has visitor_id: ${!!accountData.deviceFingerprint.visitor_id}`);
    console.log(`   • Has canvas: ${!!accountData.deviceFingerprint.canvas}`);
  } else {
    console.warn('⚠️  WARNING: No device fingerprint captured - token refresh may fail!');
    console.warn('   Manual login must capture device fingerprint for token refresh to work');
  }

  // CRITICAL: Save ALL browser cookies for token refresh
  // HAR analysis shows browser sends 42+ cookies during refresh, not just 5 auth cookies
  // Missing cookies (especially login-session) may cause scope downgrade
  if (accountData.cookies && accountData.cookies.length > 0) {
    console.log('🍪 All browser cookies saved for token refresh');
    console.log(`   • Total cookies: ${accountData.cookies.length}`);
    const targetCookies = accountData.cookies.filter(c => c.domain && c.domain.includes('target.com'));
    console.log(`   • Target.com cookies: ${targetCookies.length}`);
    const hasLoginSession = accountData.cookies.some(c => c.name === 'login-session');
    console.log(`   • Has login-session: ${hasLoginSession}`);
  } else {
    console.warn('⚠️  WARNING: No browser cookies captured - token refresh may have issues!');
  }

  // Write updated account back to file
  await fs.writeFile(accountFilePath, JSON.stringify(updatedAccount, null, 2), 'utf8');

  console.log('✅ Successfully saved to account file');
  console.log(`📧 Email: ${email}`);
  console.log(`📁 File: ${accountFilePath}`);
  console.log('');
  console.log('📊 Updated fields:');
  console.log(`   • status: ${updatedAccount.status}`);
  console.log(`   • auth_cookies: ${Object.keys(authCookies).length} fields`);
  console.log(`   • all_cookies: ${updatedAccount.all_cookies.length} cookies (for token refresh)`);
  console.log(`   • shape_headers: ${Object.keys(shapeHeaders).length} headers`);
  console.log(`   • shape_headers_source: ${updatedAccount.shape_headers_source}`);
  console.log(`   • last_login_at: ${updatedAccount.last_login_at}`);
  console.log('');
  console.log('🔒 Preserved fields:');
  console.log(`   • id: ${updatedAccount.id}`);
  console.log(`   • email: ${updatedAccount.email}`);
  console.log(`   • password: [preserved]`);
  console.log(`   • login_proxy: ${updatedAccount.login_proxy || 'not set'}`);
  console.log(`   • created_at: ${updatedAccount.created_at}`);
  console.log('');
}

/**
 * Save captured data to temp file for Go code to read
 * This maintains compatibility with Eclipse's account_setup.go
 */
async function saveTempCaptureFile(email, accountData) {
  console.log('');
  console.log('================================================================================');
  console.log('💾 SAVING TO TEMP FILE FOR GO CODE');
  console.log('================================================================================');
  console.log('');

  // Create temp directory if it doesn't exist
  const tempDir = path.join(process.cwd(), 'data', 'temp');
  await fs.mkdir(tempDir, { recursive: true });

  // Build temp file data in format expected by Go code (account_setup.go lines 151-167)
  const tempData = {
    email: email,
    tokens: {
      accessToken: accountData.tokens.accessToken,
      accessTokenId: accountData.tokens.accessTokenId || '',
      transactionId: accountData.tokens.transactionId || '',
      visitorId: accountData.tokens.visitorId,
      refreshToken: accountData.tokens.refreshToken || '',
      idToken: accountData.tokens.idToken || '',
      expiresIn: accountData.tokens.expiresIn || 14400,
      expiresAt: accountData.tokens.expiresAt
    },
    device_fingerprint: accountData.deviceFingerprint || null,
    cookies: accountData.cookies || [],
    capturedAt: new Date().toISOString(),
    expiresAt: accountData.tokens.expiresAt,
    source: 'manual_login'
  };

  const tempFilePath = path.join(tempDir, `account_${email}_capture.json`);
  await fs.writeFile(tempFilePath, JSON.stringify(tempData, null, 2), 'utf8');

  console.log('✅ Temp capture file created');
  console.log(`📁 File: ${tempFilePath}`);
  console.log('   (Go code will read and delete this file)');
  console.log('');
}

// Main execution
(async () => {
  // NO Redis initialization - file-based storage only
  try {
    console.log(`📧 Capturing login for: ${email}`);
    console.log(`💾 Storage: File-based (no Redis)`);
    if (proxyArg) {
      console.log(`🔌 Using proxy: ${proxyArg}`);
    } else {
      console.log(`🏠 Using direct connection (localhost)`);
    }
    if (browserArg) {
      console.log(`🌐 Using custom browser: ${browserArg}`);
    }

    // Create mock Redis client (no actual Redis connection)
    // This prevents null reference issues during device fingerprint capture
    // The ManualLoginCapture class was designed to work with Redis, so we provide
    // a mock object that satisfies its expectations without actually connecting to Redis
    const mockRedis = {
      setex: async () => {},      // No-op - we don't use Redis anymore
      get: async () => null,       // Return null
      hset: async () => {},        // No-op
      hgetall: async () => ({}),   // Return empty object
      disconnect: () => {},        // No-op
    };

    const capture = new ManualLoginCapture(mockRedis, { proxy: proxyArg, browserPath: browserArg });

    // Temporarily override saveToRedis to prevent Redis calls
    const originalSaveToRedis = capture.saveToRedis;
    capture.saveToRedis = async () => {
      // Skip Redis save - we'll use our file-based save instead
      console.log('   (Skipping Redis save - using file-based storage)');
    };

    const accountData = await capture.captureLogin(email);

    // Save to file instead of Redis
    await saveToAccountFile(email, accountData);

    // ALSO save temp file for Go code to read
    await saveTempCaptureFile(email, accountData);

    console.log('✅ Login capture completed successfully!');
    console.log(`💾 Cookies saved to account file (not Redis)`);

    process.exit(0);
  } catch (error) {
    console.error('\n❌ Login capture failed:', error.message);
    console.error(error.stack);
    process.exit(1);
  }
})();
