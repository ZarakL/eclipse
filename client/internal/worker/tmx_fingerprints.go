package worker

import (
	"math/rand"

	"github.com/bogdanfinn/tls-client/profiles"
)

type tmxProfile struct {
	UserAgent  string
	TLSProfile profiles.ClientProfile
	SecChUa    string // sec-ch-ua header value matching this Chrome version
	Platform   string // "Windows" or "macOS"
}

// tmxProfiles is a static pool of browser UA + matching TLS fingerprint pairs.
// Each concurrent task picks one at random so TMX sees distinct JA3/JA4 hashes
// and UA strings per session instead of all tasks sharing the same identity.
var tmxProfiles = []tmxProfile{
	// Chrome 146 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "Windows"},
	// Chrome 146 — Mac Sonoma
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 146 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 146 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36", profiles.Chrome_146, `"Chromium";v="146", "Google Chrome";v="146", "Not_A Brand";v="24"`, "macOS"},

	// Chrome 144 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "Windows"},
	// Chrome 144 — Mac Sonoma
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 144 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 144 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/144.0.0.0 Safari/537.36", profiles.Chrome_144, `"Chromium";v="144", "Google Chrome";v="144", "Not_A Brand";v="24"`, "macOS"},

	// Chrome 133 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "Windows"},
	// Chrome 133 — Mac Sonoma
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 133 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 133 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36", profiles.Chrome_133, `"Chromium";v="133", "Google Chrome";v="133", "Not_A Brand";v="24"`, "macOS"},

	// Chrome 131 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "Windows"},
	// Chrome 131 — Mac Sonoma
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 131 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "macOS"},
	// Chrome 131 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", profiles.Chrome_131, `"Chromium";v="131", "Google Chrome";v="131", "Not_A Brand";v="24"`, "macOS"},

	// Chrome 124 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", profiles.Chrome_124, `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`, "Windows"},
	// Chrome 124 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", profiles.Chrome_124, `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`, "macOS"},
	// Chrome 124 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36", profiles.Chrome_124, `"Chromium";v="124", "Google Chrome";v="124", "Not_A Brand";v="99"`, "macOS"},

	// Chrome 120 — Windows
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", profiles.Chrome_120, `"Chromium";v="120", "Google Chrome";v="120", "Not_A Brand";v="99"`, "Windows"},
	// Chrome 120 — Mac Ventura
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_5_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", profiles.Chrome_120, `"Chromium";v="120", "Google Chrome";v="120", "Not_A Brand";v="99"`, "macOS"},
	// Chrome 120 — Mac Catalina
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", profiles.Chrome_120, `"Chromium";v="120", "Google Chrome";v="120", "Not_A Brand";v="99"`, "macOS"},
}

func pickTMXProfile() tmxProfile {
	return tmxProfiles[rand.Intn(len(tmxProfiles))]
}

// ffShape3Profile is the Firefox 135 TLS+UA profile used when replaying cookies
// harvested by the Shape 3 Camoufox harvester. SecChUa is intentionally empty —
// Firefox does not have UA Client Hints, so the checkout worker skips those
// headers entirely when this profile is active.
var ffShape3Profile = tmxProfile{
	UserAgent:  "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0",
	TLSProfile: profiles.Firefox_147,
	SecChUa:    "", // no UA Client Hints on Firefox — signals skip of sec-ch-ua-* headers
	Platform:   "Windows",
}
