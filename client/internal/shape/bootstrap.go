package shape

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

const bootUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"
const bootURL = "https://assets.targetimg1.com/ssx/ssx.mod.js?async"

var reSeedURL = regexp.MustCompile(`u="(https://[^"]+)"`)
var reNonce = regexp.MustCompile(`\|\|"([A-Za-z0-9+/=_\-]{20,40})"`)

// Bootstrap holds the raw JS content needed by the sidecar to generate Shape headers.
type Bootstrap struct {
	BootText   string
	SeedJsText string
	Nonce      string
}

var (
	bootCacheMu sync.Mutex
	bootCached  *Bootstrap
	bootExpiry  time.Time
)

// Fetch retrieves ssx.mod.js and the seed JS from Target's CDN.
// Always uses a direct (no proxy) connection — CDN content is public and
// identical regardless of IP; routing through residential proxies causes
// 503/504 timeouts that waste shape retry slots.
// Results are cached for 30 minutes since the CDN files change infrequently.
func Fetch(ctx context.Context, _ string) (*Bootstrap, error) {
	bootCacheMu.Lock()
	if bootCached != nil && time.Now().Before(bootExpiry) {
		b := bootCached
		bootCacheMu.Unlock()
		return b, nil
	}
	bootCacheMu.Unlock()

	opts := []tls_client.HttpClientOption{
		tls_client.WithClientProfile(profiles.Chrome_133),
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
	}
	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, fmt.Errorf("create bootstrap client: %w", err)
	}

	bootText, err := getURL(ctx, client, bootURL)
	if err != nil {
		return nil, fmt.Errorf("fetch ssx.mod.js: %w", err)
	}

	seedMatch := reSeedURL.FindStringSubmatch(bootText)
	if len(seedMatch) < 2 {
		return nil, fmt.Errorf("seed URL not found in bootstrap")
	}

	var nonce string
	if m := reNonce.FindStringSubmatch(bootText); len(m) >= 2 {
		nonce = m[1]
	}

	seedText, err := getURL(ctx, client, seedMatch[1])
	if err != nil {
		return nil, fmt.Errorf("fetch seed JS: %w", err)
	}

	result := &Bootstrap{
		BootText:   bootText,
		SeedJsText: seedText,
		Nonce:      nonce,
	}

	bootCacheMu.Lock()
	bootCached = result
	bootExpiry = time.Now().Add(30 * time.Minute)
	bootCacheMu.Unlock()

	return result, nil
}

func getURL(ctx context.Context, client tls_client.HttpClient, url string) (string, error) {
	req, err := fhttp.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", bootUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", "https://www.target.com/")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}
