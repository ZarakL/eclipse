package proxy

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrInvalidProxyFormat = errors.New("invalid proxy format - expected ip:port:user:pass or ip:port")
)

// ConvertToHTTPFormat converts a proxy string from "ip:port:user:pass" to "http://user:pass@ip:port"
// Also handles "ip:port" format (no authentication) -> "http://ip:port"
func ConvertToHTTPFormat(proxy string) (string, error) {
	ip, port, user, pass, err := ParseProxy(proxy)
	if err != nil {
		return "", err
	}

	if user != "" && pass != "" {
		// Format: http://user:pass@ip:port
		return fmt.Sprintf("http://%s:%s@%s:%s", user, pass, ip, port), nil
	}

	// Format: http://ip:port (no auth)
	return fmt.Sprintf("http://%s:%s", ip, port), nil
}

// ParseProxy parses a proxy string in "ip:port:user:pass" or "ip:port" format
// Returns: ip, port, user, pass, error
func ParseProxy(proxy string) (ip, port, user, pass string, err error) {
	parts := strings.Split(proxy, ":")

	switch len(parts) {
	case 2:
		// Format: ip:port (no authentication)
		return parts[0], parts[1], "", "", nil

	case 4:
		// Format: ip:port:user:pass
		return parts[0], parts[1], parts[2], parts[3], nil

	default:
		return "", "", "", "", fmt.Errorf("%w: got %d parts", ErrInvalidProxyFormat, len(parts))
	}
}

// MaskProxy masks the credentials in a proxy string for safe logging
// Example: "1.2.3.4:8080:user:pass" -> "1.2.3.4:8080"
func MaskProxy(proxy string) string {
	ip, port, _, _, err := ParseProxy(proxy)
	if err != nil {
		return "invalid-proxy"
	}
	return fmt.Sprintf("%s:%s", ip, port)
}

// ValidateProxy checks if a proxy string is in a valid format
func ValidateProxy(proxy string) error {
	_, _, _, _, err := ParseProxy(proxy)
	return err
}
