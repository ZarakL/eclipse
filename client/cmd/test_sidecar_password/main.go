// test_sidecar_password runs password logins via the local Shape sidecar and
// reports pass/fail statistics against credential_validations.
//
// Usage (from eclipse-gui/eclipse-gui/):
//
//	go run ./cmd/test_sidecar_password -runs 20 -accounts accounts.txt -proxies proxies.txt
//
// -accounts  path to file with one "email:password" per line
// -proxies   path to file with one "host:port:user:pass" per line
// -runs      total login attempts (default 20)
// -pool      sidecar pool size (default 3)
//
// Accounts file example:
//
//	account@example.com:MyPass123!
//	account@example.com:MyPass456!
//
// Proxies file example (liveproxies.io format):
//
//	b2b-s1.liveproxies.io:10000:lv_us-LV78013218:abc123
//	b2b-s2.liveproxies.io:10000:lv_us-LV78013218:abc123
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"eclipse-gui/internal/login"
	"eclipse-gui/internal/shape"
)

type account struct {
	email, password string
}

func loadAccounts(path string) ([]account, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var accs []account
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		accs = append(accs, account{
			email:    line[:idx],
			password: line[idx+1:],
		})
	}
	return accs, sc.Err()
}

func loadProxies(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var proxies []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		proxies = append(proxies, line)
	}
	return proxies, sc.Err()
}

func main() {
	accountsFile := flag.String("accounts", "accounts.txt", "path to accounts file (email:password per line)")
	proxiesFile := flag.String("proxies", "proxies.txt", "path to proxies file (host:port:user:pass per line)")
	runs := flag.Int("runs", 20, "total login attempts")
	poolSize := flag.Int("pool", 3, "sidecar Chrome pool size")
	flag.Parse()

	accs, err := loadAccounts(*accountsFile)
	if err != nil {
		fmt.Printf("FATAL: load accounts %s: %v\n", *accountsFile, err)
		os.Exit(1)
	}
	if len(accs) == 0 {
		fmt.Printf("FATAL: no accounts found in %s\n", *accountsFile)
		os.Exit(1)
	}

	proxies, err := loadProxies(*proxiesFile)
	if err != nil {
		fmt.Printf("FATAL: load proxies %s: %v\n", *proxiesFile, err)
		os.Exit(1)
	}
	if len(proxies) == 0 {
		fmt.Printf("FATAL: no proxies found in %s\n", *proxiesFile)
		os.Exit(1)
	}

	fmt.Printf("═══ SIDECAR PASSWORD LOGIN TEST ═══\n")
	fmt.Printf("  accounts: %d  proxies: %d  runs: %d  pool: %d\n",
		len(accs), len(proxies), *runs, *poolSize)

	// Start sidecar
	sidecar := shape.New(*poolSize)
	fmt.Printf("\nStarting Shape sidecar (pool=%d)...\n", *poolSize)
	if err := sidecar.Start(); err != nil {
		fmt.Printf("FATAL: sidecar start: %v\n", err)
		os.Exit(1)
	}
	defer sidecar.Stop()
	fmt.Printf("Sidecar ready.\n\n")

	gen := shape.NewSidecarGenerator(sidecar)
	mgr := login.NewRequestLoginManager()

	type result struct {
		email   string
		proxy   string
		outcome string
		elapsed time.Duration
	}

	var results []result
	pass, fail, otp2fa := 0, 0, 0

	for i := 0; i < *runs; i++ {
		acc := accs[i%len(accs)]
		proxy := proxies[i%len(proxies)]

		fmt.Printf("--- Run %d/%d: %s via %s ---\n", i+1, *runs, acc.email, strings.SplitN(proxy, ":", 2)[0])

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		t0 := time.Now()
		loginResult, err := mgr.DoPasswordLogin(
			ctx,
			fmt.Sprintf("sidecar-test-%d", i),
			acc.email,
			acc.password,
			[]string{proxy},
			"", // no CC API key needed in sidecar mode
			gen,
			func(s string) { fmt.Printf("  [status] %s\n", s) },
		)
		elapsed := time.Since(t0)
		cancel()

		var outcome string
		switch {
		case err == login.ErrPasswordNeedsOTP:
			outcome = "2FA_NEEDED"
			otp2fa++
			fmt.Printf("  ✓ 2FA NEEDED — password accepted, OTP required (in %.1fs)\n", elapsed.Seconds())
		case err == nil && loginResult != nil:
			outcome = "PASS"
			pass++
			preview := loginResult.AccessToken
			if len(preview) > 30 {
				preview = preview[:30] + "..."
			}
			fmt.Printf("  ✓ PASS — authenticated in %.1fs (token: %s)\n", elapsed.Seconds(), preview)
		default:
			outcome = "FAIL"
			fail++
			fmt.Printf("  ✗ FAIL in %.1fs: %v\n", elapsed.Seconds(), err)
		}

		results = append(results, result{
			email:   acc.email,
			proxy:   strings.SplitN(proxy, ":", 2)[0],
			outcome: outcome,
			elapsed: elapsed,
		})
		fmt.Println()
	}

	// Summary
	total := pass + fail + otp2fa
	successCount := pass + otp2fa // 2FA needed = password accepted = Shape passed
	fmt.Printf("═══ RESULTS ═══\n")
	fmt.Printf("  Total:    %d\n", total)
	fmt.Printf("  PASS:     %d (full auth)\n", pass)
	fmt.Printf("  2FA:      %d (password OK, 2FA required)\n", otp2fa)
	fmt.Printf("  FAIL:     %d\n", fail)
	fmt.Printf("  Success:  %d/%d = %.0f%%\n", successCount, total, float64(successCount)/float64(total)*100)
	fmt.Printf("\nPer-attempt detail:\n")
	for i, r := range results {
		fmt.Printf("  [%2d] %-12s %-45s %-40s %s\n",
			i+1, r.outcome, r.email, r.proxy, r.elapsed.Round(time.Millisecond))
	}
}
