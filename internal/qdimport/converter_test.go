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

func TestConvertHAR_DJITemplateWithInlineSetSelectGlobalRegexAndLoopMeta(t *testing.T) {
	harJSON := `[
    {
        "comment": "基础签到：获取登录信息并提取用户资料",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/api/v2/users/login-info?device=desktop&t={{ multiply(timestamp('float'), 1000)|int }}",
            "headers": [
                {"name": "Referer", "value": "https://bbs.dji.com/"},
                {"name": "Cookie", "value": "{{cookie}}"}
            ],
            "cookies": []
        },
        "rule": {
            "success_asserts": [
                {"re": "200", "from": "status"},
                {"re": "\"item\":\\s*\\{", "from": "content"}
            ],
            "failed_asserts": [
                {"re": "\"item\":\\s*null|您需要先登录", "from": "content"}
            ],
            "extract_variables": [
                {"name": "uid", "re": "\"id\":\\s*(\\d+)", "from": "content"},
                {"name": "uuid", "re": "\"uuid\":\\s*\"([^\"]+)\"", "from": "content"},
                {"name": "username", "re": "\"name\":\\s*\"([^\"]+)\"", "from": "content"},
                {"name": "start_credits", "re": "\"credits\":\\s*(\\d+)", "from": "content"},
                {"name": "login_signed", "re": "\"signed\":\\s*(true|false)", "from": "content"}
            ]
        }
    },
    {
        "comment": "基础签到：查询签到状态",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/api/v2/home/paulsigns/user?device=desktop&t={{ multiply(timestamp('float'), 1000)|int }}",
            "headers": [
                {"name": "Cookie", "value": "{{cookie}}"}
            ]
        },
        "rule": {
            "success_asserts": [
                {"re": "200", "from": "status"},
                {"re": "\"signed\":\\s*(true|false)", "from": "content"}
            ],
            "failed_asserts": [{"re": "您需要先登录", "from": "content"}],
            "extract_variables": [
                {"name": "pre_signed", "re": "\"signed\":\\s*(true|false)", "from": "content"},
                {"name": "sign_days", "re": "\"days\":\\s*(\\d+)", "from": "content"},
                {"name": "sign_lasted", "re": "\"lasted\":\\s*(\\d+)", "from": "content"}
            ]
        }
    },
    {
        "request": {"method": "GET", "url": "{% if pre_signed != \"true\" %}"}
    },
    {
        "comment": "基础签到：执行每日签到",
        "request": {
            "method": "POST",
            "url": "https://bbs.dji.com/api/v2/home/paulsigns/sign?device=desktop",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}],
            "data": ""
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "sign_success", "re": "\"success\":\\s*(\\w+)", "from": "content"},
                {"name": "increased", "re": "\"increased\":\\s*(\\d+)", "from": "content"}
            ]
        }
    },
    {
        "request": {"method": "GET", "url": "{% endif %}"}
    },
    {
        "comment": "空间访问积分：访问自己的个人空间",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/pro/user-center?uid={{uid}}&uuid={{uuid}}&do=thread",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}]
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "own_space_status", "re": "(\\d+)", "from": "status"}
            ]
        }
    },
    {
        "comment": "空间访问积分：获取公开帖子列表并提取他人空间候选",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/api/v2/forum/thread/list?device=desktop&limit=10",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}]
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "author_uids", "re": "/\"author\":\\{\"id\":(\\d+),\"uuid\":\"[^\"]+\"/g", "from": "content"},
                {"name": "author_uuids", "re": "/\"author\":\\{\"id\":\\d+,\"uuid\":\"([^\"]+)\"/g", "from": "content"}
            ]
        }
    },
    {"request": {"method": "GET", "url": "{% for _ in range(10) %}"}},
    {"request": {"method": "GET", "url": "{% if int(loop_index0) < len(author_uids) and int(loop_index0) < len(author_uuids) %}"}},
    {
        "comment": "空间访问积分：访问他人个人空间",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/pro/user-center?uid={{author_uids[int(loop_index0)]}}&uuid={{author_uuids[int(loop_index0)]}}",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}]
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "other_space_status", "re": "(\\d+)", "from": "status"}
            ]
        }
    },
    {"request": {"method": "GET", "url": "{% endif %}"}},
    {"request": {"method": "GET", "url": "{% endfor %}"}},
    {
        "comment": "获取最终积分",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/api/v2/users/login-info?device=desktop&t={{ multiply(timestamp('float'), 1000)|int }}",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}]
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "final_credits", "re": "\"credits\":\\s*(\\d+)", "from": "content"},
                {"name": "final_signed", "re": "\"signed\":\\s*(true|false)", "from": "content"}
            ]
        }
    },
    {
        "comment": "积分账本：获取最近任务奖励记录",
        "request": {
            "method": "GET",
            "url": "https://bbs.dji.com/api/v2/users/credits/logs?device=desktop&page=1&page_size=20",
            "headers": [{"name": "Cookie", "value": "{{cookie}}"}]
        },
        "rule": {
            "success_asserts": [{"re": "200", "from": "status"}],
            "extract_variables": [
                {"name": "credit_log_types", "re": "/\"type\":\\s*\"([^\"]+)\"/g", "from": "content"},
                {"name": "credit_log_changes", "re": "/\"changeCredits\":\\s*(-?\\d+)/g", "from": "content"},
                {"name": "credit_log_balances", "re": "/\"availableCredits\":\\s*(\\d+)/g", "from": "content"}
            ]
        }
    },
    {
        "comment": "生成多行日志",
        "request": {
            "method": "POST",
            "url": "api://util/unicode",
            "headers": [{"name": "Content-Type", "value": "application/x-www-form-urlencoded"}],
            "data": "html_unescape=false&content={% set final_points = final_credits|default('0')|int %}{% set other_ok_count = [author_uids|default([])|length, author_uuids|default([])|length, 10]|min %}{% set other_points = [((credit_log_types|default([]))|select('equalto', '访问他人空间奖励')|list|length), 5]|min %}{% set own_points = 5 if ('访问个人空间奖励' in (credit_log_types|default([])) or '登录奖励' in (credit_log_types|default([])) or own_space_status|default('0')|int == 200) else 0 %}{% set sign_ok = final_signed|default(pre_signed|default(login_signed|default('false'))) == 'true' %}{% set sign_points = 2 if sign_ok and ('签到奖励' in (credit_log_types|default([])) or (sign_success|default('false')) == 'true') else 0 %}{% set ledger_points = sign_points + own_points + other_points %}{% set display_start = (final_points - ledger_points) if ledger_points > 0 else start_credits|default('?') %}{% set own_ok = own_space_status|default('0')|int == 200 or own_points > 0 %}{% set task_status = '完成' if sign_ok and own_ok and other_ok_count >= 10 else ('部分完成' if sign_ok or own_ok or other_ok_count > 0 else '失败') %}{{ ('【个人信息】\\r\\n' ~ '用户：【' ~ (username|default('')) ~ '】 UID：【' ~ (uid|default('')) ~ '】\\r\\n' ~ '任务情况：【' ~ task_status ~ '】 连签天数：【' ~ (sign_days|default('?')) ~ '】\\r\\n\\r\\n' ~ '【任务情况】\\r\\n' ~ '签到：【' ~ ('成功' if sign_ok else '失败') ~ '】\\r\\n' ~ '个人空间：【' ~ ('成功' if own_ok else '失败') ~ '】\\r\\n' ~ '他人空间：【成功' ~ other_ok_count ~ '次】\\r\\n\\r\\n' ~ '【积分情况】\\r\\n' ~ '积分变化：【' ~ display_start ~ ' -> ' ~ (final_credits|default('?')) ~ '】\\r\\n' ~ '账本拆分：【签到 +' ~ sign_points ~ '；个人空间 +' ~ own_points ~ '；他人空间 +' ~ other_points ~ '】')|urlencode }}"
        },
        "rule": {
            "success_asserts": [
                {"re": "200", "from": "status"},
                {"re": "\"状态\": \"200\"", "from": "content"}
            ],
            "extract_variables": [
                {"name": "__log__", "re": "\"转换后\": \"([\\s\\S]*?)\",\\s*\"状态\"", "from": "content"}
            ]
        }
    }
]`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "DJI BBS"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}

	// None of the {% set %} local variables should be falsely detected as user @param env vars.
	if len(res.Variables) != 0 {
		t.Fatalf("expected 0 user variables, got %v\nscript:\n%s", res.Variables, res.Script)
	}
	// Raw Jinja {% ... %} tags must not remain in the generated JS.
	if strings.Contains(res.Script, "{%") || strings.Contains(res.Script, "%}") {
		t.Fatalf("raw Jinja statements remained in generated JS:\n%s", res.Script)
	}
	// Verify loop_index0 is actually updated inside the for loop.
	if !strings.Contains(res.Script, "loop_index0 = String(_i_") {
		t.Fatalf("expected loop_index0 to be updated in for loop:\n%s", res.Script)
	}
	// Verify global regex extraction helper is used for /.../g rules.
	if !strings.Contains(res.Script, "_qdRegexExtract(") {
		t.Fatalf("expected _qdRegexExtract for /.../g extract_variables:\n%s", res.Script)
	}
	// Verify select('equalto', ...) filter is transpiled to _qdSelect.
	if !strings.Contains(res.Script, "_qdSelect(") {
		t.Fatalf("expected _qdSelect for |select('equalto', ...):\n%s", res.Script)
	}
	// Verify outer |urlencode was unwrapped for api://util/unicode content param.
	if strings.Contains(res.Script, "_qdUrlencode(") {
		t.Fatalf("expected outer |urlencode unwrapped for api:// param:\n%s", res.Script)
	}
	// Verify standalone JS parses cleanly.
	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Fatalf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}

func TestConvertHAR_JinjaStatementsAndStepLevelSet(t *testing.T) {
	harJSON := `[
		{
			"request": {"method": "GET", "url": "{% set total = 0 %}"}
		},
		{
			"request": {"method": "GET", "url": "{% set total = total + 1 %}"}
		},
		{
			"comment": "Inline if/else URL should not be mistaken for standalone control tag",
			"request": {
				"method": "GET",
				"url": "{% if env_mode == 'v2' %}https://api.example.com/v2{% else %}https://api.example.com/v1{% endif %}"
			}
		}
	]`
	entries, err := ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := ConvertHAR(entries, ConvertOptions{Name: "Step Set Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}

	if len(res.Variables) != 1 || res.Variables[0] != "env_mode" {
		t.Fatalf("expected Variables=[\"env_mode\"], got %v\n%s", res.Variables, res.Script)
	}
	if strings.Contains(res.Script, "@param {string} total") {
		t.Fatalf("step-level set variable 'total' should not be in @param:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "total = 0;") || !strings.Contains(res.Script, "total = (total + 1);") {
		t.Fatalf("expected step-level set assignments in script:\n%s", res.Script)
	}
	if !strings.Contains(res.Script, "await fetch(") {
		t.Fatalf("expected inline if/else URL to be emitted as fetch() call:\n%s", res.Script)
	}
	if _, err := parser.ParseFile(nil, "", res.Script, 0); err != nil {
		t.Fatalf("generated JS failed to parse: %v\n%s", err, res.Script)
	}
}
