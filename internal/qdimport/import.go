package qdimport

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// ImportRequest describes a QD HAR template import source and metadata overrides.
type ImportRequest struct {
	SourceType string `json:"source_type"` // "content" | "url" | "repo_item"
	Content    string `json:"content"`
	URL        string `json:"url"`
	RepoURL    string `json:"repo_url"`
	ItemKey    string `json:"item_key"`
	Name       string `json:"name"`
	Author     string `json:"author"`
	Comments   string `json:"comments"`
	CommentURL string `json:"commenturl"`
}

// ImportError carries an HTTP-friendly status code alongside the underlying error.
type ImportError struct {
	StatusCode int
	Message    string
}

func (e *ImportError) Error() string {
	return e.Message
}

// ImportTemplate fetches/parses a QD HAR template from content, URL, or a QD repo item
// and converts it into a qdgo JS template script.
func ImportTemplate(ctx context.Context, req ImportRequest) (ConvertResult, error) {
	opts := ConvertOptions{
		Name:       strings.TrimSpace(req.Name),
		Author:     strings.TrimSpace(req.Author),
		Comments:   strings.TrimSpace(req.Comments),
		URL:        strings.TrimSpace(req.URL),
		CommentURL: strings.TrimSpace(req.CommentURL),
	}

	var rawBytes []byte
	sourceType := strings.ToLower(strings.TrimSpace(req.SourceType))
	if sourceType == "" {
		if strings.TrimSpace(req.Content) != "" {
			sourceType = "content"
		} else if strings.TrimSpace(req.URL) != "" {
			sourceType = "url"
		}
	}

	switch sourceType {
	case "repo_item":
		if strings.TrimSpace(req.ItemKey) == "" {
			return ConvertResult{}, &ImportError{StatusCode: http.StatusBadRequest, Message: "item_key is required for repo_item import"}
		}
		repoURL := strings.TrimSpace(req.RepoURL)
		if repoURL == "" {
			repoURL = DefaultRepoURL
		}
		hist, rawBase, err := FetchRepoHistory(ctx, repoURL)
		if err != nil {
			return ConvertResult{}, &ImportError{StatusCode: http.StatusBadGateway, Message: "failed to fetch repository: " + err.Error()}
		}
		item, ok := hist.Har[req.ItemKey]
		if !ok {
			return ConvertResult{}, &ImportError{StatusCode: http.StatusNotFound, Message: "template not found in repository: " + req.ItemKey}
		}
		if opts.Name == "" {
			if item.Name != "" {
				opts.Name = item.Name
			} else {
				opts.Name = req.ItemKey
			}
		}
		if opts.Author == "" {
			opts.Author = item.Author
		}
		if opts.Comments == "" {
			opts.Comments = item.Comments
		}
		if opts.URL == "" {
			opts.URL = item.URL
		}
		if opts.CommentURL == "" {
			opts.CommentURL = item.CommentURL
		}

		if strings.TrimSpace(item.Content) != "" {
			rawBytes = []byte(item.Content)
		} else {
			targetURL := strings.TrimSpace(item.URL)
			if targetURL == "" && item.Filename != "" && rawBase != "" {
				targetURL = rawBase + url.PathEscape(item.Filename)
			}
			if targetURL == "" {
				return ConvertResult{}, &ImportError{StatusCode: http.StatusBadRequest, Message: "repository item has neither content nor downloadable URL"}
			}
			fetched, _, err := FetchHARFromURL(ctx, targetURL)
			if err != nil {
				return ConvertResult{}, &ImportError{StatusCode: http.StatusBadGateway, Message: "failed to fetch HAR from repository: " + err.Error()}
			}
			rawBytes = fetched
		}

	case "url":
		fetched, resolvedURL, err := FetchHARFromURL(ctx, req.URL)
		if err != nil {
			return ConvertResult{}, &ImportError{StatusCode: http.StatusBadGateway, Message: "failed to fetch HAR from URL: " + err.Error()}
		}
		rawBytes = fetched
		opts.URL = resolvedURL
		if opts.Name == "" {
			opts.Name = deriveNameFromURL(resolvedURL)
		}

	case "content":
		rawBytes = []byte(req.Content)

	default:
		return ConvertResult{}, &ImportError{StatusCode: http.StatusBadRequest, Message: "unsupported source_type: " + req.SourceType}
	}

	entries, err := ParseHAR(rawBytes)
	if err != nil {
		return ConvertResult{}, &ImportError{StatusCode: http.StatusBadRequest, Message: err.Error()}
	}
	result, err := ConvertHAR(entries, opts)
	if err != nil {
		return ConvertResult{}, &ImportError{StatusCode: http.StatusBadRequest, Message: err.Error()}
	}
	return result, nil
}

func deriveNameFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		p = p[idx+1:]
	}
	if unesc, err := url.PathUnescape(p); err == nil {
		p = unesc
	}
	p = strings.TrimSuffix(p, ".har")
	p = strings.TrimSuffix(p, ".json")
	return strings.TrimSpace(p)
}
