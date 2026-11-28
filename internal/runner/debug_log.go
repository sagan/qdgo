package runner

import (
	"bytes"
	"fmt"
	"mime"
	"sort"
	"strings"
	"unicode/utf8"

	http "github.com/bogdanfinn/fhttp"
)

const maxDebugBodyBytes = 1 << 20 // 1 MiB

func formatHTTPHeadersOrdered(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	var b strings.Builder
	seen := make(map[string]bool)

	if order, ok := h[http.HeaderOrderKey]; ok {
		for _, rawKey := range order {
			if rawKey == http.HeaderOrderKey || rawKey == http.PHeaderOrderKey {
				continue
			}
			for k, vals := range h {
				if k == http.HeaderOrderKey || k == http.PHeaderOrderKey {
					continue
				}
				if strings.EqualFold(k, rawKey) && !seen[k] {
					seen[k] = true
					for _, v := range vals {
						b.WriteString(k)
						b.WriteString(": ")
						b.WriteString(v)
						b.WriteByte('\n')
					}
				}
			}
		}
	}

	var rest []string
	for k := range h {
		if k == http.HeaderOrderKey || k == http.PHeaderOrderKey || seen[k] {
			continue
		}
		rest = append(rest, k)
	}
	sort.Strings(rest)
	for _, k := range rest {
		for _, v := range h[k] {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func isTextResponseBody(contentType string, data []byte) bool {
	if len(data) == 0 {
		return true
	}

	mt := ""
	if strings.TrimSpace(contentType) != "" {
		if parsed, _, err := mime.ParseMediaType(contentType); err == nil {
			mt = strings.ToLower(strings.TrimSpace(parsed))
		} else {
			mt = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
		}
	}

	if mt != "" {
		if strings.HasPrefix(mt, "image/") ||
			strings.HasPrefix(mt, "audio/") ||
			strings.HasPrefix(mt, "video/") ||
			strings.HasPrefix(mt, "font/") ||
			mt == "application/octet-stream" ||
			mt == "application/pdf" ||
			mt == "application/zip" ||
			mt == "application/gzip" ||
			mt == "application/x-gzip" ||
			mt == "application/x-tar" ||
			mt == "application/wasm" {
			return false
		}

		if strings.HasPrefix(mt, "text/") ||
			mt == "application/json" ||
			strings.HasSuffix(mt, "+json") ||
			mt == "application/xml" ||
			strings.HasSuffix(mt, "+xml") ||
			mt == "application/javascript" ||
			mt == "application/x-javascript" ||
			mt == "application/ecmascript" ||
			mt == "application/x-www-form-urlencoded" ||
			mt == "application/xhtml+xml" {
			sample := data
			if len(sample) > 4096 {
				sample = sample[:4096]
			}
			return bytes.IndexByte(sample, 0) < 0
		}
	}

	// Unknown or missing Content-Type: inspect up to 4096 bytes.
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
		for len(sample) > 0 && !utf8.Valid(sample) {
			sample = sample[:len(sample)-1]
		}
	}
	return bytes.IndexByte(sample, 0) < 0 && utf8.Valid(sample)
}

func truncateUTF8Bytes(b []byte, maxBytes int) []byte {
	if len(b) <= maxBytes {
		return b
	}
	cut := b[:maxBytes]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func formatDebugHTTPExchange(
	tlsProfile string,
	req *http.Request,
	respStatusCode int,
	respStatus string,
	respHeader http.Header,
	respBody []byte,
	bodyTruncated bool,
) string {
	var b strings.Builder

	b.WriteString("=== Request ===\n")
	if req != nil {
		b.WriteString(req.Method)
		b.WriteByte(' ')
		if req.URL != nil {
			b.WriteString(req.URL.String())
		}
		b.WriteByte('\n')
		if tlsProfile != "" {
			b.WriteString("TLS-Profile: ")
			b.WriteString(tlsProfile)
			b.WriteByte('\n')
		}
		b.WriteString(formatHTTPHeadersOrdered(req.Header))
	}

	b.WriteString("\n=== Response ===\n")
	if respStatus != "" {
		b.WriteString("HTTP ")
		b.WriteString(respStatus)
		b.WriteByte('\n')
	} else if respStatusCode > 0 {
		fmt.Fprintf(&b, "HTTP %d\n", respStatusCode)
	}
	b.WriteString(formatHTTPHeadersOrdered(respHeader))

	b.WriteString("\n=== Response Body ===\n")
	if len(respBody) == 0 {
		b.WriteString("(empty)\n")
		return b.String()
	}

	ct := respHeader.Get("Content-Type")
	if !isTextResponseBody(ct, respBody) {
		if ct == "" {
			ct = "unknown"
		}
		fmt.Fprintf(&b, "[binary body omitted: %d bytes, content-type: %s]\n", len(respBody), ct)
		return b.String()
	}

	if len(respBody) > maxDebugBodyBytes {
		bodyTruncated = true
		respBody = truncateUTF8Bytes(respBody, maxDebugBodyBytes)
	}
	b.Write(respBody)
	if !strings.HasSuffix(string(respBody), "\n") {
		b.WriteByte('\n')
	}
	if bodyTruncated {
		b.WriteString("...(truncated at 1 MiB)\n")
	}
	return b.String()
}
