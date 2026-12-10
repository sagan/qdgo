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

func TestSummarizeRepoHistory_SortByUpdatedAtDesc(t *testing.T) {
	hist := RepoHistory{
		Version: "1.0",
		Har: map[string]RepoEntry{
			"no_date": {Name: "Alpha No Date", Date: "", Version: "1.0"},
			"older":   {Name: "Beta Older", Date: "2024-03-10 08:00:00", Version: "20240310"},
			"newest":  {Name: "Gamma Newest", Date: "2025-01-02 15:04:05", Version: "20250102"},
			"ver_only": {
				Name:    "Delta Version Date",
				Date:    "",
				Version: "20241201",
			},
			"tie_b": {Name: "Zeta Tie", Date: "2024-06-01"},
			"tie_a": {Name: "Epsilon Tie", Date: "2024-06-01"},
		},
	}

	got := SummarizeRepoHistory(hist)
	wantOrder := []string{"newest", "ver_only", "tie_a", "tie_b", "older", "no_date"}
	if len(got) != len(wantOrder) {
		t.Fatalf("expected %d items, got %d", len(wantOrder), len(got))
	}
	for i, wantKey := range wantOrder {
		if got[i].Key != wantKey {
			t.Errorf("index %d: got key %q (%s), want %q", i, got[i].Key, got[i].Date, wantKey)
		}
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

	// Verify JSDoc header title, @param annotations, and process.env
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
	if !strings.Contains(res.Script, `const url = process.env.url ?? "";`) {
		t.Errorf("missing process.env.url:\n%s", res.Script)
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

func TestConvertHAR_UnsupportedSlideBrokenPrefix(t *testing.T) {
	harJSON := `[
		{
			"comment": "Slide",
			"request": {
				"method": "GET",
				"url": "api://util/dddd/slide?bg=aaa&tp=bbb"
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
}

func TestConvertHAR_SupportedOCRAndDet(t *testing.T) {
	harJSON := `[
		{
			"comment": "OCR",
			"request": {
				"method": "GET",
				"url": "api://util/dddd/ocr?imgurl=http://p18.qhimg.com/t01aec2530f64d9b9d6.png"
			},
			"rule": {
				"extract_variables": [{"name": "code", "re": "(.+)", "from": "content"}]
			}
		},
		{
			"comment": "DET",
			"request": {
				"method": "POST",
				"url": "api://util/dddd/det",
				"data": "img={{b64_img}}"
			},
			"rule": {
				"extract_variables": [{"name": "det_res", "re": "(.+)", "from": "content"}]
			}
		}
	]`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Captcha Site"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if res.Broken {
		t.Errorf("expected Broken=false")
	}
	if res.Name != "Captcha Site" {
		t.Errorf("expected 'Captcha Site', got %q", res.Name)
	}
	if !strings.Contains(res.Script, "process.env.OCR_URL") {
		t.Errorf("expected process.env.OCR_URL in generated script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "await _qdApiOcr(") {
		t.Errorf("expected await _qdApiOcr(...) in generated script:\n%s", res.Script)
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

func TestConvertToolboxNotepad(t *testing.T) {
	harJSON := `[
		{
			"comment": "Read Saved Refresh Token",
			"request": {
				"method": "POST",
				"url": "api://util/toolbox/notepad",
				"data": "email={{qd_email|urlencode}}&pwd={{md5(qd_pwd)|urlencode}}&id_notepad={{notepad_id}}&f=read"
			},
			"rule": {
				"failed_asserts": [{"re": "记事本不存在", "from": "content"}],
				"extract_variables": [{"name": "refresh_token", "re": "^(.+)$", "from": "content"}]
			}
		},
		{
			"comment": "Fallback",
			"request": {
				"method": "POST",
				"url": "api://util/urldecode",
				"data": "content={{refresh_token|default(init_refresh_token, true)}}"
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}],
				"extract_variables": [{"name": "refresh_token", "re": "\"转换后\": \"(.*)\"", "from": "content"}]
			}
		},
		{
			"comment": "Save Rotated Refresh Token",
			"request": {
				"method": "POST",
				"url": "api://util/toolbox/notepad",
				"data": "email={{qd_email|urlencode}}&pwd={{md5(qd_pwd)|urlencode}}&id_notepad={{notepad_id}}&f=write&data={{refresh_token|urlencode}}"
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}]
			}
		},
		{
			"comment": "Read Second Notepad",
			"request": {
				"method": "POST",
				"url": "api://util/toolbox/notepad",
				"data": "id_notepad={{other_notepad}}&f=read"
			}
		}
	]`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Notepad Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if len(res.UnsupportedAPIs) != 0 {
		t.Fatalf("expected no unsupported APIs, got %v", res.UnsupportedAPIs)
	}
	for _, envVar := range res.Variables {
		if envVar == "qd_email" || envVar == "qd_pwd" || envVar == "notepad_id" || envVar == "other_notepad" {
			t.Fatalf("expected qd_email/qd_pwd/notepad_id/other_notepad ignored, got Variables=%v", res.Variables)
		}
	}
	if !strings.Contains(res.Script, `"id_notepad": "0"`) || !strings.Contains(res.Script, `"id_notepad": "1"`) {
		t.Fatalf("expected sequential notepad IDs 0 and 1 in script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "_qdApiNotepad") || !strings.Contains(res.Script, "update_env: _qdUpdateEnv") {
		t.Fatalf("expected _qdApiNotepad and update_env in script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `f.includes("append")`) || !strings.Contains(res.Script, `return cur;`) {
		t.Fatalf("expected append support and return cur in _qdApiNotepad:\n%s", res.Script)
	}
}

func TestConvertHAR_TopLevelRulesSliceECBAndAPIParams(t *testing.T) {
	harJSON := `{
  "log": {
    "version": "1.2",
    "entries": [
      {
        "checked": true,
        "comment": "获取毫秒时间戳(gatewayTimestamp)",
        "request": {
          "method": "GET",
          "url": "api://util/timestamp",
          "headers": [],
          "cookies": [],
          "queryString": []
        },
        "success_asserts": [{"re": "200", "from": "status"}],
        "failed_asserts": [],
        "extract_variables": [{"name": "ts_us", "re": "\"16位时间戳\":\\s*(\\d+)", "from": "content"}]
      },
      {
        "checked": true,
        "comment": "每日签到",
        "request": {
          "method": "GET",
          "url": "https://tspapph5.yadeaiot.com.cn/prod-wg/api/app/userappruleinfo/addsigninbyuseridNew",
          "headers": [
            {"name": "Authorization", "value": "Bearer {{token}}"},
            {"name": "gatewayTimestamp", "value": "{{ ts_us[:13] }}"},
            {"name": "gatewaySign", "value": "{{ regex_replace(aes_encrypt('gatewayTimestamp=' ~ ts_us[:13] ~ '&json={}', 'RFC1J02e116b45a0', 'ECB', ''), '\\\\s', '') }}"}
          ]
        },
        "success_asserts": [{"re": "200", "from": "status"}],
        "extract_variables": [{"name": "sign_enc", "re": "(.*)", "from": "content"}]
      },
      {
        "checked": true,
        "comment": "解密签到响应并校验业务码",
        "request": {
          "method": "POST",
          "url": "api://util/unicode",
          "postData": {
            "mimeType": "",
            "text": "html_unescape=false&content={{ urlencode(aes_decrypt(regex_replace(regex_replace(regex_replace(sign_enc, '%2B', '+'), '%2F', '/'), '%3D', '='), 'RFC1J02e116b45a0', 'ECB', '')) }}"
          }
        },
        "success_asserts": [
          {"re": "200", "from": "status"},
          {"re": "000000|120168", "from": "content"}
        ],
        "extract_variables": [
          {"name": "sign_msg", "re": "msg\\\\\":\\s*\\\\\"([^\\\\\"]+)", "from": "content"}
        ]
      },
      {
        "checked": true,
        "comment": "生成任务日志",
        "request": {
          "method": "POST",
          "url": "api://util/unicode",
          "postData": {
            "mimeType": "",
            "text": "html_unescape=false&content={{ urlencode('雅迪智行：' ~ sign_msg ~ '｜' ~ ternary(isSignin == '0', '今日已签到', '今日未签到')) }}"
          }
        },
        "success_asserts": [{"re": "200", "from": "status"}],
        "extract_variables": [
          {"name": "__log__", "re": "\"转换后\":\\s*\"(.*)\"", "from": "content"},
          {"name": "isSignin", "re": "isSignin\\\\\":\\s*(\\d+)", "from": "content"}
        ]
      }
    ]
  }
}`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Yadea Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}

	// Only "token" should be recognized as a user @param variable.
	if len(res.Variables) != 1 || res.Variables[0] != "token" {
		t.Fatalf("expected Variables=[\"token\"], got %v\n%s", res.Variables, res.Script)
	}
	for _, internalVar := range []string{"ts_us", "sign_enc", "sign_msg", "isSignin"} {
		if strings.Contains(res.Script, "@param {string} "+internalVar) {
			t.Fatalf("extracted variable %q should not be in @param:\n%s", internalVar, res.Script)
		}
		if !strings.Contains(res.Script, "let "+internalVar+` = "";`) {
			t.Fatalf("expected let %s = \"\"; in script:\n%s", internalVar, res.Script)
		}
	}

	// Verify slice syntax, gatewaySign args, and AES-ECB / timestamp helpers.
	if !strings.Contains(res.Script, `_qdSlice(ts_us, null, 13, null)`) {
		t.Fatalf("expected _qdSlice(ts_us, null, 13, null) in script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `"&json={}"`) || !strings.Contains(res.Script, `"RFC1J02e116b45a0", "ECB", "", "base64"`) {
		t.Fatalf("expected full aes_encrypt args in gatewaySign:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, `"16位时间戳"`) {
		t.Fatalf("expected 16位时间戳 in _qdApiTimestamp:\n%s", res.Script)
	}

	// Verify api:// query/postData preserved '%2B' inside Jinja and unwrapped outer urlencode().
	if !strings.Contains(res.Script, `_qdRegexReplace(sign_enc, "%2B", "+", 0, false, false)`) {
		t.Fatalf("expected %%2B preserved in regex_replace:\n%s", res.Script)
	}
	if strings.Contains(res.Script, `_qdUrlencode(`) {
		t.Fatalf("expected outer urlencode() unwrapped for api:// params:\n%s", res.Script)
	}

	// Verify top-level success_asserts and extract_variables were emitted.
	if !strings.Contains(res.Script, `000000|120168`) || !strings.Contains(res.Script, `console.log(__log__);`) {
		t.Fatalf("expected rule assertions and __log__ output in script:\n%s", res.Script)
	}

	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Fatalf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}
