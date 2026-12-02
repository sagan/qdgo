package qdimport

import "encoding/json"

// HAREntry represents a single request step in a QD HAR template or standard HAR 1.2 entry.
type HAREntry struct {
	Comment          string        `json:"comment"`
	Checked          *bool         `json:"checked,omitempty"`
	Request          HARRequest    `json:"request"`
	Rule             *HARRule      `json:"rule,omitempty"`
	SuccessAsserts   []HARRuleItem `json:"success_asserts,omitempty"`
	FailedAsserts    []HARRuleItem `json:"failed_asserts,omitempty"`
	ExtractVariables []HARRuleItem `json:"extract_variables,omitempty"`
}

// effectiveRule returns the entry's assertion and extraction rules, merging
// nested Rule fields with top-level entry fields used by QD .har exports.
func (e HAREntry) effectiveRule() *HARRule {
	var out HARRule
	if e.Rule != nil {
		out.SuccessAsserts = append(out.SuccessAsserts, e.Rule.SuccessAsserts...)
		out.FailedAsserts = append(out.FailedAsserts, e.Rule.FailedAsserts...)
		out.ExtractVariables = append(out.ExtractVariables, e.Rule.ExtractVariables...)
	}
	out.SuccessAsserts = append(out.SuccessAsserts, e.SuccessAsserts...)
	out.FailedAsserts = append(out.FailedAsserts, e.FailedAsserts...)
	out.ExtractVariables = append(out.ExtractVariables, e.ExtractVariables...)
	if len(out.SuccessAsserts) == 0 && len(out.FailedAsserts) == 0 && len(out.ExtractVariables) == 0 {
		return nil
	}
	return &out
}

// HARRequest represents the HTTP request part of a HAR entry.
type HARRequest struct {
	Method      string          `json:"method"`
	URL         string          `json:"url"`
	Headers     []HARNameValue  `json:"headers,omitempty"`
	Cookies     []HARNameValue  `json:"cookies,omitempty"`
	QueryString []HARNameValue  `json:"queryString,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	MimeType    string          `json:"mimeType,omitempty"`
	PostData    *HARPostData    `json:"postData,omitempty"`
}

// HARNameValue represents a name/value pair in headers, cookies, queryString, or params.
type HARNameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// HARPostData represents standard HAR 1.2 postData.
type HARPostData struct {
	MimeType string         `json:"mimeType,omitempty"`
	Text     string         `json:"text,omitempty"`
	Params   []HARNameValue `json:"params,omitempty"`
}

// HARRule represents QD's assertion and variable extraction rules on a request step.
type HARRule struct {
	SuccessAsserts   []HARRuleItem `json:"success_asserts,omitempty"`
	FailedAsserts    []HARRuleItem `json:"failed_asserts,omitempty"`
	ExtractVariables []HARRuleItem `json:"extract_variables,omitempty"`
}

// HARRuleItem represents a single assert or extract rule.
type HARRuleItem struct {
	Name string `json:"name,omitempty"`
	Re   string `json:"re"`
	From string `json:"from"`
}

// HARStandardFile represents a standard HAR 1.2 document.
type HARStandardFile struct {
	Log struct {
		Entries []HAREntry `json:"entries"`
	} `json:"log"`
}

// RepoHistory represents QD's tpls_history.json index file.
type RepoHistory struct {
	Version string               `json:"version"`
	Har     map[string]RepoEntry `json:"har"`
}

// RepoEntry represents a single template entry in tpls_history.json.
type RepoEntry struct {
	Name       string `json:"name"`
	Author     string `json:"author"`
	URL        string `json:"url"`
	Update     bool   `json:"update"`
	Comments   string `json:"comments"`
	Filename   string `json:"filename"`
	Content    string `json:"content"`
	Date       string `json:"date"`
	Version    string `json:"version"`
	CommentURL string `json:"commenturl"`
}

// RepoItemSummary is a lightweight summary returned to the UI when browsing a QD template repo.
type RepoItemSummary struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Author     string `json:"author"`
	URL        string `json:"url"`
	Comments   string `json:"comments"`
	Filename   string `json:"filename"`
	HasContent bool   `json:"has_content"`
	Date       string `json:"date"`
	Version    string `json:"version"`
	CommentURL string `json:"commenturl"`
}

// ConvertOptions provides optional metadata when converting a QD HAR template.
type ConvertOptions struct {
	Name       string
	Author     string
	Comments   string
	URL        string
	CommentURL string
}

// ConvertResult is the output of converting a QD HAR template into a qdgo JS template.
type ConvertResult struct {
	Name            string   `json:"name"`
	Type            string   `json:"type"`
	Script          string   `json:"script"`
	Note            string   `json:"note"`
	Variables       []string `json:"variables"`
	Broken          bool     `json:"broken"`
	UnsupportedAPIs []string `json:"unsupported_apis"`
}
