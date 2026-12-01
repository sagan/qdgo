package qdimport

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/dop251/goja/parser"
)

func TestNormalizeGitHubRawURL(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{
			in:   "https://github.com/qd-today/templates/blob/master/SSDForum.har",
			want: "https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/SSDForum.har",
		},
		{
			in:   "https://github.com/qd-today/templates/raw/main/dir/test.har",
			want: "https://raw.githubusercontent.com/qd-today/templates/refs/heads/main/dir/test.har",
		},
		{
			in:   "https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/SSDForum.har",
			want: "https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/SSDForum.har",
		},
		{
			in:   "https://example.com/test.har",
			want: "https://example.com/test.har",
		},
	}
	for _, tc := range tests {
		if got := NormalizeGitHubRawURL(tc.in); got != tc.want {
			t.Errorf("NormalizeGitHubRawURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveRepoHistoryURLs(t *testing.T) {
	cands, base := ResolveRepoHistoryURLs("https://github.com/qd-today/templates")
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d: %v", len(cands), cands)
	}
	if cands[0] != "https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/tpls_history.json" {
		t.Errorf("unexpected first candidate: %s", cands[0])
	}
	if cands[1] != "https://raw.githubusercontent.com/qd-today/templates/refs/heads/main/tpls_history.json" {
		t.Errorf("unexpected second candidate: %s", cands[1])
	}
	if base != "https://raw.githubusercontent.com/qd-today/templates/refs/heads/master/" {
		t.Errorf("unexpected base: %s", base)
	}
}

func TestConvertHAR_VariablesHeadersAndDelay(t *testing.T) {
	harJSON := `[
		{
			"comment": "Step 1",
			"request": {
				"method": "GET",
				"url": "{{url}}/user",
				"headers": [
					{"name": "Accept-Encoding", "value": "gzip, deflate, br"},
					{"name": "User-Agent", "value": "Mozilla/5.0"},
					{"name": "Cookie", "value": "{{cookie}}"},
					{"name": "X-Custom-Token", "value": "{{api_token}}"},
					{"name": "Referer", "value": "{{url}}/"}
				]
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}],
				"failed_asserts": [{"re": "login required", "from": "content"}],
				"extract_variables": [{"name": "formhash", "re": "formhash=([a-f0-9]+)", "from": "content"}]
			}
		},
		{
			"comment": "Delay",
			"request": {
				"method": "GET",
				"url": "api://util/delay?seconds=1.5",
				"headers": []
			}
		},
		{
			"comment": "Checkin",
			"request": {
				"method": "POST",
				"url": "{{url}}/checkin",
				"headers": [
					{"name": "Content-Type", "value": "application/x-www-form-urlencoded"}
				],
				"data": "hash={{formhash|urlencode}}"
			},
			"rule": {
				"success_asserts": [{"re": "ok", "from": "content"}],
				"extract_variables": [{"name": "__log__", "re": "msg:(.+)", "from": "content"}]
			}
		}
	]`

	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Test Site"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}

	if res.Name != "Test Site" {
		t.Errorf("unexpected name: %q", res.Name)
	}
	if res.Broken {
		t.Errorf("expected Broken=false, got true")
	}

	// Verify JSDoc header title, @param annotations, and globalThis.env
	if !strings.Contains(res.Script, "* Test Site\n") {
		t.Errorf("expected real template name in JSDoc header:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "* @param {string} url") {
		t.Errorf("missing @param url in script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "* @param {string} api_token") {
		t.Errorf("missing @param api_token in script:\n%s", res.Script)
	}
	if strings.Contains(res.Script, "@param {string} cookie") {
		t.Errorf("cookie should not be in @param:\n%s", res.Script)
	}
	if strings.Contains(res.Script, "@param {string} formhash") {
		t.Errorf("extracted variable formhash should not be in @param:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `const url = globalThis.env?.url ?? "";`) {
		t.Errorf("missing globalThis.env?.url:\n%s", res.Script)
	}

	// Verify standard headers and {{cookie}} dropped, custom variable headers kept
	if strings.Contains(res.Script, "Accept-Encoding") || strings.Contains(res.Script, "User-Agent") {
		t.Errorf("standard browser headers should be dropped:\n%s", res.Script)
	}
	if strings.Contains(res.Script, `"Cookie"`) {
		t.Errorf("Cookie: {{cookie}} should be dropped:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `"X-Custom-Token": String(api_token)`) {
		t.Errorf("X-Custom-Token header with variable should be kept:\n%s", res.Script)
	}

	// Verify delay conversion
	if !strings.Contains(res.Script, "await new Promise(resolve => setTimeout(resolve, 1.5 * 1000));") {
		t.Errorf("missing delay conversion:\n%s", res.Script)
	}

	// Verify async IIFE wrapper and standalone JS parseability
	if !strings.Contains(res.Script, "(async () => {\n") || !strings.HasSuffix(strings.TrimSpace(res.Script), "})();") {
		t.Errorf("expected script to be wrapped in async IIFE:\n%s", res.Script)
	}
	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Errorf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}

func TestConvertHAR_UnsupportedOCRBrokenPrefix(t *testing.T) {
	harJSON := `[
		{
			"comment": "OCR",
			"request": {
				"method": "GET",
				"url": "api://util/dddd/ocr?imgurl=https://example.com/captcha.png"
			},
			"rule": {
				"extract_variables": [{"name": "code", "re": "(.+)", "from": "content"}]
			}
		}
	]`
	encoded := base64.StdEncoding.EncodeToString([]byte(harJSON))
	entries, err := ParseHAR([]byte(encoded))
	if err != nil {
		t.Fatalf("ParseHAR base64 failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Captcha Site"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if !res.Broken {
		t.Errorf("expected Broken=true")
	}
	if res.Name != "(broken) Captcha Site" {
		t.Errorf("expected '(broken) Captcha Site', got %q", res.Name)
	}
	if !strings.Contains(res.Script, `function ocr() { throw new Error("not supported"); }`) {
		t.Errorf("missing dummy ocr function:\n%s", res.Script)
	}
	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Errorf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}

func TestConvertHAR_LoopsAndUnicodeAPI(t *testing.T) {
	harJSON := `{
		"log": {
			"entries": [
				{"request": {"method": "GET", "url": "{% for i in range(3) %}"}},
				{"request": {"method": "GET", "url": "https://example.com/ping?i={{i}}"}},
				{"request": {"method": "GET", "url": "api://util/delay/2"}},
				{"request": {"method": "GET", "url": "{% endfor %}"}},
				{
					"request": {
						"method": "POST",
						"url": "api://util/unicode",
						"data": "html_unescape=false&content={{msg|urlencode}}"
					},
					"rule": {
						"extract_variables": [{"name": "__log__", "re": "\"转换后\": \"(.*)\"", "from": "content"}]
					}
				}
			]
		}
	}`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Loop Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if !strings.Contains(res.Script, "for (const i of (_qdRange(3) ?? []))") {
		t.Errorf("missing for loop:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "_qdApiUnicode") {
		t.Errorf("missing _qdApiUnicode:\n%s", res.Script)
	}
	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Errorf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}

func TestConvertHAR_SanitizesHeaderNewlines(t *testing.T) {
	harJSON := `[
		{
			"comment": "Referer with trailing newline",
			"request": {
				"method": "GET",
				"url": "https://cnlang.org/thread-1-1-1.html",
				"headers": [
					{"name": "referer ", "value": "https://cnlang.org/forum-40-1.html\n"},
					{"name": "X-Custom", "value": "abc\r\ndef"}
				]
			}
		}
	]`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Header Sanitize"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if strings.Contains(res.Script, `\n"`) || strings.Contains(res.Script, `\r`) {
		t.Fatalf("expected header newlines to be stripped, got:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `"referer": "https://cnlang.org/forum-40-1.html"`) {
		t.Fatalf("expected sanitized referer header, got:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `"X-Custom": "abcdef"`) {
		t.Fatalf("expected sanitized X-Custom header, got:\n%s", res.Script)
	}
}
