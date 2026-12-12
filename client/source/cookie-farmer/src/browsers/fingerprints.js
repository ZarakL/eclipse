/**
 * Fingerprint Generator - Advanced Browser Fingerprint Randomization
 * 
 * Generates realistic browser fingerprints to avoid detection by:
 * - Randomizing but keeping realistic combinations
 * - Maintaining consistency within each profile
 * - Using real-world device specifications
 * - Avoiding statistical outliers that trigger detection
 */

const crypto = require('crypto');

class FingerprintGenerator {
  constructor() {
    // Realistic Chrome versions currently in use
    this.chromeVersions = [
      '120.0.6099.109',
      '120.0.6099.130',
      '119.0.6045.199',
      '121.0.6167.85',
      '121.0.6167.139'
    ];

    // Windows versions and their realistic combinations
    this.windowsVersions = [
      { version: '10.0', name: 'Windows NT 10.0', wow64: false },
      { version: '10.0', name: 'Windows NT 10.0', wow64: true },
      { version: '11.0', name: 'Windows NT 11.0', wow64: false }
    ];

    // Common screen resolutions
    this.screenResolutions = [
      { width: 1920, height: 1080, ratio: 1 },    // Most common
      { width: 1366, height: 768, ratio: 1 },     // Common laptop
      { width: 1536, height: 864, ratio: 1.25 },  // Windows scaling
      { width: 1440, height: 900, ratio: 1 },     // MacBook-like
      { width: 2560, height: 1440, ratio: 1.5 },  // 2K monitors
      { width: 1600, height: 900, ratio: 1 },     // Wide laptops
      { width: 1280, height: 720, ratio: 1 }      // Smaller screens
    ];

    // Realistic GPU configurations
    this.gpuConfigurations = [
      {
        vendor: 'Google Inc. (Intel)',
        renderer: 'ANGLE (Intel, Intel(R) UHD Graphics 620 Direct3D11 vs_5_0 ps_5_0, D3D11)',
        unmaskedVendor: 'Intel Inc.',
        unmaskedRenderer: 'Intel(R) UHD Graphics 620'
      },
      {
        vendor: 'Google Inc. (NVIDIA)',
        renderer: 'ANGLE (NVIDIA, NVIDIA GeForce GTX 1060 6GB Direct3D11 vs_5_0 ps_5_0, D3D11)',
        unmaskedVendor: 'NVIDIA Corporation',
        unmaskedRenderer: 'NVIDIA GeForce GTX 1060 6GB/PCIe/SSE2'
      },
      {
        vendor: 'Google Inc. (AMD)',
        renderer: 'ANGLE (AMD, AMD Radeon RX 580 Series Direct3D11 vs_5_0 ps_5_0, D3D11)',
        unmaskedVendor: 'Advanced Micro Devices, Inc.',
        unmaskedRenderer: 'AMD Radeon RX 580 Series'
      },
      {
        vendor: 'Google Inc. (Intel)',
        renderer: 'ANGLE (Intel, Intel(R) HD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)',
        unmaskedVendor: 'Intel Inc.',
        unmaskedRenderer: 'Intel(R) HD Graphics 630'
      },
      {
        vendor: 'Google Inc. (NVIDIA)',
        renderer: 'ANGLE (NVIDIA, NVIDIA GeForce RTX 3070 Direct3D11 vs_5_0 ps_5_0, D3D11)',
        unmaskedVendor: 'NVIDIA Corporation',
        unmaskedRenderer: 'NVIDIA GeForce RTX 3070/PCIe/SSE2'
      }
    ];

    // Memory configurations (in MB)
    this.memoryConfigurations = [2048, 4096, 8192, 16384];

    // Language configurations
    this.languageConfigurations = [
      { primary: 'en-US', secondary: ['en-US', 'en'] },
      { primary: 'en', secondary: ['en', 'en-US'] },
      { primary: 'en-GB', secondary: ['en-GB', 'en', 'en-US'] }
    ];

    // Timezone configurations
    this.timezones = [
      'America/New_York',
      'America/Chicago', 
      'America/Denver',
      'America/Los_Angeles',
      'America/Phoenix',
      'Pacific/Honolulu'
    ];

    // Realistic WebGL parameters
    this.webglParameters = {
      antialias: [true, false],
      depth: [true, false],
      failIfMajorPerformanceCaveat: [false],
      powerPreference: ['default', 'high-performance', 'low-power'],
      premultipliedAlpha: [true, false],
      preserveDrawingBuffer: [false],
      stencil: [false, true]
    };
  }

  /**
   * Generate a complete browser profile
   */
  generateProfile(type = 'random') {
    const seed = this.generateSeed();
    
    // Generate consistent random values based on seed
    const rng = this.createSeededRNG(seed);
    
    const chromeVersion = this.selectRandom(this.chromeVersions, rng) || '120.0.6099.109';
    const windowsVersion = this.selectRandom(this.windowsVersions, rng) || { name: 'Windows NT 10.0', wow64: false };
    const screen = this.selectRandom(this.screenResolutions, rng) || { width: 1920, height: 1080, ratio: 1 };
    const gpu = this.selectRandom(this.gpuConfigurations, rng) || { vendor: 'Google Inc.', renderer: 'ANGLE (Intel HD Graphics)' };
    const language = this.selectRandom(this.languageConfigurations, rng) || { code: 'en-US', acceptLanguage: 'en-US,en;q=0.9' };
    const timezone = this.selectRandom(this.timezones, rng) || { name: 'America/New_York', offset: -300 };

    // Build user agent
    const userAgent = this.buildUserAgent(chromeVersion, windowsVersion, rng);
    
    // Generate viewport (slightly smaller than screen for realism)
    const viewport = this.generateViewport(screen, rng);
    
    // Generate WebGL fingerprint
    const webgl = this.generateWebGLFingerprint(gpu, rng);
    
    // Generate canvas fingerprint
    const canvas = this.generateCanvasFingerprint(rng);

    // Generate additional fingerprint data
    const fingerprint = this.generateAdvancedFingerprint(language, timezone, screen, rng);

    return {
      browserType: 'chrome',
      userAgent: userAgent,
      viewport: viewport,
      fingerprint: fingerprint,
      webgl: webgl,
      canvas: canvas,
      screen: screen,
      language: language,
      timezone: timezone,
      seed: seed, // For debugging/consistency
      createdAt: Date.now()
    };
  }

  /**
   * Build realistic Chrome user agent
   */
  buildUserAgent(chromeVersion, windowsVersion, rng) {
    const webkitVersion = this.generateWebKitVersion(chromeVersion, rng);
    const wow64 = windowsVersion.wow64 ? '; WOW64' : '';
    
    return `Mozilla/5.0 (${windowsVersion.name}; Win64; x64${wow64}) AppleWebKit/${webkitVersion} (KHTML, like Gecko) Chrome/${chromeVersion} Safari/${webkitVersion}`;
  }

  /**
   * Generate WebKit version that matches Chrome version
   */
  generateWebKitVersion(chromeVersion, rng) {
    // Defensive check: fallback to default Chrome version if undefined
    if (!chromeVersion) {
      chromeVersion = '120.0.6099.109';
    }
    const majorVersion = parseInt(chromeVersion.split('.')[0]);
    
    // WebKit versions roughly correspond to Chrome versions
    const baseWebkit = 537;
    const minorVersion = 36;
    
    return `${baseWebkit}.${minorVersion}`;
  }

  /**
   * Generate viewport size (slightly smaller than screen resolution)
   */
  generateViewport(screen, rng) {
    // Account for browser chrome, taskbar, etc.
    const widthReduction = this.randomBetween(50, 100, rng);
    const heightReduction = this.randomBetween(100, 200, rng);
    
    return {
      width: screen.width - widthReduction,
      height: screen.height - heightReduction,
      deviceScaleFactor: screen.ratio
    };
  }

  /**
   * Generate WebGL fingerprint
   */
  generateWebGLFingerprint(gpu, rng) {
    return {
      vendor: gpu.vendor,
      renderer: gpu.renderer,
      unmaskedVendor: gpu.unmaskedVendor,
      unmaskedRenderer: gpu.unmaskedRenderer,
      version: 'WebGL 1.0 (OpenGL ES 2.0 Chromium)',
      shadingLanguageVersion: 'WebGL GLSL ES 1.0 (OpenGL ES GLSL ES 1.0 Chromium)',
      extensions: this.generateWebGLExtensions(rng),
      parameters: this.generateWebGLParameters(rng)
    };
  }

  /**
   * Generate WebGL extensions
   */
  generateWebGLExtensions(rng) {
    const commonExtensions = [
      'ANGLE_instanced_arrays',
      'EXT_blend_minmax',
      'EXT_color_buffer_half_float',
      'EXT_disjoint_timer_query',
      'EXT_float_blend',
      'EXT_frag_depth',
      'EXT_shader_texture_lod',
      'EXT_texture_compression_bptc',
      'EXT_texture_compression_rgtc',
      'EXT_texture_filter_anisotropic',
      'WEBKIT_EXT_texture_filter_anisotropic',
      'EXT_sRGB',
      'OES_element_index_uint',
      'OES_fbo_render_mipmap',
      'OES_standard_derivatives',
      'OES_texture_float',
      'OES_texture_float_linear',
      'OES_texture_half_float',
      'OES_texture_half_float_linear',
      'OES_vertex_array_object',
      'WEBGL_color_buffer_float',
      'WEBGL_compressed_texture_s3tc',
      'WEBKIT_WEBGL_compressed_texture_s3tc',
      'WEBGL_compressed_texture_s3tc_srgb',
      'WEBGL_debug_renderer_info',
      'WEBGL_debug_shaders',
      'WEBGL_depth_texture',
      'WEBKIT_WEBGL_depth_texture',
      'WEBGL_draw_buffers',
      'WEBGL_lose_context',
      'WEBKIT_WEBGL_lose_context'
    ];

    // Return 80-95% of extensions (realistic variation)
    const numExtensions = Math.floor(commonExtensions.length * (0.8 + rng() * 0.15));
    return this.shuffleArray([...commonExtensions], rng).slice(0, numExtensions);
  }

  /**
   * Generate WebGL parameters
   */
  generateWebGLParameters(rng) {
    return {
      maxTextureSize: this.selectRandom([4096, 8192, 16384], rng),
      maxVertexAttribs: 16,
      maxVertexUniformVectors: this.selectRandom([1024, 2048], rng),
      maxVaryingVectors: this.selectRandom([30, 31], rng),
      maxFragmentUniformVectors: this.selectRandom([1024, 2048], rng),
      maxViewportDims: this.selectRandom([[16384, 16384], [32767, 32767]], rng),
      aliasedLineWidthRange: [1, 1],
      aliasedPointSizeRange: [1, 1024]
    };
  }

  /**
   * Generate canvas fingerprint
   */
  generateCanvasFingerprint(rng) {
    // Generate deterministic but random canvas data
    const text = 'Canvas fingerprint text 123 !@#$%^&*()';
    const hash = crypto.createHash('md5').update(text + rng().toString()).digest('hex');
    
    return {
      text: text,
      hash: hash,
      textMetrics: {
        width: this.randomBetween(180, 220, rng),
        actualBoundingBoxLeft: this.randomBetween(0, 2, rng),
        actualBoundingBoxRight: this.randomBetween(180, 220, rng),
        fontBoundingBoxAscent: this.randomBetween(11, 13, rng),
        fontBoundingBoxDescent: this.randomBetween(3, 4, rng),
        actualBoundingBoxAscent: this.randomBetween(11, 13, rng),
        actualBoundingBoxDescent: this.randomBetween(3, 4, rng)
      }
    };
  }

  /**
   * Generate advanced fingerprint data
   */
  generateAdvancedFingerprint(language, timezone, screen, rng) {
    return {
      language: language.primary,
      languages: language.secondary,
      platform: 'Win32',
      cookieEnabled: true,
      doNotTrack: null,
      timezone: timezone,
      timezoneOffset: this.getTimezoneOffset(timezone),
      screen: {
        width: screen.width,
        height: screen.height,
        colorDepth: 24,
        pixelDepth: 24,
        availWidth: screen.width,
        availHeight: screen.height - this.randomBetween(40, 80, rng) // Taskbar
      },
      navigator: {
        hardwareConcurrency: this.selectRandom([2, 4, 6, 8, 12, 16], rng),
        deviceMemory: this.selectRandom([4, 8, 16], rng),
        maxTouchPoints: 0,
        msMaxTouchPoints: undefined,
        vendor: 'Google Inc.',
        vendorSub: '',
        productSub: '20030107',
        buildID: undefined
      },
      plugins: this.generatePlugins(rng),
      mimeTypes: this.generateMimeTypes(rng),
      fonts: this.generateFontList(rng)
    };
  }

  /**
   * Generate plugin list
   */
  generatePlugins(rng) {
    const commonPlugins = [
      {
        name: 'PDF Viewer',
        filename: 'internal-pdf-viewer',
        description: 'Portable Document Format'
      },
      {
        name: 'Chrome PDF Viewer',
        filename: 'internal-pdf-viewer',
        description: ''
      },
      {
        name: 'Chromium PDF Viewer',
        filename: 'internal-pdf-viewer',
        description: 'Portable Document Format'
      },
      {
        name: 'Microsoft Edge PDF Viewer',
        filename: 'internal-pdf-viewer',
        description: 'Portable Document Format'
      },
      {
        name: 'WebKit built-in PDF',
        filename: 'internal-pdf-viewer',
        description: 'Portable Document Format'
      }
    ];

    // Return subset of plugins
    const numPlugins = this.randomBetween(3, 5, rng);
    return this.shuffleArray([...commonPlugins], rng).slice(0, numPlugins);
  }

  /**
   * Generate MIME types
   */
  generateMimeTypes(rng) {
    return [
      'application/pdf',
      'text/pdf',
      'application/x-google-chrome-pdf',
      'application/x-chromium-pdf'
    ];
  }

  /**
   * Generate font list
   */
  generateFontList(rng) {
    const commonFonts = [
      'Arial', 'Arial Black', 'Arial Narrow', 'Book Antiqua', 'Bookman Old Style',
      'Calibri', 'Cambria', 'Century', 'Century Gothic', 'Comic Sans MS',
      'Consolas', 'Courier', 'Courier New', 'Garamond', 'Georgia',
      'Helvetica', 'Impact', 'Lucida Console', 'Lucida Sans Unicode',
      'Microsoft Sans Serif', 'Palatino Linotype', 'Segoe UI', 'Symbol',
      'Tahoma', 'Times', 'Times New Roman', 'Trebuchet MS', 'Verdana',
      'Webdings', 'Wingdings'
    ];

    // Return most fonts with some variation
    const numFonts = this.randomBetween(25, 31, rng);
    return this.shuffleArray([...commonFonts], rng).slice(0, numFonts);
  }

  /**
   * Get timezone offset
   */
  getTimezoneOffset(timezone) {
    const offsets = {
      'America/New_York': -300,    // EST (UTC-5)
      'America/Chicago': -360,     // CST (UTC-6)
      'America/Denver': -420,      // MST (UTC-7)
      'America/Los_Angeles': -480, // PST (UTC-8)
      'America/Phoenix': -420,     // MST (UTC-7, no DST)
      'Pacific/Honolulu': -600     // HST (UTC-10)
    };

    return offsets[timezone] || -300;
  }

  /**
   * Generate cryptographically strong seed
   */
  generateSeed() {
    return crypto.randomBytes(16).toString('hex');
  }

  /**
   * Create seeded random number generator
   */
  createSeededRNG(seed) {
    let seedValue = 0;
    for (let i = 0; i < seed.length; i++) {
      seedValue = ((seedValue << 5) - seedValue) + seed.charCodeAt(i);
      seedValue = seedValue & seedValue; // Convert to 32bit integer
    }

    return function() {
      seedValue = (seedValue * 9301 + 49297) % 233280;
      return seedValue / 233280;
    };
  }

  /**
   * Select random item using seeded RNG
   */
  selectRandom(array, rng) {
    const index = Math.floor(rng() * array.length);
    return array[index];
  }

  /**
   * Generate random number between min and max using seeded RNG
   */
  randomBetween(min, max, rng) {
    return Math.floor(rng() * (max - min + 1)) + min;
  }

  /**
   * Shuffle array using seeded RNG
   */
  shuffleArray(array, rng) {
    const shuffled = [...array];
    for (let i = shuffled.length - 1; i > 0; i--) {
      const j = Math.floor(rng() * (i + 1));
      [shuffled[i], shuffled[j]] = [shuffled[j], shuffled[i]];
    }
    return shuffled;
  }

  /**
   * Validate profile for consistency
   */
  validateProfile(profile) {
    const issues = [];

    // Check viewport vs screen size
    if (profile.viewport.width > profile.screen.width) {
      issues.push('Viewport width larger than screen width');
    }

    if (profile.viewport.height > profile.screen.height) {
      issues.push('Viewport height larger than screen height');
    }

    // Check user agent consistency
    if (!profile.userAgent.includes('Chrome')) {
      issues.push('User agent does not contain Chrome');
    }

    // Check WebGL consistency
    if (!profile.webgl.extensions.includes('WEBGL_debug_renderer_info')) {
      issues.push('Missing critical WebGL extension');
    }

    return {
      valid: issues.length === 0,
      issues: issues
    };
  }
}

module.exports = FingerprintGenerator;