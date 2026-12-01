package qdimport

import (
	"net/url"
	"strings"
)

const DefaultRepoURL = "https://github.com/qd-today/templates"

// NormalizeGitHubRawURL converts a GitHub web URL (e.g. /blob/branch/path or /raw/branch/path)
// to its corresponding raw.githubusercontent.com URL.
// Example:
//
//	https://github.com/qd-today/templates/blob/master/SSDForum.har
//	-> https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/SSDForum.har
func NormalizeGitHubRawURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if !strings.EqualFold(u.Host, "github.com") {
		return trimmed
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 5 && (parts[2] == "blob" || parts[2] == "raw") {
		owner := parts[0]
		repo := strings.TrimSuffix(parts[1], ".git")
		branch := parts[3]
		filePath := strings.Join(parts[4:], "/")
		return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/refs/heads/" + branch + "/" + filePath
	}
	return trimmed
}

// ResolveRepoHistoryURLs resolves a QD template repository URL (or direct tpls_history.json URL)
// into candidate raw URLs for tpls_history.json and the raw base URL for resolving relative filenames.
func ResolveRepoHistoryURLs(repoURL string) (candidates []string, rawBase string) {
	trimmed := strings.TrimSpace(repoURL)
	if trimmed == "" {
		trimmed = DefaultRepoURL
	}
	normalized := NormalizeGitHubRawURL(trimmed)
	u, err := url.Parse(normalized)
	if err != nil {
		return []string{normalized}, ""
	}

	// If it already points to a .json file, use it directly.
	if strings.HasSuffix(strings.ToLower(u.Path), ".json") {
		idx := strings.LastIndex(normalized, "/")
		if idx > 0 {
			rawBase = normalized[:idx+1]
		}
		return []string{normalized}, rawBase
	}

	// Handle github.com/<owner>/<repo>[/tree/<branch>]
	if strings.EqualFold(u.Host, "github.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 {
			owner := parts[0]
			repo := strings.TrimSuffix(parts[1], ".git")
			if len(parts) >= 4 && parts[2] == "tree" {
				branch := parts[3]
				subPath := ""
				if len(parts) > 4 {
					subPath = strings.Join(parts[4:], "/") + "/"
				}
				base := "https://raw.githubusercontent.com/" + owner + "/" + repo + "/refs/heads/" + branch + "/" + subPath
				return []string{base + "tpls_history.json"}, base
			}
			masterBase := "https://raw.githubusercontent.com/" + owner + "/" + repo + "/refs/heads/master/"
			mainBase := "https://raw.githubusercontent.com/" + owner + "/" + repo + "/refs/heads/main/"
			return []string{masterBase + "tpls_history.json", mainBase + "tpls_history.json"}, masterBase
		}
	}

	// Generic directory URL
	base := strings.TrimRight(normalized, "/") + "/"
	return []string{base + "tpls_history.json"}, base
}
