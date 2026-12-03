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
