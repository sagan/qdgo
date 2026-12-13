package qdimport_test

import (
	"context"
	"crypto/aes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/sagan/qdgo/internal/qdimport"
	"github.com/sagan/qdgo/internal/runner"
	"github.com/sagan/qdgo/internal/store"
)

func TestConvertedHelpersRuntimeExecution(t *testing.T) {
	// Convert a HAR that exercises api://util/timestamp, slice [:13],
	// AES-ECB encrypt/decrypt, and api://util/unicode with urlencode().
	harJSON := `[
		{
			"comment": "Get timestamp",
			"request": {"method": "GET", "url": "api://util/timestamp"},
			"success_asserts": [{"re": "200", "from": "status"}],
			"extract_variables": [{"name": "ts_us", "re": "\"16位时间戳\":\\s*(\\d+)", "from": "content"}]
		},
		{
			"comment": "Encrypt and decrypt via ECB + unicode API",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"postData": {
					"text": "html_unescape=false&content={{ urlencode(aes_decrypt(aes_encrypt('gatewayTimestamp=' ~ ts_us[:13] ~ '&json={}', 'RFC1J02e116b45a0', 'ECB', ''), 'RFC1J02e116b45a0', 'ECB', '')) }}"
				}
			},
			"success_asserts": [
				{"re": "200", "from": "status"},
				{"re": "gatewayTimestamp=\\d{13}&json=\\{\\}", "from": "content"}
			],
			"extract_variables": [{"name": "__log__", "re": "\"转换后\":\\s*\"(.*)\"", "from": "content"}]
		}
	]`

	entries, err := qdimport.ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := qdimport.ConvertHAR(entries, qdimport.ConvertOptions{Name: "Runtime ECB Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if len(res.Variables) != 0 {
		t.Fatalf("expected 0 user variables, got %v", res.Variables)
	}

	// Also verify AES-ECB ciphertext matches standard Go AES-ECB encryption.
	plaintext := []byte("gatewayTimestamp=1700000000000&json={}")
	key := []byte("RFC1J02e116b45a0")
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	padLen := 16 - (len(plaintext) % 16)
	padded := append(append([]byte{}, plaintext...), make([]byte, padLen)...)
	for i := len(plaintext); i < len(padded); i++ {
		padded[i] = byte(padLen)
	}
	expectedCipher := make([]byte, len(padded))
	for i := 0; i < len(padded); i += 16 {
		block.Encrypt(expectedCipher[i:i+16], padded[i:i+16])
	}
	expectedB64 := base64.StdEncoding.EncodeToString(expectedCipher)

	// Inject a runtime assertion checking the exact AES-ECB ciphertext too.
	script := strings.Replace(res.Script, "return 0;",
		`const _ecbTest = await _qdAesEncrypt("gatewayTimestamp=1700000000000&json={}", "RFC1J02e116b45a0", "ECB", "", "base64");`+"\n"+
			`  if (_ecbTest !== "`+expectedB64+`") throw new Error("ECB mismatch: " + _ecbTest);`+"\n"+
			`  return 0;`, 1)

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      "Runtime ECB Test",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    script,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	r := runner.NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("script failed: status=%q msg=%q\nscript:\n%s", logEntry.Status, logEntry.Message, script)
	}
}

func TestApiHelpersPythonJsonSpacing(t *testing.T) {
	harJSON := `[
		{
			"comment": "Unicode转换",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"data": "content=\\u4f60\\u597d"
			},
			"rule": {
				"success_asserts": [
					{"re": "200", "from": "status"},
					{"re": "\"状态\": \"200\"", "from": "content"}
				],
				"failed_asserts": [],
				"extract_variables": [
					{"name": "__log__", "re": "\"转换后\": \"(.*)\"", "from": "content"}
				]
			}
		},
		{
			"comment": "Timestamp",
			"request": {"method": "GET", "url": "api://util/timestamp"},
			"rule": {
				"success_asserts": [{"re": "\"13位时间戳\": \\d{13}", "from": "content"}]
			}
		},
		{
			"comment": "Urldecode",
			"request": {
				"method": "POST",
				"url": "api://util/urldecode",
				"data": "content=a%20b"
			},
			"rule": {
				"success_asserts": [{"re": "\"状态\": \"200\", \"转换后\": \"a b\"", "from": "content"}]
			}
		},
		{
			"comment": "Regex",
			"request": {
				"method": "POST",
				"url": "api://util/regex",
				"data": "p=(foo)&data=foobar"
			},
			"rule": {
				"success_asserts": [
					{"re": "\"状态\": \"OK\"", "from": "content"},
					{"re": "\"0\": \"foo\"", "from": "content"},
					{"re": "\"1\": \"foo\"", "from": "content"}
				]
			}
		},
		{
			"comment": "StrReplace",
			"request": {
				"method": "POST",
				"url": "api://util/string/replace",
				"data": "s=hello:world&p=hello&t=hi"
			},
			"rule": {
				"success_asserts": [{"re": "\"状态\": \"200\", \"转换后\": \"hi:world\"", "from": "content"}]
			}
		}
	]`

	entries, err := qdimport.ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := qdimport.ConvertHAR(entries, qdimport.ConvertOptions{Name: "API JSON Spacing Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	script := strings.Replace(res.Script, "return 0;",
		`if (__log__ !== "你好") throw new Error("unexpected __log__: " + __log__);`+"\n  return 0;", 1)

	task := store.Task{
		Name:      "API JSON Spacing Test",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    script,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	r := runner.NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("script failed: status=%q msg=%q\nscript:\n%s", logEntry.Status, logEntry.Message, script)
	}
}

func TestJinjaStatementsRuntimeExecution(t *testing.T) {
	// Exercises inline {% set %}, conditional {% set %} inside {% if %}/{% elif %}/{% else %},
	// {% set var %}...{% endset %}, {% for %} with loop.* & {% else %}, namespace(),
	// {% with %}, {% do %}, {% raw %}, {# comment #}, whitespace trimming ({%- -%}),
	// shadowing outer vars without TDZ, async calls inside inline {% set %},
	// |select('equalto', ...)|list|length, |min, and /pattern/g global extraction.
	harJSON := `[
		{
			"comment": "Step-level set",
			"request": {"method": "GET", "url": "{% set base = 10 %}"}
		},
		{
			"comment": "Global regex extraction via api://util/unicode",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"data": "content={\"list\":[{\"type\":\"签到奖励\"},{\"type\":\"访问他人空间奖励\"},{\"type\":\"访问他人空间奖励\"},{\"type\":\"访问个人空间奖励\"}]}"
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}],
				"extract_variables": [
					{"name": "log_types", "re": "/\\\\\"type\\\\\":\\\\\"([^\\\\\"]+)\\\\\"/g", "from": "content"}
				]
			}
		},
		{
			"comment": "Test inline set + select + min + ternary + shadowing + namespace + for/loop + block set + with + raw + comment",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"data": "html_unescape=false&content={# ignored comment #}{% set other_pts = [(log_types|default([])|select('equalto', '访问他人空间奖励')|list|length), 5]|min %}{% set own_pts = 5 if ('访问个人空间奖励' in (log_types|default([]))) else 0 %}{% set base = base + other_pts + own_pts %}{% if base >= 17 %}{% set grade = 'A' %}{% else %}{% set grade = 'B' %}{% endif %}{% set ns = namespace(sum=0) %}{% for n in [1, 2, 3, 4] if n > 1 %}{% set ns.sum = ns.sum + n %}{% endfor %}{% set items_str %}{%- for x in ['x', 'y'] -%}{{ loop.index }}:{{ x }}{% if not loop.last %},{% endif %}{%- endfor -%}{% endset %}{% set empty_str %}{% for z in [] %}nope{% else %}empty{% endfor %}{% endset %}{% with tag='ok' %}{% set w = tag|upper %}{% set arr = [] %}{% do arr.append(w) %}{{ (grade ~ '|' ~ base ~ '|' ~ other_pts ~ '|' ~ own_pts ~ '|' ~ ns.sum ~ '|' ~ items_str ~ '|' ~ empty_str ~ '|' ~ arr[0] ~ '|') }}{% endwith %}{% raw %}{{raw}}{% endraw %}"
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}],
				"extract_variables": [
					{"name": "__log__", "re": "\"转换后\": \"(.*)\"", "from": "content"}
				]
			}
		},
		{
			"comment": "Test async helper inside inline {% set %}",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"data": "content={% set h = sha1('abc') %}{{ h[:8] }}"
			},
			"rule": {
				"success_asserts": [{"re": "200", "from": "status"}],
				"extract_variables": [
					{"name": "hash_prefix", "re": "\"转换后\": \"(.*)\"", "from": "content"}
				]
			}
		}
	]`

	entries, err := qdimport.ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := qdimport.ConvertHAR(entries, qdimport.ConvertOptions{Name: "Jinja Statements Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if len(res.Variables) != 0 {
		t.Fatalf("expected 0 user variables, got %v\nscript:\n%s", res.Variables, res.Script)
	}

	wantLog := "A|17|2|5|9|1:x,2:y|empty|OK|{{raw}}"
	// sha1("abc") = a9993e364706816aba3e25717850c26c9cd0d89d
	wantHashPrefix := "a9993e36"

	script := strings.Replace(res.Script, "return 0;",
		`if (__log__ !== `+`"`+wantLog+`"`+`) throw new Error("unexpected __log__: " + __log__);`+"\n"+
			`  if (hash_prefix !== "`+wantHashPrefix+`") throw new Error("unexpected hash_prefix: " + hash_prefix);`+"\n"+
			`  return 0;`, 1)

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      "Jinja Statements Runtime Test",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    script,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	r := runner.NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("script failed: status=%q msg=%q\nscript:\n%s", logEntry.Status, logEntry.Message, script)
	}
}

func TestLoopIndex0AndGlobalExtractRuntimeExecution(t *testing.T) {
	harJSON := `[
		{
			"comment": "Prepare candidates",
			"request": {
				"method": "POST",
				"url": "api://util/unicode",
				"data": "content=id:101,id:202,id:303"
			},
			"rule": {
				"extract_variables": [
					{"name": "ids", "re": "/id:(\\d+)/g", "from": "content"}
				]
			}
		},
		{"request": {"method": "GET", "url": "{% set visited = '' %}"}},
		{"request": {"method": "GET", "url": "{% for _ in range(10) %}"}},
		{"request": {"method": "GET", "url": "{% if int(loop_index0) < len(ids) %}"}},
		{"request": {"method": "GET", "url": "{% set visited = visited ~ (',' if visited else '') ~ loop_index0 ~ ':' ~ ids[int(loop_index0)] %}"}},
		{"request": {"method": "GET", "url": "{% endif %}"}},
		{"request": {"method": "GET", "url": "{% endfor %}"}}
	]`

	entries, err := qdimport.ParseHAR([]byte(harJSON))
	if err != nil {
		t.Fatalf("ParseHAR failed: %v", err)
	}
	res, err := qdimport.ConvertHAR(entries, qdimport.ConvertOptions{Name: "Loop Meta Runtime Test"})
	if err != nil {
		t.Fatalf("ConvertHAR failed: %v", err)
	}
	if len(res.Variables) != 0 {
		t.Fatalf("expected 0 user variables, got %v\nscript:\n%s", res.Variables, res.Script)
	}

	script := strings.Replace(res.Script, "return 0;",
		`if (visited !== "0:101,1:202,2:303") throw new Error("unexpected visited: " + visited);`+"\n  return 0;", 1)

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      "Loop Meta Runtime Test",
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    script,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	r := runner.NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("script failed: status=%q msg=%q\nscript:\n%s", logEntry.Status, logEntry.Message, script)
	}
}
