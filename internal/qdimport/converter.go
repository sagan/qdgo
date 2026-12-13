package qdimport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// standardBrowserHeaders are automatically managed by qdgo's TLS fetch client
// and are dropped during HAR import unless they contain Jinja variables.
var standardBrowserHeaders = map[string]bool{
	"host":                        true,
	"connection":                  true,
	"keep-alive":                  true,
	"proxy-connection":            true,
	"content-length":              true,
	"transfer-encoding":           true,
	"upgrade-insecure-requests":   true,
	"user-agent":                  true,
	"accept":                      true,
	"accept-encoding":             true,
	"accept-language":             true,
	"accept-charset":              true,
	"sec-ch-ua":                   true,
	"sec-ch-ua-mobile":            true,
	"sec-ch-ua-platform":          true,
	"sec-ch-ua-arch":              true,
	"sec-ch-ua-bitness":           true,
	"sec-ch-ua-full-version":      true,
	"sec-ch-ua-full-version-list": true,
	"sec-ch-ua-model":             true,
	"sec-ch-ua-platform-version":  true,
	"sec-fetch-site":              true,
	"sec-fetch-mode":              true,
	"sec-fetch-user":              true,
	"sec-fetch-dest":              true,
	"cache-control":               true,
	"pragma":                      true,
	"dnt":                         true,
	"te":                          true,
	"priority":                    true,
	"sec-purpose":                 true,
}

// ParseHAR parses either QD's array-based HAR format or standard HAR 1.2 JSON (or base64-encoded JSON).
func ParseHAR(raw []byte) ([]HAREntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty HAR content")
	}

	// If not starting with '[' or '{', try base64 decoding first (as used in tpls_history.json content).
	if trimmed[0] != '[' && trimmed[0] != '{' {
		if decoded, err := decodeBase64Flexible(string(trimmed)); err == nil {
			dt := bytes.TrimSpace(decoded)
			if len(dt) > 0 && (dt[0] == '[' || dt[0] == '{') {
				trimmed = dt
			}
		}
	}

	if trimmed[0] == '[' {
		var entries []HAREntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("invalid QD HAR array: %w", err)
		}
		if len(entries) == 0 {
			return nil, errors.New("HAR template contains no entries")
		}
		return entries, nil
	}

	if trimmed[0] == '{' {
		var std HARStandardFile
		if err := json.Unmarshal(trimmed, &std); err != nil {
			return nil, fmt.Errorf("invalid HAR JSON: %w", err)
		}
		if len(std.Log.Entries) == 0 {
			return nil, errors.New("HAR log.entries is empty")
		}
		return std.Log.Entries, nil
	}

	return nil, errors.New("unrecognized HAR format: expected JSON array or HAR object")
}

func decodeBase64Flexible(s string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if b, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(clean)
}

// ConvertHAR converts parsed QD HAR entries into a qdgo native JavaScript template.
func ConvertHAR(entries []HAREntry, opts ConvertOptions) (ConvertResult, error) {
	if len(entries) == 0 {
		return ConvertResult{}, errors.New("no HAR entries to convert")
	}

	ctx := newTranspileCtx()

	// Pass 1: Pre-register all extracted variables, step-level set variables, and loop variables
	// so they are not misclassified as user-provided process.env variables.
	for _, entry := range entries {
		if entry.Checked != nil && !*entry.Checked {
			continue
		}
		if rule := entry.effectiveRule(); rule != nil {
			for _, ex := range rule.ExtractVariables {
				if ex.Name != "" {
					ctx.extractedVars[ex.Name] = true
				}
			}
		}
		if tag, ok := parseControlTag(entry.Request.URL); ok {
			switch {
			case strings.HasPrefix(tag, "for "):
				if targets, _, _, ok := parseInlineForHeader(strings.TrimSpace(strings.TrimPrefix(tag, "for "))); ok {
					for _, t := range targets {
						ctx.loopVars[t] = true
					}
				}
			case strings.HasPrefix(tag, "set "):
				rest := strings.TrimSpace(strings.TrimPrefix(tag, "set "))
				if lhs, _, hasEq := splitTopLevelAssign(rest); hasEq {
					if !strings.Contains(lhs, ".") || strings.Contains(lhs, ",") {
						for _, t := range parseTargetList(lhs) {
							ctx.extractedVars[t] = true
						}
					}
				}
			}
		}
	}

	// Pass 2: Transpile each step into JS statements.
	var bodyLines []string
	indent := 0
	loopDepth := 0

	emit := func(line string) {
		if line == "" {
			bodyLines = append(bodyLines, "")
			return
		}
		pad := strings.Repeat("  ", indent)
		for _, sub := range strings.Split(line, "\n") {
			if sub == "" {
				bodyLines = append(bodyLines, "")
			} else {
				bodyLines = append(bodyLines, pad+sub)
			}
		}
	}

	for idx, entry := range entries {
		if entry.Checked != nil && !*entry.Checked {
			continue
		}
		rawURL := strings.TrimSpace(entry.Request.URL)
		if rawURL == "" {
			continue
		}

		// Check control-flow tags: {% ... %}
		if tag, ok := parseControlTag(rawURL); ok {
			switch {
			case strings.HasPrefix(tag, "for "):
				targets, iterExpr, filterExpr, ok := parseInlineForHeader(strings.TrimSpace(strings.TrimPrefix(tag, "for ")))
				if ok {
					jsIter := ctx.transpileExpr(iterExpr)
					loopDepth++
					needLoopMeta := loopBodyUsesLoopMeta(entries, idx)
					if needLoopMeta {
						ctx.usesLoopMeta = true
						arrVar := fmt.Sprintf("_arr_%d", idx)
						idxVar := fmt.Sprintf("_i_%d", idx)
						emit(fmt.Sprintf("const %s = Array.from(%s ?? []);", arrVar, jsIter))
						emit(fmt.Sprintf("for (let %s = 0; %s < %s.length; %s++) {", idxVar, idxVar, arrVar, idxVar))
						indent++
						if len(targets) == 1 {
							emit(fmt.Sprintf("const %s = %s[%s];", targets[0], arrVar, idxVar))
						} else {
							emit(fmt.Sprintf("const [%s] = %s[%s];", strings.Join(targets, ", "), arrVar, idxVar))
						}
						emit(fmt.Sprintf("loop_length = String(%s.length);", arrVar))
						emit(fmt.Sprintf("loop_index0 = String(%s);", idxVar))
						emit(fmt.Sprintf("loop_index = String(%s + 1);", idxVar))
						emit(fmt.Sprintf("loop_revindex0 = String(%s.length - 1 - %s);", arrVar, idxVar))
						emit(fmt.Sprintf("loop_revindex = String(%s.length - %s);", arrVar, idxVar))
						emit(fmt.Sprintf("loop_first = %s === 0 ? \"True\" : \"False\";", idxVar))
						emit(fmt.Sprintf("loop_last = %s === %s.length - 1 ? \"True\" : \"False\";", idxVar, arrVar))
						emit(fmt.Sprintf("loop_depth = %q;", strconv.Itoa(loopDepth)))
						emit(fmt.Sprintf("loop_depth0 = %q;", strconv.Itoa(loopDepth-1)))
					} else {
						if len(targets) == 1 {
							emit(fmt.Sprintf("for (const %s of (%s ?? [])) {", targets[0], jsIter))
						} else {
							emit(fmt.Sprintf("for (const [%s] of (%s ?? [])) {", strings.Join(targets, ", "), jsIter))
						}
						indent++
					}
					if filterExpr != "" {
						emit(fmt.Sprintf("if (!(%s)) continue;", ctx.transpileExpr(filterExpr)))
					}
				}
			case strings.HasPrefix(tag, "while "):
				condSrc := strings.TrimSpace(strings.TrimPrefix(tag, "while "))
				jsCond := ctx.transpileExpr(condSrc)
				loopDepth++
				if loopBodyUsesLoopMeta(entries, idx) {
					ctx.usesLoopMeta = true
					idxVar := fmt.Sprintf("_wi_%d", idx)
					emit(fmt.Sprintf("let %s = 0;", idxVar))
					emit(fmt.Sprintf("while (%s) {", jsCond))
					indent++
					emit(fmt.Sprintf("loop_index0 = String(%s);", idxVar))
					emit(fmt.Sprintf("loop_index = String(%s + 1);", idxVar))
					emit(fmt.Sprintf("loop_depth = %q;", strconv.Itoa(loopDepth)))
					emit(fmt.Sprintf("loop_depth0 = %q;", strconv.Itoa(loopDepth-1)))
					emit(fmt.Sprintf("%s++;", idxVar))
				} else {
					emit(fmt.Sprintf("while (%s) {", jsCond))
					indent++
				}
			case strings.HasPrefix(tag, "set "):
				rest := strings.TrimSpace(strings.TrimPrefix(tag, "set "))
				if lhs, rhs, hasEq := splitTopLevelAssign(rest); hasEq {
					if strings.Contains(lhs, ".") && !strings.Contains(lhs, ",") {
						emit(fmt.Sprintf("%s = %s;", ctx.transpileAttrTarget(lhs), ctx.transpileExpr(rhs)))
					} else {
						targets := parseTargetList(lhs)
						if len(targets) == 1 {
							emit(fmt.Sprintf("%s = %s;", targets[0], ctx.transpileExpr(rhs)))
						} else if len(targets) > 1 {
							rhsSrc := rhs
							if findTopLevelChar(rhsSrc, ',') >= 0 {
								rhsSrc = "[" + rhsSrc + "]"
							}
							emit(fmt.Sprintf("[%s] = Array.from(%s ?? []);", strings.Join(targets, ", "), ctx.transpileExpr(rhsSrc)))
						}
					}
				}
			case strings.HasPrefix(tag, "do "):
				exprSrc := strings.TrimSpace(strings.TrimPrefix(tag, "do "))
				if exprSrc != "" {
					emit(ctx.transpileExpr(exprSrc) + ";")
				}
			case tag == "break":
				emit("break;")
			case tag == "continue":
				emit("continue;")
			case strings.HasPrefix(tag, "if "):
				condSrc := strings.TrimSpace(strings.TrimPrefix(tag, "if "))
				emit(fmt.Sprintf("if (%s) {", ctx.transpileExpr(condSrc)))
				indent++
			case strings.HasPrefix(tag, "elif "):
				if indent > 0 {
					indent--
				}
				condSrc := strings.TrimSpace(strings.TrimPrefix(tag, "elif "))
				emit(fmt.Sprintf("} else if (%s) {", ctx.transpileExpr(condSrc)))
				indent++
			case tag == "else":
				if indent > 0 {
					indent--
				}
				emit("} else {")
				indent++
			case tag == "endfor" || tag == "endwhile":
				if indent > 0 {
					indent--
				}
				if loopDepth > 0 {
					loopDepth--
				}
				emit("}")
			case tag == "endif":
				if indent > 0 {
					indent--
				}
				emit("}")
			}
			continue
		}

		if entry.Comment != "" {
			emit("// " + strings.ReplaceAll(entry.Comment, "\n", " "))
		}

		// Handle api:// internal QD APIs
		if strings.HasPrefix(strings.ToLower(rawURL), "api://") {
			transpileAPIStep(ctx, entry, idx, emit)
			continue
		}

		// Standard HTTP request
		transpileHTTPStep(ctx, entry, idx, emit)
	}

	for indent > 0 {
		indent--
		emit("}")
	}
	if ctx.usedHelpers["_qdApiNotepad"] {
		emit("return Object.keys(_qdUpdateEnv).length > 0 ? { exit_status: 0, update_env: _qdUpdateEnv } : 0;")
	} else {
		emit("return 0;")
	}

	// Pass 3: Assemble final JS script
	userVars := ctx.sortedUserVars()
	rawName := strings.TrimSpace(opts.Name)
	if rawName == "" {
		rawName = "Imported QD Template"
	}
	docTitle := strings.ReplaceAll(rawName, "*/", "* /")

	var out strings.Builder

	// JSDoc header
	out.WriteString("/**\n")
	out.WriteString(" * " + docTitle + "\n")
	if len(userVars) > 0 {
		out.WriteString(" *\n")
		for _, v := range userVars {
			out.WriteString(fmt.Sprintf(" * @param {string} %s\n", v))
		}
	}
	out.WriteString(" */\n\n")

	var inner strings.Builder

	// User env variables
	for _, v := range userVars {
		inner.WriteString(fmt.Sprintf("const %s = process.env.%s ?? \"\";\n", v, v))
	}
	if len(userVars) > 0 {
		inner.WriteString("\n")
	}

	// Extracted variables
	if len(ctx.extractedVars) > 0 {
		extNames := make([]string, 0, len(ctx.extractedVars))
		for k := range ctx.extractedVars {
			extNames = append(extNames, k)
		}
		sort.Strings(extNames)
		for _, k := range extNames {
			if !ctx.userVars[k] {
				inner.WriteString(fmt.Sprintf("let %s = \"\";\n", k))
			}
		}
		inner.WriteString("\n")
	}

	// Loop metadata vars if used
	if ctx.usesLoopMeta {
		inner.WriteString("let loop_length = \"0\", loop_index = \"0\", loop_index0 = \"0\", loop_revindex = \"0\", loop_revindex0 = \"0\", loop_first = \"False\", loop_last = \"False\", loop_depth = \"0\", loop_depth0 = \"0\";\n\n")
	}
	if ctx.usedHelpers["_qdApiNotepad"] {
		inner.WriteString("const _qdUpdateEnv = {};\n\n")
	}

	// Unsupported dummy functions
	var unsupportedList []string
	if len(ctx.unsupportedAPIs) > 0 {
		fnNames := make([]string, 0, len(ctx.unsupportedAPIs))
		for fn := range ctx.unsupportedAPIs {
			fnNames = append(fnNames, fn)
			unsupportedList = append(unsupportedList, ctx.unsupportedAPIs[fn])
		}
		sort.Strings(fnNames)
		sort.Strings(unsupportedList)
		for _, fn := range fnNames {
			inner.WriteString(fmt.Sprintf("function %s() { throw new Error(\"not supported\"); }\n", fn))
		}
		inner.WriteString("\n")
	}

	// Native JS helpers (only those used)
	if helpers := emitUsedHelpers(ctx.usedHelpers); helpers != "" {
		inner.WriteString(helpers)
		inner.WriteString("\n\n")
	}

	// Main steps
	inner.WriteString(strings.Join(bodyLines, "\n"))

	out.WriteString("(async () => {\n")
	out.WriteString("  globalThis.process = globalThis.process || {};\n")
	out.WriteString("  process.env = process.env || {};\n")
	for _, line := range strings.Split(strings.TrimRight(inner.String(), "\n"), "\n") {
		if line == "" {
			out.WriteString("\n")
		} else {
			out.WriteString("  " + line + "\n")
		}
	}
	out.WriteString("})();\n")

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "Imported QD Template"
	}
	broken := len(ctx.unsupportedAPIs) > 0
	if broken && !strings.HasPrefix(name, "(broken) ") {
		name = "(broken) " + name
	}

	note := buildTemplateNote(opts, userVars, unsupportedList)

	return ConvertResult{
		Name:            name,
		Type:            "js",
		Script:          out.String(),
		Note:            note,
		Variables:       userVars,
		Broken:          broken,
		UnsupportedAPIs: unsupportedList,
	}, nil
}

func buildTemplateNote(opts ConvertOptions, userVars, unsupported []string) string {
	var parts []string
	if c := strings.TrimSpace(opts.Comments); c != "" {
		c = strings.ReplaceAll(c, "<br>", "\n")
		c = strings.ReplaceAll(c, "<br/>", "\n")
		c = strings.ReplaceAll(c, "<br />", "\n")
		parts = append(parts, c)
	}
	var meta []string
	if opts.Author != "" {
		meta = append(meta, "Author: "+opts.Author)
	}
	if opts.URL != "" {
		meta = append(meta, "Source: "+opts.URL)
	}
	if opts.CommentURL != "" {
		meta = append(meta, "Discussion: "+opts.CommentURL)
	}
	if len(userVars) > 0 {
		meta = append(meta, "Env vars: "+strings.Join(userVars, ", "))
	}
	if len(unsupported) > 0 {
		meta = append(meta, "Unsupported QD APIs: "+strings.Join(unsupported, ", "))
	}
	if len(meta) > 0 {
		parts = append(parts, strings.Join(meta, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

var loopMetaVarRe = regexp.MustCompile(`\bloop_(?:length|index0?|revindex0?|first|last|depth0?)\b`)

func entryContainsLoopMeta(entry HAREntry) bool {
	if loopMetaVarRe.MatchString(entry.Request.URL) {
		return true
	}
	for _, h := range entry.Request.Headers {
		if loopMetaVarRe.MatchString(h.Value) {
			return true
		}
	}
	if body := extractRequestBody(entry.Request); body != "" && loopMetaVarRe.MatchString(body) {
		return true
	}
	if rule := entry.effectiveRule(); rule != nil {
		for _, item := range rule.SuccessAsserts {
			if loopMetaVarRe.MatchString(item.Re) {
				return true
			}
		}
		for _, item := range rule.FailedAsserts {
			if loopMetaVarRe.MatchString(item.Re) {
				return true
			}
		}
		for _, item := range rule.ExtractVariables {
			if loopMetaVarRe.MatchString(item.Re) {
				return true
			}
		}
	}
	return false
}

func loopBodyUsesLoopMeta(entries []HAREntry, startIdx int) bool {
	depth := 1
	for i := startIdx + 1; i < len(entries); i++ {
		e := entries[i]
		if e.Checked != nil && !*e.Checked {
			continue
		}
		if tag, ok := parseControlTag(e.Request.URL); ok {
			if strings.HasPrefix(tag, "for ") || strings.HasPrefix(tag, "while ") {
				depth++
			} else if tag == "endfor" || tag == "endwhile" {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		if entryContainsLoopMeta(e) {
			return true
		}
	}
	return false
}

func parseControlTag(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if strings.HasPrefix(trimmed, "{%") && strings.HasSuffix(trimmed, "%}") {
		if findJinjaTagEnd(trimmed, 2, '%') == len(trimmed)-2 {
			inner := trimmed[2 : len(trimmed)-2]
			inner = strings.TrimPrefix(inner, "-")
			inner = strings.TrimSuffix(inner, "-")
			return strings.TrimSpace(inner), true
		}
	}
	return "", false
}

func extractRequestBody(req HARRequest) string {
	if len(req.Data) > 0 {
		var s string
		if err := json.Unmarshal(req.Data, &s); err == nil {
			return s
		}
		trimmed := strings.TrimSpace(string(req.Data))
		if trimmed != "null" && trimmed != `""` {
			return trimmed
		}
	}
	if req.PostData != nil {
		if req.PostData.Text != "" {
			return req.PostData.Text
		}
		if len(req.PostData.Params) > 0 {
			vals := make([]string, 0, len(req.PostData.Params))
			for _, p := range req.PostData.Params {
				vals = append(vals, url.QueryEscape(p.Name)+"="+url.QueryEscape(p.Value))
			}
			return strings.Join(vals, "&")
		}
	}
	return ""
}

func transpileAPIStep(ctx *transpileCtx, entry HAREntry, idx int, emit func(string)) {
	rawURL := strings.TrimSpace(entry.Request.URL)
	bodyStr := extractRequestBody(entry.Request)

	// Parse api://path?query
	withoutScheme := rawURL[len("api://"):]
	apiPath := withoutScheme
	rawQuery := ""
	if qIdx := strings.IndexByte(withoutScheme, '?'); qIdx >= 0 {
		apiPath = withoutScheme[:qIdx]
		rawQuery = withoutScheme[qIdx+1:]
	}
	apiPath = strings.Trim(apiPath, "/")

	// Handle api://util/delay or api://util/delay/<seconds>
	if apiPath == "util/delay" || strings.HasPrefix(apiPath, "util/delay/") {
		secExpr := "1"
		if strings.HasPrefix(apiPath, "util/delay/") {
			secPart := strings.TrimPrefix(apiPath, "util/delay/")
			secExpr = ctx.transpileTemplateString(secPart)
			// If it's a plain numeric string literal like "1.5", emit bare number 1.5
			if unq, err := strconv.Unquote(secExpr); err == nil {
				if _, fErr := strconv.ParseFloat(unq, 64); fErr == nil {
					secExpr = unq
				}
			}
		} else if rawQuery != "" {
			params := parseRawQueryPairs(rawQuery)
			if v, ok := params["seconds"]; ok {
				secExpr = ctx.transpileTemplateString(v)
				if unq, err := strconv.Unquote(secExpr); err == nil {
					if _, fErr := strconv.ParseFloat(unq, 64); fErr == nil {
						secExpr = unq
					}
				}
			}
		}
		emit(fmt.Sprintf("await new Promise(resolve => setTimeout(resolve, %s * 1000));", secExpr))
		return
	}

	// Build params object from query string and form-urlencoded body
	var paramsExpr string
	if apiPath == "util/toolbox/notepad" {
		paramsExpr = buildNotepadParamsObject(ctx, rawQuery, bodyStr)
	} else {
		paramsExpr = buildAPIParamsObject(ctx, rawQuery, bodyStr)
	}

	var helperName string
	switch apiPath {
	case "util/unicode":
		helperName = "_qdApiUnicode"
	case "util/urldecode":
		helperName = "_qdApiUrldecode"
	case "util/regex":
		helperName = "_qdApiRegex"
	case "util/string/replace":
		helperName = "_qdApiStrReplace"
	case "util/timestamp":
		helperName = "_qdApiTimestamp"
	case "util/toolbox/notepad":
		helperName = "_qdApiNotepad"
	case "util/dddd/ocr", "util/dddd/det":
		ctx.usedHelpers["_qdApiOcr"] = true
		textVar := fmt.Sprintf("_text_%d", idx)
		emit(fmt.Sprintf("const %s = await _qdApiOcr(%s);", textVar, paramsExpr))
		if rule := entry.effectiveRule(); rule != nil {
			emitRuleChecks(ctx, rule, `"200"`, textVar, `""`, `""`, emit)
		}
		return
	case "util/dddd/slide":
		ctx.markUnsupported("slide", "api://util/dddd/slide")
		emit("slide();")
		return
	case "util/gb2312":
		ctx.markUnsupported("gb2312", "api://util/gb2312")
		emit("gb2312();")
		return
	case "util/rsa":
		ctx.markUnsupported("rsa", "api://util/rsa")
		emit("rsa();")
		return
	default:
		parts := strings.Split(apiPath, "/")
		fnName := sanitizeJSIdent(parts[len(parts)-1])
		if fnName == "" {
			fnName = "unsupportedApi"
		}
		ctx.markUnsupported(fnName, "api://"+apiPath)
		emit(fnName + "();")
		return
	}

	ctx.usedHelpers[helperName] = true
	textVar := fmt.Sprintf("_text_%d", idx)
	emit(fmt.Sprintf("const %s = %s(%s);", textVar, helperName, paramsExpr))

	if rule := entry.effectiveRule(); rule != nil {
		emitRuleChecks(ctx, rule, `"200"`, textVar, `""`, `""`, emit)
	}
}

// splitOutsideJinja splits s on sep only when outside {{...}}, {%...%}, and {#...#} tags.
func splitOutsideJinja(s string, sep byte) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '{' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '%' || s[i+1] == '#') {
			closeChar := byte('}')
			if s[i+1] == '%' {
				closeChar = '%'
			} else if s[i+1] == '#' {
				closeChar = '#'
			}
			if end := findJinjaTagEnd(s, i+2, closeChar); end >= 0 {
				i = end + 1
				continue
			}
		}
		if ch == sep {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

// cutOutsideJinja splits s at the first '=' outside {{...}}, {%...%}, and {#...#} tags.
func cutOutsideJinja(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '{' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '%' || s[i+1] == '#') {
			closeChar := byte('}')
			if s[i+1] == '%' {
				closeChar = '%'
			} else if s[i+1] == '#' {
				closeChar = '#'
			}
			if end := findJinjaTagEnd(s, i+2, closeChar); end >= 0 {
				i = end + 1
				continue
			}
		}
		if ch == '=' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// unescapeOutsideJinja applies url.QueryUnescape only to literal text outside {{...}}, {%...%}, and {#...#}.
func unescapeOutsideJinja(s string) string {
	if !hasJinjaExpr(s) {
		if ds, err := url.QueryUnescape(s); err == nil {
			return ds
		}
		return s
	}
	var b strings.Builder
	litStart := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '{' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '%' || s[i+1] == '#') {
			closeChar := byte('}')
			if s[i+1] == '%' {
				closeChar = '%'
			} else if s[i+1] == '#' {
				closeChar = '#'
			}
			if end := findJinjaTagEnd(s, i+2, closeChar); end >= 0 {
				if i > litStart {
					lit := s[litStart:i]
					if ds, err := url.QueryUnescape(lit); err == nil {
						lit = ds
					}
					b.WriteString(lit)
				}
				b.WriteString(s[i : end+2])
				i = end + 1
				litStart = end + 2
			}
		}
	}
	if litStart < len(s) {
		lit := s[litStart:]
		if ds, err := url.QueryUnescape(lit); err == nil {
			lit = ds
		}
		b.WriteString(lit)
	}
	return b.String()
}

func parseRawQueryPairs(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range splitOutsideJinja(raw, '&') {
		if part == "" {
			continue
		}
		k, v, hasEq := cutOutsideJinja(part)
		k = unescapeOutsideJinja(k)
		if hasEq {
			v = unescapeOutsideJinja(v)
		}
		out[k] = v
	}
	return out
}

func buildAPIParamsObject(ctx *transpileCtx, rawQuery, bodyStr string) string {
	merged := make(map[string]string)
	for k, v := range parseRawQueryPairs(rawQuery) {
		merged[k] = v
	}
	if bodyStr != "" {
		for k, v := range parseRawQueryPairs(bodyStr) {
			merged[k] = v
		}
	}
	if len(merged) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []string
	for _, k := range keys {
		pairs = append(pairs, fmt.Sprintf("%s: %s", strconv.Quote(k), ctx.transpileAPITemplateString(merged[k])))
	}
	return "{ " + strings.Join(pairs, ", ") + " }"
}

func buildNotepadParamsObject(ctx *transpileCtx, rawQuery, bodyStr string) string {
	merged := make(map[string]string)
	for k, v := range parseRawQueryPairs(rawQuery) {
		if k == "email" || k == "pwd" {
			continue
		}
		merged[k] = v
	}
	if bodyStr != "" {
		for k, v := range parseRawQueryPairs(bodyStr) {
			if k == "email" || k == "pwd" {
				continue
			}
			merged[k] = v
		}
	}
	slot := ctx.allocNotepadSlot(merged["id_notepad"])
	delete(merged, "id_notepad")

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := []string{fmt.Sprintf("%s: %s", strconv.Quote("id_notepad"), strconv.Quote(slot))}
	for _, k := range keys {
		pairs = append(pairs, fmt.Sprintf("%s: %s", strconv.Quote(k), ctx.transpileAPITemplateString(merged[k])))
	}
	return "{ " + strings.Join(pairs, ", ") + " }"
}

func sanitizeJSIdent(s string) string {
	var b strings.Builder
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func transpileHTTPStep(ctx *transpileCtx, entry HAREntry, idx int, emit func(string)) {
	method := strings.ToUpper(strings.TrimSpace(entry.Request.Method))
	if method == "" {
		method = "GET"
	}

	urlExpr := ctx.transpileTemplateString(entry.Request.URL)

	// Filter and classify headers
	var keptHeaders []HARNameValue
	for _, h := range entry.Request.Headers {
		cleanName := sanitizeHeaderField(h.Name)
		lowerName := strings.ToLower(cleanName)
		if lowerName == "" || strings.HasPrefix(lowerName, ":") {
			// Skip HTTP/2 pseudo-headers (:authority, :method, :path, :scheme)
			continue
		}
		cleanVal := sanitizeHeaderField(h.Value)
		cleanHeader := HARNameValue{Name: cleanName, Value: cleanVal}
		if lowerName == "cookie" {
			if isOnlyCookieVar(cleanVal) {
				// Drop Cookie: {{cookie}} — qdgo's fetch() injects cookies automatically from CookieJar.
				continue
			}
			keptHeaders = append(keptHeaders, cleanHeader)
			continue
		}
		if standardBrowserHeaders[lowerName] && !hasJinjaExpr(cleanVal) {
			// Drop standard browser headers that don't reference variables.
			continue
		}
		keptHeaders = append(keptHeaders, cleanHeader)
	}

	bodyStr := extractRequestBody(entry.Request)
	hasBody := bodyStr != "" && method != "GET" && method != "HEAD"

	rule := entry.effectiveRule()
	needManualRedirect := false
	if rule != nil {
		for _, item := range append(append([]HARRuleItem{}, rule.SuccessAsserts...), append(rule.FailedAsserts, rule.ExtractVariables...)...) {
			if item.From == "header-location" {
				needManualRedirect = true
				break
			}
			if item.From == "status" && (strings.Contains(item.Re, "301") || strings.Contains(item.Re, "302") || strings.Contains(item.Re, "303") || strings.Contains(item.Re, "307") || strings.Contains(item.Re, "308")) {
				needManualRedirect = true
				break
			}
		}
	}

	var optFields []string
	if method != "GET" || len(keptHeaders) > 0 || hasBody || needManualRedirect {
		optFields = append(optFields, fmt.Sprintf("method: %q", method))
	}
	if len(keptHeaders) > 0 {
		var hLines []string
		for _, h := range keptHeaders {
			hLines = append(hLines, fmt.Sprintf("%s: %s", strconv.Quote(h.Name), ctx.transpileTemplateString(h.Value)))
		}
		optFields = append(optFields, "headers: { "+strings.Join(hLines, ", ")+" }")
	}
	if hasBody {
		optFields = append(optFields, "body: "+ctx.transpileTemplateString(bodyStr))
	}
	if needManualRedirect {
		optFields = append(optFields, `redirect: "manual"`)
	}

	resVar := fmt.Sprintf("_res_%d", idx)
	if len(optFields) == 0 {
		emit(fmt.Sprintf("const %s = await fetch(%s);", resVar, urlExpr))
	} else {
		emit(fmt.Sprintf("const %s = await fetch(%s, { %s });", resVar, urlExpr, strings.Join(optFields, ", ")))
	}

	if rule == nil {
		return
	}

	needContent, needHeader, needLocation := false, false, false
	for _, item := range append(append([]HARRuleItem{}, rule.SuccessAsserts...), append(rule.FailedAsserts, rule.ExtractVariables...)...) {
		switch item.From {
		case "content", "":
			needContent = true
		case "header":
			needHeader = true
		case "header-location":
			needLocation = true
		}
	}

	textVar := `""`
	if needContent {
		textVar = fmt.Sprintf("_text_%d", idx)
		emit(fmt.Sprintf("const %s = await %s.text();", textVar, resVar))
	}
	hdrVar := `""`
	if needHeader {
		hdrVar = fmt.Sprintf("_hdr_%d", idx)
		emit(fmt.Sprintf("const %s = Array.from(%s.headers.entries()).map(([k, v]) => k + \": \" + v).join(\"\\n\");", hdrVar, resVar))
	}
	locVar := `""`
	if needLocation {
		locVar = fmt.Sprintf("_loc_%d", idx)
		emit(fmt.Sprintf("const %s = %s.headers.get(\"location\") ?? \"\";", locVar, resVar))
	}

	emitRuleChecks(ctx, rule, fmt.Sprintf("String(%s.status)", resVar), textVar, hdrVar, locVar, emit)
}

func ruleTargetExpr(from, statusExpr, textVar, hdrVar, locVar string) string {
	switch from {
	case "status":
		return statusExpr
	case "header":
		return hdrVar
	case "header-location":
		return locVar
	default:
		return textVar
	}
}

var slashRegexFlagsRe = regexp.MustCompile(`^/[\s\S]+/([gimsuy]+)$`)

func isGlobalRegexLiteral(s string) bool {
	m := slashRegexFlagsRe.FindStringSubmatch(s)
	return m != nil && strings.ContainsRune(m[1], 'g')
}

func emitRuleChecks(ctx *transpileCtx, rule *HARRule, statusExpr, textVar, hdrVar, locVar string, emit func(string)) {
	if len(rule.FailedAsserts) > 0 || len(rule.SuccessAsserts) > 0 {
		ctx.usedHelpers["_qdRegexMatch"] = true
	}

	for _, fa := range rule.FailedAsserts {
		target := ruleTargetExpr(fa.From, statusExpr, textVar, hdrVar, locVar)
		reExpr := ctx.transpileTemplateString(fa.Re)
		emit(fmt.Sprintf("if (_qdRegexMatch(%s, %s)) { throw new Error(\"failed assert matched: \" + %s); }", reExpr, target, reExpr))
	}

	for _, sa := range rule.SuccessAsserts {
		target := ruleTargetExpr(sa.From, statusExpr, textVar, hdrVar, locVar)
		reExpr := ctx.transpileTemplateString(sa.Re)
		emit(fmt.Sprintf("if (!_qdRegexMatch(%s, %s)) { throw new Error(\"success assert failed: \" + %s); }", reExpr, target, reExpr))
	}

	for _, ex := range rule.ExtractVariables {
		if ex.Name == "" {
			continue
		}
		target := ruleTargetExpr(ex.From, statusExpr, textVar, hdrVar, locVar)
		reExpr := ctx.transpileTemplateString(ex.Re)
		if isGlobalRegexLiteral(ex.Re) || hasJinjaExpr(ex.Re) {
			ctx.usedHelpers["_qdRegexExtract"] = true
			emit(fmt.Sprintf("{ const _v = _qdRegexExtract(%s, %s); if (_v !== undefined) { %s = _v; } }", reExpr, target, ex.Name))
		} else {
			ctx.usedHelpers["_qdRegexMatch"] = true
			emit(fmt.Sprintf("{ const _m = _qdRegexMatch(%s, %s); if (_m) { %s = _m[1] ?? _m[0]; } }", reExpr, target, ex.Name))
		}
		if ex.Name == "__log__" {
			emit("if (__log__) console.log(__log__);")
		}
	}
}

// sanitizeHeaderField removes CR, LF, and NUL characters and trims surrounding whitespace
// so imported HAR headers never emit invalid HTTP header values.
func sanitizeHeaderField(s string) string {
	s = strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(s)
	return strings.TrimSpace(s)
}
