package imap

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"eclipse-gui/internal/storage"
)

// OTPResult is the result from an OTP search
type OTPResult struct {
	Code  string
	Error error
}

// IMAPSearcher searches IMAP accounts for Target OTP codes
type IMAPSearcher struct {
	storage        *storage.IMAPConfigStorage
	maxParallel    int
	semaphore      chan struct{}
	mu             sync.Mutex
	activeSearches  map[string]context.CancelFunc // targetEmail -> cancel
	searchStartTimes map[string]time.Time          // targetEmail -> when search was initiated
}

// NewIMAPSearcher creates a new IMAP searcher
func NewIMAPSearcher(store *storage.IMAPConfigStorage) *IMAPSearcher {
	maxParallel := 10
	return &IMAPSearcher{
		storage:          store,
		maxParallel:      maxParallel,
		semaphore:        make(chan struct{}, maxParallel),
		activeSearches:   make(map[string]context.CancelFunc),
		searchStartTimes: make(map[string]time.Time),
	}
}

// TestConnection tests if an IMAP account can connect and login
func (s *IMAPSearcher) TestConnection(account storage.IMAPAccount) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, reader, err := s.connect(ctx, account.Host, account.Port)
	if err != nil {
		return fmt.Errorf("connection failed: %w", err)
	}
	defer conn.Close()

	// Read server greeting
	if _, err := s.readUntilTag(reader, "*"); err != nil {
		return fmt.Errorf("no server greeting: %w", err)
	}

	// Login
	if err := s.login(conn, reader, account.Email, account.Password); err != nil {
		return err
	}

	// Select INBOX to verify full access
	if err := s.selectInbox(conn, reader); err != nil {
		return fmt.Errorf("cannot access INBOX: %w", err)
	}

	// Logout
	s.sendCommand(conn, "A04", "LOGOUT")
	return nil
}

// SearchOTPCode does a single search pass across all enabled IMAP accounts
// looking for a Target OTP code addressed to targetEmail
func (s *IMAPSearcher) SearchOTPCode(ctx context.Context, targetEmail string) (string, error) {
	accounts, err := s.storage.LoadAccounts()
	if err != nil {
		return "", fmt.Errorf("failed to load IMAP accounts: %w", err)
	}

	var enabled []storage.IMAPAccount
	for _, a := range accounts {
		if a.Enabled && a.Status == "connected" {
			enabled = append(enabled, a)
		}
	}

	if len(enabled) == 0 {
		return "", fmt.Errorf("no enabled IMAP accounts")
	}

	type result struct {
		code string
		err  error
	}

	resultCh := make(chan result, len(enabled))
	searchCtx, searchCancel := context.WithCancel(ctx)
	defer searchCancel()

	var wg sync.WaitGroup
	for _, acct := range enabled {
		wg.Add(1)
		go func(a storage.IMAPAccount) {
			defer wg.Done()

			// Acquire semaphore
			select {
			case s.semaphore <- struct{}{}:
				defer func() { <-s.semaphore }()
			case <-searchCtx.Done():
				return
			}

			code, err := s.searchAccount(searchCtx, a, targetEmail)
			if err == nil && code != "" {
				resultCh <- result{code: code}
				searchCancel() // Cancel other goroutines
			}
		}(acct)
	}

	// Close result channel when all goroutines done
	go func() {
		wg.Wait()
		close(resultCh)
	}()

	// Return first successful result
	for r := range resultCh {
		if r.code != "" {
			return r.code, nil
		}
	}

	return "", fmt.Errorf("OTP code not found for %s", targetEmail)
}

// PollForOTPCode repeatedly searches for an OTP code until found or context expires
func (s *IMAPSearcher) PollForOTPCode(ctx context.Context, targetEmail string, interval time.Duration) (string, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Search immediately first
	code, err := s.SearchOTPCode(ctx, targetEmail)
	if err == nil && code != "" {
		return code, nil
	}

	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("OTP search timed out for %s", targetEmail)
		case <-ticker.C:
			code, err := s.SearchOTPCode(ctx, targetEmail)
			if err == nil && code != "" {
				return code, nil
			}
		}
	}
}

// StartOTPSearch starts a background OTP search for a target email with a 5-minute timeout
func (s *IMAPSearcher) StartOTPSearch(targetEmail string) <-chan OTPResult {
	resultCh := make(chan OTPResult, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)

	s.mu.Lock()
	// Cancel any existing search for this email
	if oldCancel, exists := s.activeSearches[targetEmail]; exists {
		oldCancel()
	}
	s.activeSearches[targetEmail] = cancel
	// Record when this search started — only accept OTP emails received AFTER this time.
	// This prevents picking up stale codes from a previous login attempt.
	s.searchStartTimes[targetEmail] = time.Now()
	s.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.activeSearches, targetEmail)
			delete(s.searchStartTimes, targetEmail)
			s.mu.Unlock()
			close(resultCh)
		}()

		fmt.Printf("[IMAP] Starting OTP search for %s (8m timeout, polling every 5s)\n", targetEmail)
		code, err := s.PollForOTPCode(ctx, targetEmail, 5*time.Second)
		if err != nil {
			fmt.Printf("[IMAP] OTP search failed for %s: %v\n", targetEmail, err)
			resultCh <- OTPResult{Error: err}
		} else {
			fmt.Printf("[IMAP] Found OTP code for %s: %s\n", targetEmail, code)
			resultCh <- OTPResult{Code: code}
		}
	}()

	return resultCh
}

// CancelOTPSearch cancels a running OTP search for a target email
func (s *IMAPSearcher) CancelOTPSearch(targetEmail string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if cancel, exists := s.activeSearches[targetEmail]; exists {
		cancel()
		delete(s.activeSearches, targetEmail)
		fmt.Printf("[IMAP] Cancelled OTP search for %s\n", targetEmail)
	}
}

// HasEnabledAccounts checks if there are any enabled IMAP accounts
func (s *IMAPSearcher) HasEnabledAccounts() bool {
	accounts, err := s.storage.LoadAccounts()
	if err != nil {
		return false
	}
	for _, a := range accounts {
		if a.Enabled && a.Status == "connected" {
			return true
		}
	}
	return false
}

var otpSubjectRegex = regexp.MustCompile(`Enter code (\d{6})`)

// searchAccount searches a single IMAP account for a Target OTP email addressed to targetEmail.
// Strategy: SEARCH by subject, then FETCH only the headers (To, Subject, Date) — no body needed
// since the 6-digit code is in the subject line.
func (s *IMAPSearcher) searchAccount(ctx context.Context, account storage.IMAPAccount, targetEmail string) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}

	connCtx, connCancel := context.WithTimeout(ctx, 15*time.Second)
	defer connCancel()

	conn, reader, err := s.connect(connCtx, account.Host, account.Port)
	if err != nil {
		return "", fmt.Errorf("[IMAP %s] connect failed: %w", account.Email, err)
	}
	defer conn.Close()

	// Read greeting
	if _, err := s.readUntilTag(reader, "*"); err != nil {
		return "", fmt.Errorf("[IMAP %s] no greeting: %w", account.Email, err)
	}

	// Login
	if err := s.login(conn, reader, account.Email, account.Password); err != nil {
		return "", fmt.Errorf("[IMAP %s] %w", account.Email, err)
	}

	// Select INBOX
	if err := s.selectInbox(conn, reader); err != nil {
		return "", fmt.Errorf("[IMAP %s] %w", account.Email, err)
	}

	// SEARCH for recent Target OTP emails by subject
	today := time.Now().Format("02-Jan-2006")
	searchCmd := fmt.Sprintf(`SEARCH SINCE %s SUBJECT "sign in to your Target.com account"`, today)
	s.sendCommand(conn, "A10", searchCmd)
	searchResp, err := s.readUntilTag(reader, "A10")
	if err != nil {
		s.sendCommand(conn, "A99", "LOGOUT")
		return "", fmt.Errorf("[IMAP %s] search failed: %w", account.Email, err)
	}

	msgIDs := parseSearchIDs(searchResp)
	if len(msgIDs) == 0 {
		s.sendCommand(conn, "A99", "LOGOUT")
		return "", fmt.Errorf("[IMAP %s] no matching emails", account.Email)
	}

	fmt.Printf("[IMAP %s] Found %d candidate emails, checking newest first\n", account.Email, len(msgIDs))

	// Check most recent first (last 10 only)
	start := 0
	if len(msgIDs) > 10 {
		start = len(msgIDs) - 10
	}
	recentIDs := msgIDs[start:]
	// Reverse: newest first
	for i, j := 0, len(recentIDs)-1; i < j; i, j = i+1, j-1 {
		recentIDs[i], recentIDs[j] = recentIDs[j], recentIDs[i]
	}

	// Use the search-start time as cutoff — only accept emails received AFTER
	// the OTP was requested. Falls back to 2 minutes ago if no start time recorded
	// (e.g. manual OTP entry or browser-based OTP flow).
	s.mu.Lock()
	notBefore, ok := s.searchStartTimes[targetEmail]
	s.mu.Unlock()
	if !ok {
		notBefore = time.Now().Add(-2 * time.Minute)
	}

	for idx, msgID := range recentIDs {
		select {
		case <-ctx.Done():
			s.sendCommand(conn, "A99", "LOGOUT")
			return "", ctx.Err()
		default:
		}

		// FETCH just the headers we need — BODY.PEEK avoids marking as read
		tag := fmt.Sprintf("F%d", idx)
		fetchCmd := fmt.Sprintf("FETCH %s (INTERNALDATE BODY.PEEK[HEADER.FIELDS (Subject To Date)])", msgID)
		s.sendCommand(conn, tag, fetchCmd)
		fetchResp, err := s.readFetchResponse(reader, tag)
		if err != nil {
			fmt.Printf("[IMAP %s] fetch msg %s failed: %v\n", account.Email, msgID, err)
			continue
		}

		// Parse the headers from the response
		headers := extractHeaderBlock(fetchResp)

		// Parse Date/INTERNALDATE to filter old emails
		emailDate := parseEmailDate(fetchResp, headers)
		if !emailDate.IsZero() && emailDate.Before(notBefore) {
			continue // Received before OTP was requested — stale code
		}

		// Check To header for target email
		toHeader := getHeader(headers, "To")
		fmt.Printf("[IMAP %s] msg %s To: %s\n", account.Email, msgID, toHeader)
		if !strings.Contains(strings.ToLower(toHeader), strings.ToLower(targetEmail)) {
			continue // Wrong recipient
		}

		// Extract code from Subject header
		subjectHeader := getHeader(headers, "Subject")
		fmt.Printf("[IMAP %s] msg %s Subject: %s\n", account.Email, msgID, subjectHeader)
		matches := otpSubjectRegex.FindStringSubmatch(subjectHeader)
		if len(matches) >= 2 {
			code := matches[1]
			fmt.Printf("[IMAP %s] Found OTP code %s for %s\n", account.Email, code, targetEmail)
			s.sendCommand(conn, "A99", "LOGOUT")
			return code, nil
		}
	}

	s.sendCommand(conn, "A99", "LOGOUT")
	return "", fmt.Errorf("[IMAP %s] no OTP code matched for %s", account.Email, targetEmail)
}

// ============================================================================
// IMAP protocol helpers
// ============================================================================

// connect establishes a TLS connection to an IMAP server
func (s *IMAPSearcher) connect(ctx context.Context, host string, port int) (net.Conn, *bufio.Reader, error) {
	addr := fmt.Sprintf("%s:%d", host, port)
	dialer := &tls.Dialer{
		Config: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("TLS dial failed: %w", err)
	}
	reader := bufio.NewReaderSize(conn, 32*1024)
	return conn, reader, nil
}

// sendCommand sends an IMAP command
func (s *IMAPSearcher) sendCommand(conn net.Conn, tag, command string) {
	cmd := fmt.Sprintf("%s %s\r\n", tag, command)
	conn.Write([]byte(cmd))
}

// login authenticates with the IMAP server
func (s *IMAPSearcher) login(conn net.Conn, reader *bufio.Reader, email, password string) error {
	quotedPassword := fmt.Sprintf(`"%s"`, strings.ReplaceAll(password, `"`, `\"`))
	quotedEmail := fmt.Sprintf(`"%s"`, strings.ReplaceAll(email, `"`, `\"`))
	s.sendCommand(conn, "A01", fmt.Sprintf("LOGIN %s %s", quotedEmail, quotedPassword))
	resp, err := s.readUntilTag(reader, "A01")
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	if !strings.Contains(resp, "A01 OK") {
		return fmt.Errorf("login rejected: %s", strings.TrimSpace(resp))
	}
	return nil
}

// selectInbox selects the INBOX mailbox
func (s *IMAPSearcher) selectInbox(conn net.Conn, reader *bufio.Reader) error {
	s.sendCommand(conn, "A02", "SELECT INBOX")
	resp, err := s.readUntilTag(reader, "A02")
	if err != nil {
		return fmt.Errorf("SELECT INBOX read error: %w", err)
	}
	if !strings.Contains(resp, "A02 OK") {
		return fmt.Errorf("SELECT INBOX failed: %s", strings.TrimSpace(resp))
	}
	return nil
}

// readUntilTag reads lines until a line starts with the given tag (e.g., "A01 OK").
// For the special tag "*", it returns on the first line starting with "* ".
func (s *IMAPSearcher) readUntilTag(reader *bufio.Reader, tag string) (string, error) {
	var sb strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return sb.String(), fmt.Errorf("read error: %w", err)
		}
		sb.WriteString(line)
		trimmed := strings.TrimRight(line, "\r\n")

		if tag == "*" && strings.HasPrefix(trimmed, "* ") {
			return sb.String(), nil
		}
		if tag != "*" && strings.HasPrefix(trimmed, tag+" ") {
			return sb.String(), nil
		}
		if sb.Len() > 256*1024 {
			return sb.String(), fmt.Errorf("response too long")
		}
	}
}

// readFetchResponse reads a FETCH response, handling IMAP literal strings {NNN}\r\n<data>.
func (s *IMAPSearcher) readFetchResponse(reader *bufio.Reader, tag string) (string, error) {
	var sb strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return sb.String(), fmt.Errorf("read error: %w", err)
		}
		sb.WriteString(line)
		trimmed := strings.TrimRight(line, "\r\n")

		// Check for literal: line ends with {NNN}
		if strings.HasSuffix(trimmed, "}") {
			braceIdx := strings.LastIndex(trimmed, "{")
			if braceIdx >= 0 {
				sizeStr := trimmed[braceIdx+1 : len(trimmed)-1]
				size, parseErr := strconv.Atoi(sizeStr)
				if parseErr == nil && size > 0 && size < 1024*1024 {
					// Read exactly 'size' bytes of literal data
					buf := make([]byte, size)
					_, err := io.ReadFull(reader, buf)
					if err != nil {
						return sb.String(), fmt.Errorf("literal read error: %w", err)
					}
					sb.Write(buf)
				}
			}
		}

		// Check for tagged completion
		if strings.HasPrefix(trimmed, tag+" ") {
			return sb.String(), nil
		}

		if sb.Len() > 1024*1024 {
			return sb.String(), fmt.Errorf("response too large")
		}
	}
}

// ============================================================================
// Response parsing helpers
// ============================================================================

// parseSearchIDs extracts message sequence numbers from "* SEARCH 1 2 3"
func parseSearchIDs(response string) []string {
	var ids []string
	for _, line := range strings.Split(response, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "* SEARCH") {
			parts := strings.Fields(line)
			if len(parts) > 2 {
				ids = append(ids, parts[2:]...)
			}
		}
	}
	return ids
}

// extractHeaderBlock pulls out the RFC822 header text from a FETCH response.
// The headers come as a literal after BODY[HEADER.FIELDS ...] {NNN}\r\n<headers>
func extractHeaderBlock(fetchResp string) string {
	// Find "HEADER.FIELDS" marker
	idx := strings.Index(fetchResp, "HEADER.FIELDS")
	if idx < 0 {
		return ""
	}
	after := fetchResp[idx:]

	// Find the {NNN} literal size marker
	braceStart := strings.Index(after, "{")
	if braceStart < 0 {
		return ""
	}
	braceEnd := strings.Index(after[braceStart:], "}")
	if braceEnd < 0 {
		return ""
	}

	sizeStr := after[braceStart+1 : braceStart+braceEnd]
	size, err := strconv.Atoi(sizeStr)
	if err != nil || size <= 0 {
		return ""
	}

	// The literal data starts after "}\r\n"
	dataStart := braceStart + braceEnd + 1
	remaining := after[dataStart:]
	if strings.HasPrefix(remaining, "\r\n") {
		remaining = remaining[2:]
	} else if strings.HasPrefix(remaining, "\n") {
		remaining = remaining[1:]
	}

	if len(remaining) >= size {
		return remaining[:size]
	}
	return remaining
}

// getHeader extracts a header value from an RFC822 header block.
// Handles folded headers (continuation lines starting with whitespace).
func getHeader(headers, name string) string {
	prefix := strings.ToLower(name) + ":"
	var result string
	collecting := false

	for _, line := range strings.Split(headers, "\n") {
		line = strings.TrimRight(line, "\r")

		if collecting {
			// Folded header: continuation line starts with space/tab
			if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
				result += " " + strings.TrimSpace(line)
				continue
			}
			break
		}

		if strings.HasPrefix(strings.ToLower(line), prefix) {
			result = strings.TrimSpace(line[len(prefix):])
			collecting = true
		}
	}

	return result
}

// parseEmailDate tries INTERNALDATE first, then the Date header.
func parseEmailDate(fetchResp, headers string) time.Time {
	// Try INTERNALDATE from the FETCH response
	re := regexp.MustCompile(`INTERNALDATE "([^"]+)"`)
	matches := re.FindStringSubmatch(fetchResp)
	if len(matches) >= 2 {
		dateStr := strings.TrimSpace(matches[1])
		for _, layout := range []string{
			"02-Jan-2006 15:04:05 -0700",
			"2-Jan-2006 15:04:05 -0700",
			" 2-Jan-2006 15:04:05 -0700",
		} {
			if t, err := time.Parse(layout, dateStr); err == nil {
				return t
			}
		}
	}

	// Fall back to Date header
	dateHeader := getHeader(headers, "Date")
	if dateHeader != "" {
		for _, layout := range []string{
			time.RFC1123Z,
			time.RFC1123,
			"Mon, 2 Jan 2006 15:04:05 -0700",
			"Mon, 02 Jan 2006 15:04:05 -0700",
			"2 Jan 2006 15:04:05 -0700",
			"Mon, 2 Jan 2006 15:04:05 -0700 (MST)",
		} {
			if t, err := time.Parse(layout, dateHeader); err == nil {
				return t
			}
		}
	}

	return time.Time{} // Unknown — don't filter by date
}
