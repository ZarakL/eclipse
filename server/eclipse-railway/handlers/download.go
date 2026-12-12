package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
)

// DownloadHandler proxies private GitHub release asset downloads via 302 redirect.
// GET /api/releases/download?platform=windows&version=1.0.6
type DownloadHandler struct {
	githubToken string
	owner       string
	repo        string
}

// NewDownloadHandler creates a new download proxy handler.
func NewDownloadHandler(githubToken, owner, repo string) *DownloadHandler {
	return &DownloadHandler{
		githubToken: githubToken,
		owner:       owner,
		repo:        repo,
	}
}

type ghRelease struct {
	Assets []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name string `json:"name"`
	URL  string `json:"url"` // API URL, e.g. https://api.github.com/repos/.../releases/assets/12345
}

func (h *DownloadHandler) Handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	platform := r.URL.Query().Get("platform")
	version := r.URL.Query().Get("version")

	if platform == "" || version == "" {
		http.Error(w, `{"error":"platform and version query params required"}`, http.StatusBadRequest)
		return
	}

	if h.githubToken == "" {
		http.Error(w, `{"error":"server misconfigured: no GitHub token"}`, http.StatusInternalServerError)
		return
	}

	// Fetch release by tag
	tag := "v" + version
	releaseURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/tags/%s", h.owner, h.repo, tag)

	req, _ := http.NewRequest("GET", releaseURL, nil)
	req.Header.Set("Authorization", "token "+h.githubToken)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("GitHub API error fetching release %s: %v", tag, err)
		http.Error(w, `{"error":"failed to fetch release from GitHub"}`, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		log.Printf("GitHub API returned %d for release %s", resp.StatusCode, tag)
		http.Error(w, fmt.Sprintf(`{"error":"release %s not found"}`, tag), http.StatusNotFound)
		return
	}

	var release ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		log.Printf("Failed to decode GitHub release response: %v", err)
		http.Error(w, `{"error":"failed to parse release data"}`, http.StatusInternalServerError)
		return
	}

	// Find matching asset
	assetURL := ""
	for _, asset := range release.Assets {
		switch platform {
		case "windows":
			if strings.HasPrefix(asset.Name, "Eclipse-Setup-") && strings.HasSuffix(asset.Name, ".exe") {
				assetURL = asset.URL
			}
		case "macos":
			if asset.Name == "Eclipse.dmg" {
				assetURL = asset.URL
			}
		}
	}

	if assetURL == "" {
		http.Error(w, fmt.Sprintf(`{"error":"no %s asset found in release %s"}`, platform, tag), http.StatusNotFound)
		return
	}

	// Request the asset with Accept: application/octet-stream.
	// GitHub responds with a 302 redirect to a temporary S3 URL.
	// We use a no-redirect client to capture the Location header.
	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	assetReq, _ := http.NewRequest("GET", assetURL, nil)
	assetReq.Header.Set("Authorization", "token "+h.githubToken)
	assetReq.Header.Set("Accept", "application/octet-stream")

	assetResp, err := noRedirectClient.Do(assetReq)
	if err != nil {
		log.Printf("GitHub asset request error: %v", err)
		http.Error(w, `{"error":"failed to fetch asset URL"}`, http.StatusBadGateway)
		return
	}
	defer assetResp.Body.Close()

	location := assetResp.Header.Get("Location")
	if location == "" {
		log.Printf("GitHub did not return a redirect for asset (status %d)", assetResp.StatusCode)
		http.Error(w, `{"error":"failed to get download redirect from GitHub"}`, http.StatusBadGateway)
		return
	}

	log.Printf("Proxying download: %s v%s -> redirecting client", platform, version)
	http.Redirect(w, r, location, http.StatusFound)
}
