package qdimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	maxHARFetchBytes  = 5 * 1024 * 1024  // 5 MiB
	maxRepoFetchBytes = 25 * 1024 * 1024 // 25 MiB (tpls_history.json can be a few MBs)
)

var defaultHTTPClient = &http.Client{
	Timeout: 20 * time.Second,
}

func fetchURLBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "qdgo/1.0")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(body)) > maxBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes limit", maxBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	return body, resp.StatusCode, nil
}

// FetchHARFromURL fetches a HAR template from a URL (automatically converting GitHub blob URLs to raw URLs).
func FetchHARFromURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	resolved := NormalizeGitHubRawURL(rawURL)
	if resolved == "" {
		return nil, "", errors.New("url is required")
	}
	data, _, err := fetchURLBytes(ctx, resolved, maxHARFetchBytes)
	if err != nil {
		return nil, resolved, err
	}
	return data, resolved, nil
}

// FetchRepoHistory fetches and parses tpls_history.json from a QD template repository URL.
func FetchRepoHistory(ctx context.Context, repoURL string) (RepoHistory, string, error) {
	candidates, rawBase := ResolveRepoHistoryURLs(repoURL)
	if len(candidates) == 0 {
		return RepoHistory{}, "", errors.New("invalid repository URL")
	}

	var lastErr error
	for _, candidate := range candidates {
		data, status, err := fetchURLBytes(ctx, candidate, maxRepoFetchBytes)
		if err != nil {
			lastErr = err
			if status == http.StatusNotFound {
				continue
			}
			return RepoHistory{}, rawBase, err
		}
		var hist RepoHistory
		if err := json.Unmarshal(data, &hist); err != nil {
			return RepoHistory{}, rawBase, fmt.Errorf("invalid tpls_history.json: %w", err)
		}
		if idx := strings.LastIndex(candidate, "/"); idx > 0 {
			rawBase = candidate[:idx+1]
		}
		return hist, rawBase, nil
	}
	if lastErr == nil {
		lastErr = errors.New("failed to fetch tpls_history.json")
	}
	return RepoHistory{}, rawBase, lastErr
}

var repoDateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	"2006/01/02 15:04:05",
	"2006/01/02 15:04",
	"2006/01/02",
	"2006-1-2 15:04:05",
	"2006-1-2",
	"2006/1/2 15:04:05",
	"2006/1/2",
	"20060102150405",
	"20060102",
}

func parseRepoDate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range repoDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func repoItemUpdatedAt(item RepoItemSummary) (time.Time, bool) {
	if t, ok := parseRepoDate(item.Date); ok {
		return t, true
	}
	return parseRepoDate(item.Version)
}

// SummarizeRepoHistory converts a RepoHistory map into a slice of RepoItemSummary
// sorted by template update time descending (newest first), with name/key ascending as tiebreakers.
func SummarizeRepoHistory(hist RepoHistory) []RepoItemSummary {
	items := make([]RepoItemSummary, 0, len(hist.Har))
	for k, v := range hist.Har {
		name := v.Name
		if name == "" {
			name = k
		}
		items = append(items, RepoItemSummary{
			Key:        k,
			Name:       name,
			Author:     v.Author,
			URL:        v.URL,
			Comments:   v.Comments,
			Filename:   v.Filename,
			HasContent: strings.TrimSpace(v.Content) != "",
			Date:       v.Date,
			Version:    v.Version,
			CommentURL: v.CommentURL,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		ti, okI := repoItemUpdatedAt(items[i])
		tj, okJ := repoItemUpdatedAt(items[j])
		if okI != okJ {
			return okI
		}
		if okI && !ti.Equal(tj) {
			return ti.After(tj)
		}
		ni, nj := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if ni != nj {
			return ni < nj
		}
		return items[i].Key < items[j].Key
	})
	return items
}
