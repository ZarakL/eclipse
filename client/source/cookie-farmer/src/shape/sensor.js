/**
 * Shape Sensor Data Collection
 * 
 * Collects and analyzes Shape Security sensor data including:
 * - Mouse movements and patterns
 * - Keyboard timing data
 * - Scroll behavior
 * - Window focus events
 * - Performance timing
 * - Browser behavior metrics
 */

const crypto = require('crypto');

class ShapeSensor {
  constructor(logger) {
    this.logger = logger;
    this.sensorData = new Map();
    this.isInitialized = false;
  }

  async initialize() {
    try {
      this.logger.info('Initializing Shape Sensor collector...');
      this.isInitialized = true;
      this.logger.info('Shape Sensor collector initialized');
    } catch (error) {
      this.logger.error('Failed to initialize Shape Sensor collector:', error);
      throw error;
    }
  }

  /**
   * Collect comprehensive sensor data from the browser page
   */
  async collectSensorData(page) {
    try {
      this.logger.debug('Starting Shape sensor data collection');

      const sensorId = crypto.randomUUID();
      const startTime = Date.now();

      // Inject sensor collection script
      await this.injectSensorCollector(page);

      // Simulate natural user behavior while collecting data
      await this.simulateNaturalBehavior(page);

      // Collect all sensor data
      const sensorData = await this.extractSensorData(page);

      // Analyze and enhance the sensor data
      const enhancedData = await this.enhanceSensorData(sensorData, page);

      const collectionTime = Date.now() - startTime;

      const result = {
        id: sensorId,
        timestamp: startTime,
        collectionTime: collectionTime,
        data: enhancedData,
        quality: this.assessDataQuality(enhancedData)
      };

      this.sensorData.set(sensorId, result);

      this.logger.debug('Shape sensor data collection completed', {
        sensorId: sensorId,
        collectionTime: collectionTime,
        quality: result.quality
      });

      return result;

    } catch (error) {
      this.logger.error('Failed to collect sensor data:', error);
      return {
        id: crypto.randomUUID(),
        timestamp: Date.now(),
        error: error.message,
        data: {},
        quality: 0
      };
    }
  }

  /**
   * Inject sensor data collection script into the page
   */
  async injectSensorCollector(page) {
    await page.evaluateOnNewDocument(() => {
      // Create sensor data collector
      window.shapeSensorData = {
        mouseMovements: [],
        keystrokes: [],
        scrollEvents: [],
        clickEvents: [],
        focusEvents: [],
        performanceTiming: {},
        browserMetrics: {},
        startTime: Date.now(),
        
        // Mouse movement tracking
        trackMouseMovement: function(e) {
          this.mouseMovements.push({
            x: e.clientX,
            y: e.clientY,
            timestamp: Date.now() - this.startTime,
            type: 'move'
          });
        },
        
        // Click tracking
        trackClick: function(e) {
          this.clickEvents.push({
            x: e.clientX,
            y: e.clientY,
            timestamp: Date.now() - this.startTime,
            button: e.button,
            target: e.target.tagName
          });
        },
        
        // Scroll tracking
        trackScroll: function(e) {
          this.scrollEvents.push({
            scrollX: window.scrollX,
            scrollY: window.scrollY,
            timestamp: Date.now() - this.startTime,
            deltaX: e.deltaX || 0,
            deltaY: e.deltaY || 0
          });
        },
        
        // Keystroke tracking
        trackKeydown: function(e) {
          this.keystrokes.push({
            key: e.code,
            timestamp: Date.now() - this.startTime,
            type: 'keydown'
          });
        },
        
        // Focus tracking
        trackFocus: function(e) {
          this.focusEvents.push({
            type: e.type,
            timestamp: Date.now() - this.startTime,
            target: e.target ? e.target.tagName : 'window'
          });
        }
      };

      // Add event listeners
      document.addEventListener('mousemove', window.shapeSensorData.trackMouseMovement.bind(window.shapeSensorData), true);
      document.addEventListener('click', window.shapeSensorData.trackClick.bind(window.shapeSensorData), true);
      document.addEventListener('wheel', window.shapeSensorData.trackScroll.bind(window.shapeSensorData), true);
      document.addEventListener('keydown', window.shapeSensorData.trackKeydown.bind(window.shapeSensorData), true);
      window.addEventListener('focus', window.shapeSensorData.trackFocus.bind(window.shapeSensorData), true);
      window.addEventListener('blur', window.shapeSensorData.trackFocus.bind(window.shapeSensorData), true);

      // Collect performance timing
      window.addEventListener('load', function() {
        if (window.performance && window.performance.timing) {
          window.shapeSensorData.performanceTiming = {
            navigationStart: performance.timing.navigationStart,
            fetchStart: performance.timing.fetchStart,
            domainLookupStart: performance.timing.domainLookupStart,
            domainLookupEnd: performance.timing.domainLookupEnd,
            connectStart: performance.timing.connectStart,
            connectEnd: performance.timing.connectEnd,
            requestStart: performance.timing.requestStart,
            responseStart: performance.timing.responseStart,
            responseEnd: performance.timing.responseEnd,
            domLoading: performance.timing.domLoading,
            domInteractive: performance.timing.domInteractive,
            domContentLoadedEventStart: performance.timing.domContentLoadedEventStart,
            domContentLoadedEventEnd: performance.timing.domContentLoadedEventEnd,
            domComplete: performance.timing.domComplete,
            loadEventStart: performance.timing.loadEventStart,
            loadEventEnd: performance.timing.loadEventEnd
          };
        }
      });

      // Collect browser metrics
      window.shapeSensorData.browserMetrics = {
        userAgent: navigator.userAgent,
        language: navigator.language,
        languages: navigator.languages,
        platform: navigator.platform,
        cookieEnabled: navigator.cookieEnabled,
        onLine: navigator.onLine,
        hardwareConcurrency: navigator.hardwareConcurrency,
        deviceMemory: navigator.deviceMemory,
        screen: {
          width: screen.width,
          height: screen.height,
          colorDepth: screen.colorDepth,
          pixelDepth: screen.pixelDepth
        },
        window: {
          innerWidth: window.innerWidth,
          innerHeight: window.innerHeight,
          outerWidth: window.outerWidth,
          outerHeight: window.outerHeight,
          devicePixelRatio: window.devicePixelRatio
        },
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        timezoneOffset: new Date().getTimezoneOffset()
      };
    });
  }

  /**
   * Simulate natural user behavior to generate realistic sensor data
   */
  async simulateNaturalBehavior(page) {
    const behaviors = [
      () => this.simulateMouseMovements(page),
      () => this.simulateScrolling(page),
      () => this.simulateClicking(page),
      () => this.simulateTyping(page),
      () => this.simulateWindowFocus(page)
    ];

    // Execute behaviors concurrently with realistic timing
    for (const behavior of behaviors) {
      await behavior();
      await this.randomDelay(500, 2000);
    }
  }

  /**
   * Simulate realistic mouse movements
   */
  async simulateMouseMovements(page) {
    const viewport = await page.viewport();
    const numMovements = Math.floor(Math.random() * 8) + 5; // 5-12 movements

    for (let i = 0; i < numMovements; i++) {
      const x = Math.random() * viewport.width;
      const y = Math.random() * viewport.height;
      
      await page.mouse.move(x, y, { steps: Math.floor(Math.random() * 5) + 1 });
      await this.randomDelay(50, 200);
    }
  }

  /**
   * Simulate scrolling behavior
   */
  async simulateScrolling(page) {
    const numScrolls = Math.floor(Math.random() * 4) + 2; // 2-5 scrolls

    for (let i = 0; i < numScrolls; i++) {
      const scrollAmount = Math.floor(Math.random() * 300) + 100;
      
      await page.evaluate((amount) => {
        window.scrollBy(0, amount);
      }, scrollAmount);
      
      await this.randomDelay(200, 800);
    }
  }

  /**
   * Simulate clicking behavior
   */
  async simulateClicking(page) {
    try {
      const clickableElements = await page.$$('button, a, input, [onclick]');
      
      if (clickableElements.length > 0) {
        const numClicks = Math.min(3, clickableElements.length);
        const selectedElements = clickableElements
          .sort(() => 0.5 - Math.random())
          .slice(0, numClicks);

        for (const element of selectedElements) {
          try {
            await element.click();
            await this.randomDelay(300, 1000);
          } catch (error) {
            // Ignore click errors (element might be hidden/disabled)
          }
        }
      }
    } catch (error) {
      this.logger.debug('Click simulation error (non-critical):', error.message);
    }
  }

  /**
   * Simulate typing behavior
   */
  async simulateTyping(page) {
    try {
      const inputElements = await page.$$('input[type="text"], input[type="search"], textarea');
      
      if (inputElements.length > 0) {
        const element = inputElements[Math.floor(Math.random() * inputElements.length)];
        const testTexts = ['shoes', 'electronics', 'clothing', 'books', 'toys'];
        const text = testTexts[Math.floor(Math.random() * testTexts.length)];
        
        await element.focus();
        await element.type(text, { delay: Math.floor(Math.random() * 100) + 50 });
        await this.randomDelay(500, 1500);
      }
    } catch (error) {
      this.logger.debug('Typing simulation error (non-critical):', error.message);
    }
  }

  /**
   * Simulate window focus events
   */
  async simulateWindowFocus(page) {
    // Simulate window blur and focus
    await page.evaluate(() => {
      window.dispatchEvent(new Event('blur'));
    });
    
    await this.randomDelay(100, 300);
    
    await page.evaluate(() => {
      window.dispatchEvent(new Event('focus'));
    });
  }

  /**
   * Extract collected sensor data from the page
   */
  async extractSensorData(page) {
    return await page.evaluate(() => {
      if (window.shapeSensorData) {
        // Add final metrics
        window.shapeSensorData.collectionDuration = Date.now() - window.shapeSensorData.startTime;
        
        // Calculate behavioral metrics
        const mouseMovements = window.shapeSensorData.mouseMovements;
        if (mouseMovements.length > 1) {
          // Calculate average mouse speed
          let totalDistance = 0;
          let totalTime = 0;
          
          for (let i = 1; i < mouseMovements.length; i++) {
            const prev = mouseMovements[i-1];
            const curr = mouseMovements[i];
            
            const distance = Math.sqrt(
              Math.pow(curr.x - prev.x, 2) + Math.pow(curr.y - prev.y, 2)
            );
            const timeDiff = curr.timestamp - prev.timestamp;
            
            totalDistance += distance;
            totalTime += timeDiff;
          }
          
          window.shapeSensorData.averageMouseSpeed = totalTime > 0 ? totalDistance / totalTime : 0;
        }

        return window.shapeSensorData;
      }
      return {};
    });
  }

  /**
   * Enhance sensor data with additional analysis
   */
  async enhanceSensorData(sensorData, page) {
    const enhanced = { ...sensorData };

    // Add Shape-specific metrics
    enhanced.shapeMetrics = {
      mousePattern: this.analyzeMousePattern(sensorData.mouseMovements || []),
      keystrokePattern: this.analyzeKeystrokePattern(sensorData.keystrokes || []),
      behaviorScore: this.calculateBehaviorScore(sensorData),
      timingConsistency: this.analyzeTimingConsistency(sensorData),
      humanLikeness: this.calculateHumanLikeness(sensorData)
    };

    // Add browser fingerprint data
    enhanced.fingerprint = await this.collectBrowserFingerprint(page);

    // Add Shape challenge detection
    enhanced.shapeDetection = await this.detectShapeChallenges(page);

    return enhanced;
  }

  /**
   * Analyze mouse movement patterns
   */
  analyzeMousePattern(movements) {
    if (movements.length < 2) return { quality: 0 };

    let totalDistance = 0;
    let direction_changes = 0;
    let speeds = [];

    for (let i = 1; i < movements.length; i++) {
      const prev = movements[i-1];
      const curr = movements[i];

      const distance = Math.sqrt(
        Math.pow(curr.x - prev.x, 2) + Math.pow(curr.y - prev.y, 2)
      );
      const timeDiff = Math.max(curr.timestamp - prev.timestamp, 1);
      const speed = distance / timeDiff;

      totalDistance += distance;
      speeds.push(speed);

      // Check for direction changes (indicates human-like movement)
      if (i > 1) {
        const prevPrev = movements[i-2];
        const angle1 = Math.atan2(prev.y - prevPrev.y, prev.x - prevPrev.x);
        const angle2 = Math.atan2(curr.y - prev.y, curr.x - prev.x);
        const angleDiff = Math.abs(angle2 - angle1);
        
        if (angleDiff > Math.PI / 4) { // 45 degree threshold
          direction_changes++;
        }
      }
    }

    const avgSpeed = speeds.reduce((a, b) => a + b, 0) / speeds.length;
    const speedVariance = speeds.reduce((acc, speed) => acc + Math.pow(speed - avgSpeed, 2), 0) / speeds.length;

    return {
      totalDistance: totalDistance,
      averageSpeed: avgSpeed,
      speedVariance: speedVariance,
      directionChanges: direction_changes,
      quality: Math.min(1, (totalDistance / 1000) * (direction_changes / movements.length))
    };
  }

  /**
   * Analyze keystroke patterns
   */
  analyzeKeystrokePattern(keystrokes) {
    if (keystrokes.length < 2) return { quality: 0 };

    const intervals = [];
    for (let i = 1; i < keystrokes.length; i++) {
      intervals.push(keystrokes[i].timestamp - keystrokes[i-1].timestamp);
    }

    const avgInterval = intervals.reduce((a, b) => a + b, 0) / intervals.length;
    const variance = intervals.reduce((acc, interval) => acc + Math.pow(interval - avgInterval, 2), 0) / intervals.length;

    return {
      keystrokeCount: keystrokes.length,
      averageInterval: avgInterval,
      variance: variance,
      quality: Math.min(1, keystrokes.length / 10) // Quality based on keystroke count
    };
  }

  /**
   * Calculate overall behavior score
   */
  calculateBehaviorScore(sensorData) {
    let score = 0;
    let factors = 0;

    // Mouse movement score
    if (sensorData.mouseMovements && sensorData.mouseMovements.length > 0) {
      score += Math.min(1, sensorData.mouseMovements.length / 20);
      factors++;
    }

    // Scroll events score
    if (sensorData.scrollEvents && sensorData.scrollEvents.length > 0) {
      score += Math.min(1, sensorData.scrollEvents.length / 5);
      factors++;
    }

    // Click events score
    if (sensorData.clickEvents && sensorData.clickEvents.length > 0) {
      score += Math.min(1, sensorData.clickEvents.length / 3);
      factors++;
    }

    // Time spent score
    if (sensorData.collectionDuration && sensorData.collectionDuration > 5000) {
      score += 1;
      factors++;
    }

    return factors > 0 ? score / factors : 0;
  }

  /**
   * Analyze timing consistency
   */
  analyzeTimingConsistency(sensorData) {
    // Analyze if timing patterns look too perfect (bot-like)
    const events = [
      ...(sensorData.mouseMovements || []),
      ...(sensorData.clickEvents || []),
      ...(sensorData.scrollEvents || [])
    ].sort((a, b) => a.timestamp - b.timestamp);

    if (events.length < 3) return { consistency: 0, humanLike: true };

    const intervals = [];
    for (let i = 1; i < events.length; i++) {
      intervals.push(events[i].timestamp - events[i-1].timestamp);
    }

    const avgInterval = intervals.reduce((a, b) => a + b, 0) / intervals.length;
    const variance = intervals.reduce((acc, interval) => acc + Math.pow(interval - avgInterval, 2), 0) / intervals.length;
    
    // High variance is more human-like
    const humanLike = variance > 1000; // Threshold for "human-like" variance

    return {
      consistency: variance,
      humanLike: humanLike,
      intervalCount: intervals.length
    };
  }

  /**
   * Calculate human-likeness score
   */
  calculateHumanLikeness(sensorData) {
    let score = 0;
    let maxScore = 0;

    // Mouse movement naturalness
    if (sensorData.mouseMovements && sensorData.mouseMovements.length > 5) {
      score += 0.3;
      maxScore += 0.3;
    }

    // Scroll behavior
    if (sensorData.scrollEvents && sensorData.scrollEvents.length > 1) {
      score += 0.2;
      maxScore += 0.2;
    }

    // Typing patterns
    if (sensorData.keystrokes && sensorData.keystrokes.length > 3) {
      score += 0.2;
      maxScore += 0.2;
    }

    // Time spent
    if (sensorData.collectionDuration && sensorData.collectionDuration > 8000) {
      score += 0.3;
      maxScore += 0.3;
    }

    return maxScore > 0 ? score / maxScore : 0;
  }

  /**
   * Collect browser fingerprint data
   */
  async collectBrowserFingerprint(page) {
    return await page.evaluate(() => {
      return {
        userAgent: navigator.userAgent,
        language: navigator.language,
        platform: navigator.platform,
        cookieEnabled: navigator.cookieEnabled,
        doNotTrack: navigator.doNotTrack,
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        screen: {
          width: screen.width,
          height: screen.height,
          colorDepth: screen.colorDepth
        },
        plugins: Array.from(navigator.plugins).map(p => ({
          name: p.name,
          filename: p.filename
        }))
      };
    });
  }

  /**
   * Detect Shape Security challenges
   */
  async detectShapeChallenges(page) {
    try {
      const shapeElements = await page.evaluate(() => {
        const elements = [];
        
        // Look for Shape-specific elements
        const shapeDivs = document.querySelectorAll('div[id*="shape"], div[class*="shape"]');
        elements.push(`shapeDivs: ${shapeDivs.length}`);
        
        // Look for CAPTCHA-like elements
        const captchaElements = document.querySelectorAll('[id*="captcha"], [class*="captcha"], [id*="challenge"], [class*="challenge"]');
        elements.push(`captchaElements: ${captchaElements.length}`);
        
        // Check for Shape cookies
        const cookies = document.cookie;
        const hasAbck = cookies.includes('_abck');
        const hasBmSz = cookies.includes('bm_sz');
        elements.push(`hasAbck: ${hasAbck}`, `hasBmSz: ${hasBmSz}`);
        
        return elements;
      });

      return {
        detected: shapeElements.length > 0,
        elements: shapeElements,
        timestamp: Date.now()
      };

    } catch (error) {
      return {
        detected: false,
        error: error.message,
        timestamp: Date.now()
      };
    }
  }

  /**
   * Assess the quality of collected sensor data
   */
  assessDataQuality(sensorData) {
    let quality = 0;
    let factors = 0;

    // Check mouse data quality
    if (sensorData.mouseMovements && sensorData.mouseMovements.length > 0) {
      quality += Math.min(1, sensorData.mouseMovements.length / 15);
      factors++;
    }

    // Check interaction quality
    const totalInteractions = 
      (sensorData.clickEvents?.length || 0) + 
      (sensorData.scrollEvents?.length || 0) + 
      (sensorData.keystrokes?.length || 0);
    
    if (totalInteractions > 0) {
      quality += Math.min(1, totalInteractions / 10);
      factors++;
    }

    // Check timing quality
    if (sensorData.collectionDuration && sensorData.collectionDuration > 5000) {
      quality += 1;
      factors++;
    }

    // Check Shape metrics quality
    if (sensorData.shapeMetrics) {
      quality += sensorData.shapeMetrics.humanLikeness || 0;
      factors++;
    }

    return factors > 0 ? quality / factors : 0;
  }

  /**
   * Random delay utility
   */
  async randomDelay(min, max) {
    const delay = Math.floor(Math.random() * (max - min + 1)) + min;
    return new Promise(resolve => setTimeout(resolve, delay));
  }

  /**
   * Get sensor data by ID
   */
  getSensorData(sensorId) {
    return this.sensorData.get(sensorId);
  }

  /**
   * Clean up old sensor data
   */
  cleanup(maxAge = 3600000) { // 1 hour default
    const now = Date.now();
    for (const [sensorId, data] of this.sensorData) {
      if (now - data.timestamp > maxAge) {
        this.sensorData.delete(sensorId);
      }
    }
  }

  /**
   * Get collector status
   */
  getStatus() {
    return {
      isInitialized: this.isInitialized,
      storedSensorData: this.sensorData.size,
      memoryUsage: process.memoryUsage()
    };
  }
}

module.exports = ShapeSensor;