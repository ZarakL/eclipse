package controller

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RealFingerprint holds a captured real browser fingerprint
type RealFingerprint struct {
	GPU struct {
		Vendor   string `json:"vendor"`
		Renderer string `json:"renderer"`
	} `json:"gpu"`
	Navigator struct {
		Languages           []string `json:"languages"`
		UserAgent           string   `json:"userAgent"`
		AppVersion          string   `json:"appVersion"`
		Platform            string   `json:"platform"`
		Vendor              string   `json:"vendor"`
		ProductSub          string   `json:"productSub"`
		HardwareConcurrency int      `json:"hardwareConcurrency"`
		DeviceMemory        int      `json:"deviceMemory"`
		MaxTouchPoints      int      `json:"maxTouchPoints"`
	} `json:"navigator"`
	Screen struct {
		Width       int `json:"width"`
		Height      int `json:"height"`
		AvailWidth  int `json:"availWidth"`
		AvailHeight int `json:"availHeight"`
		ColorDepth  int `json:"colorDepth"`
		PixelDepth  int `json:"pixelDepth"`
	} `json:"screen"`
	Window struct {
		InnerWidth       int     `json:"innerWidth"`
		InnerHeight      int     `json:"innerHeight"`
		OuterWidth       int     `json:"outerWidth"`
		OuterHeight      int     `json:"outerHeight"`
		DevicePixelRatio float64 `json:"devicePixelRatio"`
	} `json:"window"`
	Battery struct {
		Charging     bool    `json:"charging"`
		ChargingTime float64 `json:"chargingTime"`
		Level        float64 `json:"level"`
	} `json:"battery"`
}

var (
	fingerprintPool []RealFingerprint
	fingerprintOnce sync.Once
	fingerprintErr  error
)

// loadFingerprintsFromDir reads all JSON files from the given directory and caches them
func loadFingerprintsFromDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read fingerprint dir %s: %w", dir, err)
	}

	var loaded []RealFingerprint
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			fmt.Printf("[FingerprintLoader] Warning: failed to read %s: %v\n", entry.Name(), err)
			continue
		}
		var fp RealFingerprint
		if err := json.Unmarshal(data, &fp); err != nil {
			fmt.Printf("[FingerprintLoader] Warning: failed to parse %s: %v\n", entry.Name(), err)
			continue
		}
		loaded = append(loaded, fp)
	}

	if len(loaded) == 0 {
		return fmt.Errorf("no valid fingerprints found in %s", dir)
	}

	fingerprintPool = loaded
	fmt.Printf("[FingerprintLoader] Loaded %d real fingerprints from %s\n", len(loaded), dir)
	return nil
}

// ensureFingerprintsLoaded loads fingerprints once, looking relative to the executable path
func ensureFingerprintsLoaded(exeDir string) error {
	fingerprintOnce.Do(func() {
		// Try data/fingerprints relative to exe dir
		dir := filepath.Join(exeDir, "data", "fingerprints")
		fingerprintErr = loadFingerprintsFromDir(dir)
	})
	return fingerprintErr
}

// getRandomRealFingerprint returns a random fingerprint from the pool, seeded by windowID
func getRandomRealFingerprint(windowID int) *RealFingerprint {
	if len(fingerprintPool) == 0 {
		return nil
	}
	r := rand.New(rand.NewSource(int64(windowID) + time.Now().UnixNano()))
	fp := fingerprintPool[r.Intn(len(fingerprintPool))]
	return &fp
}

// extractChromeVersion extracts the major Chrome version from a user agent string
// e.g. "...Chrome/96.0.4664.110 Safari/537.36" -> "96"
func extractChromeVersion(ua string) string {
	idx := strings.Index(ua, "Chrome/")
	if idx == -1 {
		return "96"
	}
	rest := ua[idx+len("Chrome/"):]
	dotIdx := strings.Index(rest, ".")
	if dotIdx == -1 {
		return "96"
	}
	return rest[:dotIdx]
}

// extractChromeFullVersion extracts the full Chrome version from a user agent string
// e.g. "...Chrome/96.0.4664.110 Safari/537.36" -> "96.0.4664.110"
func extractChromeFullVersion(ua string) string {
	idx := strings.Index(ua, "Chrome/")
	if idx == -1 {
		return "96.0.4664.110"
	}
	rest := ua[idx+len("Chrome/"):]
	spaceIdx := strings.Index(rest, " ")
	if spaceIdx == -1 {
		return rest
	}
	return rest[:spaceIdx]
}

// stealthPreambleJS returns JS that must be prepended to ALL stealth scripts.
// It provides Function.toString protection, Object.getOwnPropertyDescriptor protection,
// and Rod detection cleanup (window.functions, debug overlays).
func stealthPreambleJS() string {
	return `
	// --- Function.prototype.toString protection ---
	// Makes overridden functions appear native to Shape's toString checks
	var _overriddenFuncs = new WeakSet();
	var _origToString = Function.prototype.toString;
	var _toStringProxy = function() {
		if (_overriddenFuncs.has(this)) {
			return 'function ' + (this.name || '') + '() { [native code] }';
		}
		return _origToString.call(this);
	};
	_overriddenFuncs.add(_toStringProxy);
	Function.prototype.toString = _toStringProxy;

	// --- Object.getOwnPropertyDescriptor protection ---
	// Makes defineProperty overrides invisible (mimic prototype-chain properties)
	var _protectedOverrides = new Map();
	function _protectProp(target, prop) {
		if (!_protectedOverrides.has(target)) _protectedOverrides.set(target, new Set());
		_protectedOverrides.get(target).add(prop);
	}
	var _origGetOwnPropDesc = Object.getOwnPropertyDescriptor;
	Object.getOwnPropertyDescriptor = function(target, prop) {
		if (_protectedOverrides.has(target) && _protectedOverrides.get(target).has(prop)) {
			return undefined;
		}
		return _origGetOwnPropDesc.call(Object, target, prop);
	};
	_overriddenFuncs.add(Object.getOwnPropertyDescriptor);

	// --- Kill Rod's window.functions detection vector ---
	Object.defineProperty(window, 'functions', {
		get: function() { return undefined; },
		set: function() {},
		configurable: false
	});

	// --- Remove Rod debug overlays ---
	var _rodObserver = new MutationObserver(function(mutations) {
		mutations.forEach(function(m) {
			m.addedNodes.forEach(function(n) {
				if (n.id && n.id.indexOf('__rod') !== -1) n.remove();
			});
		});
	});
	if (document.documentElement) {
		_rodObserver.observe(document.documentElement, { childList: true, subtree: true });
	} else {
		document.addEventListener('DOMContentLoaded', function() {
			_rodObserver.observe(document.documentElement, { childList: true, subtree: true });
		});
	}

	// --- Iframe webdriver leak protection ---
	// Shape creates iframes and checks iframe.contentWindow.navigator.webdriver
	var _origContentWindow = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, 'contentWindow').get;
	Object.defineProperty(HTMLIFrameElement.prototype, 'contentWindow', {
		get: function() {
			var w = _origContentWindow.call(this);
			if (w && w.navigator && w.navigator.webdriver !== undefined) {
				try { Object.defineProperty(w.navigator, 'webdriver', { get: function(){ return undefined; } }); } catch(e){}
			}
			return w;
		}
	});
	var _origContentDocument = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, 'contentDocument').get;
	Object.defineProperty(HTMLIFrameElement.prototype, 'contentDocument', {
		get: function() {
			var doc = _origContentDocument.call(this);
			if (doc && doc.defaultView && doc.defaultView.navigator && doc.defaultView.navigator.webdriver !== undefined) {
				try { Object.defineProperty(doc.defaultView.navigator, 'webdriver', { get: function(){ return undefined; } }); } catch(e){}
			}
			return doc;
		}
	});
`
}

// stealthPostambleJS returns JS that must be appended to ALL stealth scripts.
// It adds Permissions API override and chrome.runtime merge pattern.
func stealthPostambleJS() string {
	return `
	// --- Permissions API override ---
	if (navigator.permissions) {
		var origQuery = navigator.permissions.query.bind(navigator.permissions);
		navigator.permissions.query = function query(desc) {
			if (desc && desc.name === 'notifications') {
				return Promise.resolve({ state: 'prompt', onchange: null });
			}
			return origQuery(desc);
		};
		_overriddenFuncs.add(navigator.permissions.query);
	}

	// --- Chrome runtime merge (don't clobber stealth library's Proxy-based chrome.runtime) ---
	if (!window.chrome) window.chrome = {};
	if (!window.chrome.runtime) window.chrome.runtime = {};
	Object.assign(window.chrome.runtime, {
		connect: function connect() { return { onMessage: { addListener: function(){} }, postMessage: function(){} }; },
		sendMessage: function sendMessage(msg, cb) { if (cb) cb(undefined); },
		getURL: function getURL(path) { return 'chrome-extension://internal/' + path; },
		getManifest: function getManifest() { return {}; },
		id: undefined,
		onConnect: { addListener: function(){}, removeListener: function(){}, hasListener: function(){ return false; } },
		onMessage: { addListener: function(){}, removeListener: function(){}, hasListener: function(){ return false; } }
	});
	if (!window.chrome.loadTimes) window.chrome.loadTimes = function loadTimes() { return {}; };
	if (!window.chrome.csi) window.chrome.csi = function csi() { return {}; };
	if (!window.chrome.app) window.chrome.app = { isInstalled: false, InstallState: { INSTALLED: 'installed', NOT_INSTALLED: 'not_installed' }, RunningState: { RUNNING: 'running', CANNOT_RUN: 'cannot_run', READY_TO_RUN: 'ready_to_run' } };
	_overriddenFuncs.add(window.chrome.runtime.connect);
	_overriddenFuncs.add(window.chrome.runtime.sendMessage);
	_overriddenFuncs.add(window.chrome.runtime.getURL);
	_overriddenFuncs.add(window.chrome.runtime.getManifest);
	_overriddenFuncs.add(window.chrome.loadTimes);
	_overriddenFuncs.add(window.chrome.csi);

	// --- CSS media query consistency ---
	var _origMatchMedia = window.matchMedia;
	window.matchMedia = function matchMedia(query) {
		var result = _origMatchMedia.call(window, query);
		var q = query.replace(/\s/g, '');
		if (q === '(hover:hover)' || q === '(pointer:fine)' || q === '(any-pointer:fine)') {
			return Object.assign({}, result, { matches: true });
		}
		return result;
	};
	_overriddenFuncs.add(window.matchMedia);

	// --- WebGPU block (prevent real GPU exposure contradicting WebGL spoof) ---
	if (navigator.gpu) {
		Object.defineProperty(navigator, 'gpu', { get: () => undefined });
		_protectProp(navigator, 'gpu');
	}

	// --- Timezone spoof (America/Chicago for US Target proxy consistency) ---
	var _targetTZ = 'America/Chicago';
	var _origDateTimeFormat = Intl.DateTimeFormat;
	Intl.DateTimeFormat = function(locales, options) {
		if (!options) options = {};
		if (!options.timeZone) options.timeZone = _targetTZ;
		return new _origDateTimeFormat(locales, options);
	};
	Intl.DateTimeFormat.prototype = _origDateTimeFormat.prototype;
	Intl.DateTimeFormat.supportedLocalesOf = _origDateTimeFormat.supportedLocalesOf;
	_overriddenFuncs.add(Intl.DateTimeFormat);

	var _origGetTZOffset = Date.prototype.getTimezoneOffset;
	Date.prototype.getTimezoneOffset = function() {
		var utc = new Date(this.toLocaleString('en-US', {timeZone: 'UTC'}));
		var tz = new Date(this.toLocaleString('en-US', {timeZone: _targetTZ}));
		return (utc - tz) / 60000;
	};
	_overriddenFuncs.add(Date.prototype.getTimezoneOffset);

	// --- Geolocation block (deny access, mimics user refusing permission) ---
	if (navigator.geolocation) {
		Object.defineProperty(navigator, 'geolocation', {
			get: () => ({
				getCurrentPosition: function(s, e) { if (e) e({code:1, message:'User denied Geolocation'}); },
				watchPosition: function(s, e) { if (e) e({code:1, message:'User denied Geolocation'}); return 0; },
				clearWatch: function() {}
			})
		});
		_protectProp(navigator, 'geolocation');
	}

	// --- Storage estimate mock ---
	if (navigator.storage) {
		Object.defineProperty(navigator, 'storage', {
			get: () => ({
				estimate: function() { return Promise.resolve({quota: 2147483648, usage: 0}); },
				persist: function() { return Promise.resolve(false); },
				persisted: function() { return Promise.resolve(false); }
			})
		});
		_protectProp(navigator, 'storage');
	}

	// --- Full audio fingerprint defense (AnalyserNode frequency/time-domain noise) ---
	if (window.AnalyserNode) {
		['getByteFrequencyData','getFloatFrequencyData','getByteTimeDomainData','getFloatTimeDomainData'].forEach(function(method) {
			var orig = AnalyserNode.prototype[method];
			AnalyserNode.prototype[method] = function(array) {
				orig.call(this, array);
				var rng = _canvasSeed ^ method.length;
				var isByte = method.indexOf('Byte') !== -1;
				for (var i = 0; i < Math.min(array.length, 10); i++) {
					rng = (rng * 16807 + 0) % 2147483647;
					if (isByte) { array[i] = Math.max(0, Math.min(255, array[i] + (rng % 3) - 1)); }
					else { array[i] = array[i] + ((rng % 100) / 100000000000); }
				}
			};
			_overriddenFuncs.add(AnalyserNode.prototype[method]);
		});
	}

	// --- Client rects / font measurement defense (deterministic micro-noise) ---
	var _origGetBCR = Element.prototype.getBoundingClientRect;
	Element.prototype.getBoundingClientRect = function() {
		var rect = _origGetBCR.call(this);
		var hash = _canvasSeed;
		var tag = this.tagName || '';
		for (var ci = 0; ci < tag.length; ci++) { hash = ((hash << 5) - hash + tag.charCodeAt(ci)) | 0; }
		var n = ((hash % 200) - 100) / 100000000;
		return new DOMRect(rect.x + n, rect.y + n, rect.width + n, rect.height + n);
	};
	_overriddenFuncs.add(Element.prototype.getBoundingClientRect);
`
}

// buildRealFingerprintStealthScript generates a stealth JS script using all real fingerprint values.
// This is used when the experimental fingerprint toggle is enabled.
func buildRealFingerprintStealthScript(fp *RealFingerprint) string {
	chromeVersion := extractChromeVersion(fp.Navigator.UserAgent)
	chromeFullVersion := extractChromeFullVersion(fp.Navigator.UserAgent)

	// Build languages array
	langsJSON := `['en-US', 'en']`
	if len(fp.Navigator.Languages) > 0 {
		parts := make([]string, len(fp.Navigator.Languages))
		for i, l := range fp.Navigator.Languages {
			parts[i] = fmt.Sprintf("'%s'", l)
		}
		langsJSON = fmt.Sprintf("[%s]", strings.Join(parts, ", "))
	}

	// Battery dischargingTime: if charging, use Infinity; otherwise a finite value
	dischargingTime := "Infinity"
	if !fp.Battery.Charging {
		dischargingTime = "10000"
	}
	chargingStr := "true"
	if !fp.Battery.Charging {
		chargingStr = "false"
	}

	// Derive consistent OS signals from navigator.platform
	uadPlatform := "Windows"
	uadArchitecture := "x86"
	uadPlatformVersion := "15.0.0"
	if fp.Navigator.Platform == "MacIntel" {
		uadPlatform = "macOS"
		uadArchitecture = "arm"
		uadPlatformVersion = "14.5.0"
	} else if strings.Contains(fp.Navigator.Platform, "Linux") {
		uadPlatform = "Linux"
		uadPlatformVersion = "6.1.0"
	}

	preamble := stealthPreambleJS()
	postamble := stealthPostambleJS()

	body := fmt.Sprintf(`
		// Remove webdriver entirely so 'webdriver' in navigator === false
		// First make it configurable (if it exists), then delete from both prototype and instance
		try {
			var navProto = Object.getPrototypeOf(navigator);
			if (Object.getOwnPropertyDescriptor(navProto, 'webdriver')) {
				Object.defineProperty(navProto, 'webdriver', { get: () => undefined, configurable: true });
				delete navProto.webdriver;
			}
		} catch(e) {}
		try {
			if (Object.getOwnPropertyDescriptor(navigator, 'webdriver')) {
				Object.defineProperty(navigator, 'webdriver', { get: () => undefined, configurable: true });
				delete navigator.webdriver;
			}
		} catch(e) {}
		_protectProp(navigator, 'webdriver');

		var _canvasSeed = Math.floor(Math.random() * 2147483647);

		Object.defineProperty(navigator, 'platform', { get: () => '%s' });
		_protectProp(navigator, 'platform');
		Object.defineProperty(navigator, 'vendor', { get: () => '%s' });
		_protectProp(navigator, 'vendor');
		Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => %d });
		_protectProp(navigator, 'hardwareConcurrency');
		Object.defineProperty(navigator, 'deviceMemory', { get: () => %d });
		_protectProp(navigator, 'deviceMemory');
		Object.defineProperty(navigator, 'maxTouchPoints', { get: () => %d });
		_protectProp(navigator, 'maxTouchPoints');
		Object.defineProperty(navigator, 'languages', { get: () => %s });
		_protectProp(navigator, 'languages');
		Object.defineProperty(navigator, 'productSub', { get: () => '%s' });
		_protectProp(navigator, 'productSub');

		Object.defineProperty(navigator, 'pdfViewerEnabled', { get: () => true });
		_protectProp(navigator, 'pdfViewerEnabled');
		Object.defineProperty(navigator, 'cookieEnabled', { get: () => true });
		_protectProp(navigator, 'cookieEnabled');

		Object.defineProperty(navigator, 'connection', {
			get: function() {
				var conn = {
					downlink: 10, effectiveType: '4g', rtt: 50, saveData: false,
					onchange: null, addEventListener: function(){}, removeEventListener: function(){}
				};
				return conn;
			}
		});
		_protectProp(navigator, 'connection');

		Object.defineProperty(navigator, 'userAgentData', {
			get: () => ({
				brands: [
					{ brand: 'Chromium', version: '%s' },
					{ brand: 'Not/A)Brand', version: '8' },
					{ brand: 'Google Chrome', version: '%s' }
				],
				mobile: false,
				platform: '%s',
				getHighEntropyValues: function(hints) {
					return Promise.resolve({
						architecture: '%s', bitness: '64',
						brands: this.brands, mobile: false, model: '',
						platform: '%s', platformVersion: '%s',
						uaFullVersion: '%s',
						fullVersionList: [
							{ brand: 'Chromium', version: '%s' },
							{ brand: 'Not/A)Brand', version: '8.0.0.0' },
							{ brand: 'Google Chrome', version: '%s' }
						]
					});
				},
				toJSON: function() { return { brands: this.brands, mobile: false, platform: '%s' }; }
			})
		});
		_protectProp(navigator, 'userAgentData');

		Object.defineProperty(navigator, 'appVersion', {
			get: () => '%s'
		});
		_protectProp(navigator, 'appVersion');

		Object.defineProperty(window, 'devicePixelRatio', { get: () => %g });
		_protectProp(window, 'devicePixelRatio');

		Object.defineProperty(navigator, 'plugins', {
			get: () => {
				var p = [
					{ name: 'PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Chrome PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Chromium PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Microsoft Edge PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'WebKit built-in PDF', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 }
				];
				p.refresh = function() {};
				return p;
			}
		});
		_protectProp(navigator, 'plugins');

		Object.defineProperty(navigator, 'mimeTypes', {
			get: () => {
				var mt = [
					{ type: 'application/pdf', suffixes: 'pdf', description: 'Portable Document Format', enabledPlugin: null },
					{ type: 'text/pdf', suffixes: 'pdf', description: 'Portable Document Format', enabledPlugin: null }
				];
				mt.length = 2;
				mt.item = function(i) { return mt[i]; };
				mt.namedItem = function(name) { for (var j=0;j<mt.length;j++) { if(mt[j].type===name) return mt[j]; } return null; };
				return mt;
			}
		});
		_protectProp(navigator, 'mimeTypes');

		var origGetParam = WebGLRenderingContext.prototype.getParameter;
		WebGLRenderingContext.prototype.getParameter = function(param) {
			if (param === 37445) return '%s';
			if (param === 37446) return '%s';
			if (param === 7936) return 'WebKit';
			if (param === 7937) return 'WebKit WebGL';
			return origGetParam.call(this, param);
		};
		_overriddenFuncs.add(WebGLRenderingContext.prototype.getParameter);
		if (typeof WebGL2RenderingContext !== 'undefined') {
			var origGetParam2 = WebGL2RenderingContext.prototype.getParameter;
			WebGL2RenderingContext.prototype.getParameter = function(param) {
				if (param === 37445) return '%s';
				if (param === 37446) return '%s';
				if (param === 7936) return 'WebKit';
				if (param === 7937) return 'WebKit WebGL';
				return origGetParam2.call(this, param);
			};
			_overriddenFuncs.add(WebGL2RenderingContext.prototype.getParameter);
		}

		var origGetExtension = WebGLRenderingContext.prototype.getExtension;
		WebGLRenderingContext.prototype.getExtension = function(name) {
			var ext = origGetExtension.call(this, name);
			if (name === 'WEBGL_debug_renderer_info' && !ext) {
				return { UNMASKED_VENDOR_WEBGL: 37445, UNMASKED_RENDERER_WEBGL: 37446 };
			}
			return ext;
		};
		_overriddenFuncs.add(WebGLRenderingContext.prototype.getExtension);
		if (typeof WebGL2RenderingContext !== 'undefined') {
			var origGetExtension2 = WebGL2RenderingContext.prototype.getExtension;
			WebGL2RenderingContext.prototype.getExtension = function(name) {
				var ext = origGetExtension2.call(this, name);
				if (name === 'WEBGL_debug_renderer_info' && !ext) {
					return { UNMASKED_VENDOR_WEBGL: 37445, UNMASKED_RENDERER_WEBGL: 37446 };
				}
				return ext;
			};
			_overriddenFuncs.add(WebGL2RenderingContext.prototype.getExtension);
		}

		Object.defineProperty(screen, 'width', { get: () => %d });
		_protectProp(screen, 'width');
		Object.defineProperty(screen, 'height', { get: () => %d });
		_protectProp(screen, 'height');
		Object.defineProperty(screen, 'availWidth', { get: () => %d });
		_protectProp(screen, 'availWidth');
		Object.defineProperty(screen, 'availHeight', { get: () => %d });
		_protectProp(screen, 'availHeight');
		Object.defineProperty(screen, 'colorDepth', { get: () => %d });
		_protectProp(screen, 'colorDepth');
		Object.defineProperty(screen, 'pixelDepth', { get: () => %d });
		_protectProp(screen, 'pixelDepth');

		Object.defineProperty(screen, 'availLeft', { get: () => 0 });
		_protectProp(screen, 'availLeft');
		Object.defineProperty(screen, 'availTop', { get: () => 0 });
		_protectProp(screen, 'availTop');
		Object.defineProperty(screen, 'orientation', {
			get: () => ({ type: 'landscape-primary', angle: 0, onchange: null,
				addEventListener: function(){}, removeEventListener: function(){},
				lock: function(){ return Promise.resolve(); }, unlock: function(){} })
		});
		_protectProp(screen, 'orientation');

		Object.defineProperty(window, 'innerWidth', { get: () => %d });
		_protectProp(window, 'innerWidth');
		Object.defineProperty(window, 'innerHeight', { get: () => %d });
		_protectProp(window, 'innerHeight');
		Object.defineProperty(window, 'outerWidth', { get: () => %d });
		_protectProp(window, 'outerWidth');
		Object.defineProperty(window, 'outerHeight', { get: () => %d });
		_protectProp(window, 'outerHeight');

		if (window.visualViewport) {
			Object.defineProperty(window, 'visualViewport', {
				get: function() {
					return { width: %d, height: %d, offsetLeft: 0, offsetTop: 0,
						pageLeft: 0, pageTop: 0, scale: 1,
						addEventListener: function(){}, removeEventListener: function(){} };
				}
			});
			_protectProp(window, 'visualViewport');
		}

		if (window.Notification && Notification.permission === 'denied') {
			Object.defineProperty(Notification, 'permission', { get: () => 'default' });
		}

		if (navigator.getBattery) {
			navigator.getBattery = function getBattery() {
				return Promise.resolve({
					charging: %s, chargingTime: %g, dischargingTime: %s, level: %g,
					addEventListener: function() {}, removeEventListener: function() {}
				});
			};
			_overriddenFuncs.add(navigator.getBattery);
		}

		var origGetChannelData = AudioBuffer.prototype.getChannelData;
		AudioBuffer.prototype.getChannelData = function(channel) {
			var data = origGetChannelData.call(this, channel);
			if (data.length > 0) {
				var rng = (_canvasSeed ^ (channel * 7919)) | 0;
				for (var i = 0; i < Math.min(data.length, 10); i++) {
					rng = (rng * 16807 + 0) %% 2147483647;
					data[i] = data[i] + ((rng %% 100) / 100000000000 - 0.00000000005);
				}
			}
			return data;
		};
		_overriddenFuncs.add(AudioBuffer.prototype.getChannelData);

		var origToDataURL = HTMLCanvasElement.prototype.toDataURL;
		var _canvasCache = new WeakMap();
		HTMLCanvasElement.prototype.toDataURL = function() {
			var orig = origToDataURL.apply(this, arguments);
			if (!orig || orig.length < 100) return orig;
			var hash = 0;
			for (var i = 0; i < orig.length; i++) {
				hash = ((hash << 5) - hash + orig.charCodeAt(i)) | 0;
			}
			hash = (hash ^ _canvasSeed) | 0;
			var cached = _canvasCache.get(this);
			if (cached && cached.origHash === hash) return cached.result;
			var commaIdx = orig.indexOf(',');
			if (commaIdx === -1) return orig;
			var header = orig.substring(0, commaIdx + 1);
			var body = orig.substring(commaIdx + 1);
			var chars = body.split('');
			var b64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
			var rng = Math.abs(hash);
			for (var k = 0; k < 4; k++) {
				rng = (rng * 16807 + 0) %% 2147483647;
				var idx = (rng %% (chars.length - 2)) + 1;
				if (b64.indexOf(chars[idx]) !== -1) {
					rng = (rng * 16807 + 0) %% 2147483647;
					chars[idx] = b64[rng %% 64];
				}
			}
			var result = header + chars.join('');
			_canvasCache.set(this, { origHash: hash, result: result });
			return result;
		};
		_overriddenFuncs.add(HTMLCanvasElement.prototype.toDataURL);

		var origToBlob = HTMLCanvasElement.prototype.toBlob;
		HTMLCanvasElement.prototype.toBlob = function(callback, type, quality) {
			var dataURL = this.toDataURL(type || 'image/png', quality);
			var parts = dataURL.split(',');
			var byteStr = atob(parts[1]);
			var n = byteStr.length;
			var u8 = new Uint8Array(n);
			for (var i = 0; i < n; i++) u8[i] = byteStr.charCodeAt(i);
			var mime = (parts[0].match(/:(.*?);/) || ['','image/png'])[1];
			callback(new Blob([u8], {type: mime}));
		};
		_overriddenFuncs.add(HTMLCanvasElement.prototype.toBlob);

		var origMeasureText = CanvasRenderingContext2D.prototype.measureText;
		CanvasRenderingContext2D.prototype.measureText = function(text) {
			var m = origMeasureText.call(this, text);
			var hash = 0;
			for (var j = 0; j < text.length; j++) { hash = ((hash << 5) - hash + text.charCodeAt(j)) | 0; }
			var noise = (((hash ^ _canvasSeed) %% 1000) / 10000000000);
			return new Proxy(m, {
				get: function(t, p) {
					if (p === 'width') return t.width + noise;
					var v = t[p]; return typeof v === 'function' ? v.bind(t) : v;
				}
			});
		};
		_overriddenFuncs.add(CanvasRenderingContext2D.prototype.measureText);

		if (window.RTCPeerConnection) { window.RTCPeerConnection = undefined; }
		if (window.webkitRTCPeerConnection) { window.webkitRTCPeerConnection = undefined; }

		var origPerfNow = performance.now;
		performance.now = function now() {
			return origPerfNow.call(performance);
		};
		_overriddenFuncs.add(performance.now);

		if (navigator.usb) {
			Object.defineProperty(navigator, 'usb', {
				get: () => ({ getDevices: () => Promise.resolve([]) })
			});
			_protectProp(navigator, 'usb');
		}

		if (navigator.clipboard) {
			Object.defineProperty(navigator, 'clipboard', {
				get: () => ({
					read: () => Promise.resolve([]),
					readText: () => Promise.resolve(''),
					write: () => Promise.resolve(),
					writeText: () => Promise.resolve()
				})
			});
			_protectProp(navigator, 'clipboard');
		}`,
		// Navigator properties
		fp.Navigator.Platform,
		fp.Navigator.Vendor,
		fp.Navigator.HardwareConcurrency,
		fp.Navigator.DeviceMemory,
		fp.Navigator.MaxTouchPoints,
		langsJSON,
		fp.Navigator.ProductSub,
		// userAgentData brands
		chromeVersion,
		chromeVersion,
		// userAgentData platform/architecture/platformVersion
		uadPlatform,
		uadArchitecture,
		uadPlatform,
		uadPlatformVersion,
		chromeFullVersion,
		chromeFullVersion,
		chromeFullVersion,
		uadPlatform,
		// appVersion
		fp.Navigator.AppVersion,
		// devicePixelRatio
		fp.Window.DevicePixelRatio,
		// WebGL
		fp.GPU.Vendor,
		fp.GPU.Renderer,
		fp.GPU.Vendor,
		fp.GPU.Renderer,
		// Screen
		fp.Screen.Width,
		fp.Screen.Height,
		fp.Screen.AvailWidth,
		fp.Screen.AvailHeight,
		fp.Screen.ColorDepth,
		fp.Screen.PixelDepth,
		// Window dimensions
		fp.Window.InnerWidth,
		fp.Window.InnerHeight,
		fp.Window.OuterWidth,
		fp.Window.OuterHeight,
		// visualViewport
		fp.Window.InnerWidth,
		fp.Window.InnerHeight,
		// Battery
		chargingStr,
		fp.Battery.ChargingTime,
		dischargingTime,
		fp.Battery.Level,
	)

	return "(function(){" + preamble + body + postamble + "})();"
}

// Deprecated: buildRealFingerprintStealthScriptEval is no longer needed.
// login_harvester.go now uses MustEvalOnNewDocument + buildRealFingerprintStealthScript.
// Kept for backwards compatibility but delegates to the IIFE variant.
func buildRealFingerprintStealthScriptEval(fp *RealFingerprint) string {
	return buildRealFingerprintStealthScript(fp)
}

// buildDefaultStealthScript generates a default stealth JS script using randomized fingerprint values.
// This is the single source of truth for the default (non-real-fingerprint) stealth script,
// used by otp_browser.go, login_harvester.go, and stealth_test_browser.go.
//
// If actualUA is non-empty, navigatorPlatform and chromeVersion are derived from it.
// If actualUA is empty, defaults to Win32 / Chrome 135.
func buildDefaultStealthScript(windowID int, actualUA string) (script string, screenW, screenH, cores, mem int) {
	screenW, screenH, cores, mem = randomizeFingerprint(windowID)

	navigatorPlatform := "Win32"
	chromeVersion := "135"
	chromeFullVersion := "135.0.0.0"

	if actualUA != "" {
		if strings.Contains(actualUA, "Macintosh") {
			navigatorPlatform = "MacIntel"
		} else if strings.Contains(actualUA, "Linux") {
			navigatorPlatform = "Linux x86_64"
		}
		chromeVersion = extractChromeVersion(actualUA)
		chromeFullVersion = extractChromeFullVersion(actualUA)
	}

	// Derive consistent OS signals from navigator.platform
	uadPlatform := "Windows"
	uadArchitecture := "x86"
	uadPlatformVersion := "15.0.0"
	appVersionStr := fmt.Sprintf("5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36", chromeFullVersion)

	if navigatorPlatform == "MacIntel" {
		uadPlatform = "macOS"
		uadArchitecture = "arm"
		uadPlatformVersion = "14.5.0"
		appVersionStr = fmt.Sprintf("5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36", chromeFullVersion)
	} else if navigatorPlatform == "Linux x86_64" {
		uadPlatform = "Linux"
		uadPlatformVersion = "6.1.0"
		appVersionStr = fmt.Sprintf("5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36", chromeFullVersion)
	}

	preamble := stealthPreambleJS()
	postamble := stealthPostambleJS()

	body := fmt.Sprintf(`
		// Remove webdriver entirely so 'webdriver' in navigator === false
		// First make it configurable (if it exists), then delete from both prototype and instance
		try {
			var navProto = Object.getPrototypeOf(navigator);
			if (Object.getOwnPropertyDescriptor(navProto, 'webdriver')) {
				Object.defineProperty(navProto, 'webdriver', { get: () => undefined, configurable: true });
				delete navProto.webdriver;
			}
		} catch(e) {}
		try {
			if (Object.getOwnPropertyDescriptor(navigator, 'webdriver')) {
				Object.defineProperty(navigator, 'webdriver', { get: () => undefined, configurable: true });
				delete navigator.webdriver;
			}
		} catch(e) {}
		_protectProp(navigator, 'webdriver');

		var _canvasSeed = Math.floor(Math.random() * 2147483647);

		Object.defineProperty(navigator, 'platform', { get: () => '%s' });
		_protectProp(navigator, 'platform');
		Object.defineProperty(navigator, 'vendor', { get: () => 'Google Inc.' });
		_protectProp(navigator, 'vendor');
		Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => %d });
		_protectProp(navigator, 'hardwareConcurrency');
		Object.defineProperty(navigator, 'deviceMemory', { get: () => %d });
		_protectProp(navigator, 'deviceMemory');
		Object.defineProperty(navigator, 'maxTouchPoints', { get: () => 0 });
		_protectProp(navigator, 'maxTouchPoints');
		Object.defineProperty(navigator, 'languages', { get: () => ['en-US', 'en'] });
		_protectProp(navigator, 'languages');

		Object.defineProperty(navigator, 'pdfViewerEnabled', { get: () => true });
		_protectProp(navigator, 'pdfViewerEnabled');
		Object.defineProperty(navigator, 'cookieEnabled', { get: () => true });
		_protectProp(navigator, 'cookieEnabled');

		Object.defineProperty(navigator, 'connection', {
			get: function() {
				var conn = {
					downlink: 10, effectiveType: '4g', rtt: 50, saveData: false,
					onchange: null, addEventListener: function(){}, removeEventListener: function(){}
				};
				return conn;
			}
		});
		_protectProp(navigator, 'connection');

		Object.defineProperty(navigator, 'userAgentData', {
			get: () => ({
				brands: [
					{ brand: 'Chromium', version: '%s' },
					{ brand: 'Not/A)Brand', version: '8' },
					{ brand: 'Google Chrome', version: '%s' }
				],
				mobile: false,
				platform: '%s',
				getHighEntropyValues: function(hints) {
					return Promise.resolve({
						architecture: '%s', bitness: '64',
						brands: this.brands, mobile: false, model: '',
						platform: '%s', platformVersion: '%s',
						uaFullVersion: '%s',
						fullVersionList: [
							{ brand: 'Chromium', version: '%s' },
							{ brand: 'Not/A)Brand', version: '8.0.0.0' },
							{ brand: 'Google Chrome', version: '%s' }
						]
					});
				},
				toJSON: function() { return { brands: this.brands, mobile: false, platform: '%s' }; }
			})
		});
		_protectProp(navigator, 'userAgentData');

		Object.defineProperty(navigator, 'appVersion', {
			get: () => '%s'
		});
		_protectProp(navigator, 'appVersion');

		Object.defineProperty(window, 'devicePixelRatio', { get: () => 1 });
		_protectProp(window, 'devicePixelRatio');

		Object.defineProperty(navigator, 'plugins', {
			get: () => {
				var p = [
					{ name: 'PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Chrome PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Chromium PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'Microsoft Edge PDF Viewer', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 },
					{ name: 'WebKit built-in PDF', filename: 'internal-pdf-viewer', description: 'Portable Document Format', length: 1 }
				];
				p.refresh = function() {};
				return p;
			}
		});
		_protectProp(navigator, 'plugins');

		Object.defineProperty(navigator, 'mimeTypes', {
			get: () => {
				var mt = [
					{ type: 'application/pdf', suffixes: 'pdf', description: 'Portable Document Format', enabledPlugin: null },
					{ type: 'text/pdf', suffixes: 'pdf', description: 'Portable Document Format', enabledPlugin: null }
				];
				mt.length = 2;
				mt.item = function(i) { return mt[i]; };
				mt.namedItem = function(name) { for (var j=0;j<mt.length;j++) { if(mt[j].type===name) return mt[j]; } return null; };
				return mt;
			}
		});
		_protectProp(navigator, 'mimeTypes');

		var origGetParam = WebGLRenderingContext.prototype.getParameter;
		WebGLRenderingContext.prototype.getParameter = function(param) {
			if (param === 37445) return 'Google Inc. (Intel)';
			if (param === 37446) return 'ANGLE (Intel, Intel(R) UHD Graphics 630 (CFL GT2), OpenGL 4.5)';
			if (param === 7936) return 'WebKit';
			if (param === 7937) return 'WebKit WebGL';
			return origGetParam.call(this, param);
		};
		_overriddenFuncs.add(WebGLRenderingContext.prototype.getParameter);
		if (typeof WebGL2RenderingContext !== 'undefined') {
			var origGetParam2 = WebGL2RenderingContext.prototype.getParameter;
			WebGL2RenderingContext.prototype.getParameter = function(param) {
				if (param === 37445) return 'Google Inc. (Intel)';
				if (param === 37446) return 'ANGLE (Intel, Intel(R) UHD Graphics 630 (CFL GT2), OpenGL 4.5)';
				if (param === 7936) return 'WebKit';
				if (param === 7937) return 'WebKit WebGL';
				return origGetParam2.call(this, param);
			};
			_overriddenFuncs.add(WebGL2RenderingContext.prototype.getParameter);
		}

		var origGetExtension = WebGLRenderingContext.prototype.getExtension;
		WebGLRenderingContext.prototype.getExtension = function(name) {
			var ext = origGetExtension.call(this, name);
			if (name === 'WEBGL_debug_renderer_info' && !ext) {
				return { UNMASKED_VENDOR_WEBGL: 37445, UNMASKED_RENDERER_WEBGL: 37446 };
			}
			return ext;
		};
		_overriddenFuncs.add(WebGLRenderingContext.prototype.getExtension);
		if (typeof WebGL2RenderingContext !== 'undefined') {
			var origGetExtension2 = WebGL2RenderingContext.prototype.getExtension;
			WebGL2RenderingContext.prototype.getExtension = function(name) {
				var ext = origGetExtension2.call(this, name);
				if (name === 'WEBGL_debug_renderer_info' && !ext) {
					return { UNMASKED_VENDOR_WEBGL: 37445, UNMASKED_RENDERER_WEBGL: 37446 };
				}
				return ext;
			};
			_overriddenFuncs.add(WebGL2RenderingContext.prototype.getExtension);
		}

		Object.defineProperty(screen, 'width', { get: () => %d });
		_protectProp(screen, 'width');
		Object.defineProperty(screen, 'height', { get: () => %d });
		_protectProp(screen, 'height');
		Object.defineProperty(screen, 'availWidth', { get: () => %d });
		_protectProp(screen, 'availWidth');
		Object.defineProperty(screen, 'availHeight', { get: () => %d });
		_protectProp(screen, 'availHeight');
		Object.defineProperty(screen, 'colorDepth', { get: () => 24 });
		_protectProp(screen, 'colorDepth');
		Object.defineProperty(screen, 'pixelDepth', { get: () => 24 });
		_protectProp(screen, 'pixelDepth');

		Object.defineProperty(screen, 'availLeft', { get: () => 0 });
		_protectProp(screen, 'availLeft');
		Object.defineProperty(screen, 'availTop', { get: () => 0 });
		_protectProp(screen, 'availTop');
		Object.defineProperty(screen, 'orientation', {
			get: () => ({ type: 'landscape-primary', angle: 0, onchange: null,
				addEventListener: function(){}, removeEventListener: function(){},
				lock: function(){ return Promise.resolve(); }, unlock: function(){} })
		});
		_protectProp(screen, 'orientation');

		Object.defineProperty(window, 'innerWidth', { get: () => %d });
		_protectProp(window, 'innerWidth');
		Object.defineProperty(window, 'innerHeight', { get: () => %d });
		_protectProp(window, 'innerHeight');
		Object.defineProperty(window, 'outerWidth', { get: () => %d });
		_protectProp(window, 'outerWidth');
		Object.defineProperty(window, 'outerHeight', { get: () => %d });
		_protectProp(window, 'outerHeight');

		if (window.visualViewport) {
			Object.defineProperty(window, 'visualViewport', {
				get: function() {
					return { width: %d, height: %d, offsetLeft: 0, offsetTop: 0,
						pageLeft: 0, pageTop: 0, scale: 1,
						addEventListener: function(){}, removeEventListener: function(){} };
				}
			});
			_protectProp(window, 'visualViewport');
		}

		if (window.Notification && Notification.permission === 'denied') {
			Object.defineProperty(Notification, 'permission', { get: () => 'default' });
		}

		if (navigator.getBattery) {
			navigator.getBattery = function getBattery() {
				return Promise.resolve({
					charging: true, chargingTime: 0, dischargingTime: Infinity, level: 1.0,
					addEventListener: function() {}, removeEventListener: function() {}
				});
			};
			_overriddenFuncs.add(navigator.getBattery);
		}

		var origGetChannelData = AudioBuffer.prototype.getChannelData;
		AudioBuffer.prototype.getChannelData = function(channel) {
			var data = origGetChannelData.call(this, channel);
			if (data.length > 0) {
				var rng = (_canvasSeed ^ (channel * 7919)) | 0;
				for (var i = 0; i < Math.min(data.length, 10); i++) {
					rng = (rng * 16807 + 0) %% 2147483647;
					data[i] = data[i] + ((rng %% 100) / 100000000000 - 0.00000000005);
				}
			}
			return data;
		};
		_overriddenFuncs.add(AudioBuffer.prototype.getChannelData);

		var origToDataURL = HTMLCanvasElement.prototype.toDataURL;
		var _canvasCache = new WeakMap();
		HTMLCanvasElement.prototype.toDataURL = function() {
			var orig = origToDataURL.apply(this, arguments);
			if (!orig || orig.length < 100) return orig;
			var hash = 0;
			for (var i = 0; i < orig.length; i++) {
				hash = ((hash << 5) - hash + orig.charCodeAt(i)) | 0;
			}
			hash = (hash ^ _canvasSeed) | 0;
			var cached = _canvasCache.get(this);
			if (cached && cached.origHash === hash) return cached.result;
			var commaIdx = orig.indexOf(',');
			if (commaIdx === -1) return orig;
			var header = orig.substring(0, commaIdx + 1);
			var body = orig.substring(commaIdx + 1);
			var chars = body.split('');
			var b64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
			var rng = Math.abs(hash);
			for (var k = 0; k < 4; k++) {
				rng = (rng * 16807 + 0) %% 2147483647;
				var idx = (rng %% (chars.length - 2)) + 1;
				if (b64.indexOf(chars[idx]) !== -1) {
					rng = (rng * 16807 + 0) %% 2147483647;
					chars[idx] = b64[rng %% 64];
				}
			}
			var result = header + chars.join('');
			_canvasCache.set(this, { origHash: hash, result: result });
			return result;
		};
		_overriddenFuncs.add(HTMLCanvasElement.prototype.toDataURL);

		var origToBlob = HTMLCanvasElement.prototype.toBlob;
		HTMLCanvasElement.prototype.toBlob = function(callback, type, quality) {
			var dataURL = this.toDataURL(type || 'image/png', quality);
			var parts = dataURL.split(',');
			var byteStr = atob(parts[1]);
			var n = byteStr.length;
			var u8 = new Uint8Array(n);
			for (var i = 0; i < n; i++) u8[i] = byteStr.charCodeAt(i);
			var mime = (parts[0].match(/:(.*?);/) || ['','image/png'])[1];
			callback(new Blob([u8], {type: mime}));
		};
		_overriddenFuncs.add(HTMLCanvasElement.prototype.toBlob);

		var origMeasureText = CanvasRenderingContext2D.prototype.measureText;
		CanvasRenderingContext2D.prototype.measureText = function(text) {
			var m = origMeasureText.call(this, text);
			var hash = 0;
			for (var j = 0; j < text.length; j++) { hash = ((hash << 5) - hash + text.charCodeAt(j)) | 0; }
			var noise = (((hash ^ _canvasSeed) %% 1000) / 10000000000);
			return new Proxy(m, {
				get: function(t, p) {
					if (p === 'width') return t.width + noise;
					var v = t[p]; return typeof v === 'function' ? v.bind(t) : v;
				}
			});
		};
		_overriddenFuncs.add(CanvasRenderingContext2D.prototype.measureText);

		if (window.RTCPeerConnection) { window.RTCPeerConnection = undefined; }
		if (window.webkitRTCPeerConnection) { window.webkitRTCPeerConnection = undefined; }

		var origPerfNow = performance.now;
		performance.now = function now() {
			return origPerfNow.call(performance);
		};
		_overriddenFuncs.add(performance.now);

		if (navigator.usb) {
			Object.defineProperty(navigator, 'usb', {
				get: () => ({ getDevices: () => Promise.resolve([]) })
			});
			_protectProp(navigator, 'usb');
		}

		if (navigator.clipboard) {
			Object.defineProperty(navigator, 'clipboard', {
				get: () => ({
					read: () => Promise.resolve([]),
					readText: () => Promise.resolve(''),
					write: () => Promise.resolve(),
					writeText: () => Promise.resolve()
				})
			});
			_protectProp(navigator, 'clipboard');
		}`,
		// Navigator
		navigatorPlatform, cores, mem,
		// userAgentData brands
		chromeVersion, chromeVersion,
		// userAgentData platform/architecture/platformVersion
		uadPlatform, uadArchitecture, uadPlatform, uadPlatformVersion,
		chromeFullVersion, chromeFullVersion, chromeFullVersion,
		uadPlatform,
		// appVersion
		appVersionStr,
		// Screen
		screenW, screenH, screenW, screenH-48,
		// Window
		screenW, screenH-120, screenW, screenH-48,
		// visualViewport
		screenW, screenH-120)

	script = "(function(){" + preamble + body + postamble + "})();"
	return
}
