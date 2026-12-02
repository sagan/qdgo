package qdimport

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// transpileCtx tracks variables, used helpers, and unsupported APIs/functions during conversion.
type transpileCtx struct {
	extractedVars   map[string]bool
	loopVars        map[string]bool
	userVars        map[string]bool
	usedHelpers     map[string]bool
	unsupportedAPIs map[string]string // functionName -> apiOrFuncName
	notepadSlots    map[string]string // raw id_notepad -> "0", "1", ...
	usesLoopMeta    bool
}

func newTranspileCtx() *transpileCtx {
	return &transpileCtx{
		extractedVars:   make(map[string]bool),
		loopVars:        make(map[string]bool),
		userVars:        make(map[string]bool),
		usedHelpers:     make(map[string]bool),
		unsupportedAPIs: make(map[string]string),
		notepadSlots:    make(map[string]string),
	}
}

func (c *transpileCtx) allocNotepadSlot(rawID string) string {
	key := strings.TrimSpace(rawID)
	if slot, ok := c.notepadSlots[key]; ok {
		return slot
	}
	slot := strconv.Itoa(len(c.notepadSlots))
	c.notepadSlots[key] = slot
	return slot
}

func (c *transpileCtx) markUnsupported(fnName, rawName string) {
	c.unsupportedAPIs[fnName] = rawName
}

func (c *transpileCtx) recordIdent(name string) {
	if name == "" {
		return
	}
	if isLoopMetaVar(name) {
		c.usesLoopMeta = true
		return
	}
	if name == "_proxy" || name == "__log__" {
		return
	}
	if c.extractedVars[name] || c.loopVars[name] {
		return
	}
	if isBuiltinIdent(name) {
		return
	}
	c.userVars[name] = true
}

func (c *transpileCtx) sortedUserVars() []string {
	out := make([]string, 0, len(c.userVars))
	for k := range c.userVars {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isLoopMetaVar(name string) bool {
	switch name {
	case "loop_length", "loop_index", "loop_index0",
		"loop_revindex", "loop_revindex0",
		"loop_first", "loop_last",
		"loop_depth", "loop_depth0":
		return true
	}
	return false
}

func isBuiltinIdent(name string) bool {
	switch name {
	case "true", "false", "True", "False", "none", "None", "null", "undefined",
		"int", "float", "bool", "str", "utf8", "unicode", "quote_chinese", "urlencode",
		"b2a_hex", "a2b_hex", "b2a_uu", "a2b_uu", "b2a_base64", "a2b_base64", "b2a_qp", "a2b_qp",
		"crc_hqx", "crc32", "format", "b64encode", "b64decode", "to_uuid",
		"md5", "sha1", "password_hash", "hash", "aes_encrypt", "aes_decrypt",
		"timestamp", "date_time", "is_num", "add", "sub", "multiply", "divide",
		"Faker", "regex_replace", "regex_findall", "regex_search", "regex_escape",
		"ternary", "random", "shuffle", "type_debug", "range", "list", "len", "dict":
		return true
	}
	return false
}

// hasJinjaExpr reports whether s contains any {{...}} or {%...%} tags.
func hasJinjaExpr(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "{%")
}

// isOnlyCookieVar reports whether a Cookie header value only references {{cookie}}.
func isOnlyCookieVar(val string) bool {
	trimmed := strings.TrimSpace(val)
	if !strings.HasPrefix(trimmed, "{{") || !strings.HasSuffix(trimmed, "}}") {
		return false
	}
	inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	return inner == "cookie"
}

// transpileTemplateString converts a string possibly containing {{ expr }} into a JS expression.
func (c *transpileCtx) transpileTemplateString(s string) string {
	return c.transpileTemplateStringWithOptions(s, false)
}

// transpileAPITemplateString converts a template string for api:// parameters,
// unwrapping top-level urlencode() / |urlencode since api:// params are passed
// directly as a JS object rather than form-urlencoded.
func (c *transpileCtx) transpileAPITemplateString(s string) string {
	return c.transpileTemplateStringWithOptions(s, true)
}

func (c *transpileCtx) transpileTemplateStringWithOptions(s string, unwrapAPIUrlencode bool) string {
	if !strings.Contains(s, "{{") {
		return strconv.Quote(s)
	}

	type seg struct {
		isExpr bool
		val    string
	}
	var segs []seg
	i := 0
	for i < len(s) {
		start := strings.Index(s[i:], "{{")
		if start < 0 {
			if i < len(s) {
				segs = append(segs, seg{isExpr: false, val: s[i:]})
			}
			break
		}
		if start > 0 {
			segs = append(segs, seg{isExpr: false, val: s[i : i+start]})
		}
		exprStart := i + start + 2
		end := findJinjaExprEnd(s, exprStart)
		if end < 0 {
			// Unclosed {{, treat remainder as literal
			segs = append(segs, seg{isExpr: false, val: s[i+start:]})
			break
		}
		exprSrc := strings.TrimSpace(s[exprStart:end])
		if unwrapAPIUrlencode {
			exprSrc = unwrapOuterUrlencode(exprSrc)
		}
		segs = append(segs, seg{isExpr: true, val: exprSrc})
		i = end + 2
	}

	if len(segs) == 1 && segs[0].isExpr {
		jsExpr := c.transpileExpr(segs[0].val)
		return "String(" + jsExpr + ")"
	}

	var b strings.Builder
	b.WriteByte('`')
	for _, sg := range segs {
		if !sg.isExpr {
			b.WriteString(escapeJSTemplateLiteral(sg.val))
		} else {
			jsExpr := c.transpileExpr(sg.val)
			b.WriteString("${")
			b.WriteString(jsExpr)
			b.WriteByte('}')
		}
	}
	b.WriteByte('`')
	return b.String()
}

func findJinjaExprEnd(s string, start int) int {
	inSingle := false
	inDouble := false
	escaped := false
	for i := start; i < len(s)-1; i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if (inSingle || inDouble) && ch == '\\' {
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && ch == '}' && s[i+1] == '}' {
			return i
		}
	}
	return -1
}

// unwrapOuterUrlencode strips a top-level urlencode(...) call or |urlencode filter
// from a Jinja expression string.
func unwrapOuterUrlencode(src string) string {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "urlencode(") && strings.HasSuffix(s, ")") {
		depth := 0
		inSingle, inDouble, escaped := false, false, false
		matchedEnd := -1
		firstComma := -1
		for i := len("urlencode"); i < len(s); i++ {
			ch := s[i]
			if escaped {
				escaped = false
				continue
			}
			if (inSingle || inDouble) && ch == '\\' {
				escaped = true
				continue
			}
			if !inDouble && ch == '\'' {
				inSingle = !inSingle
				continue
			}
			if !inSingle && ch == '"' {
				inDouble = !inDouble
				continue
			}
			if inSingle || inDouble {
				continue
			}
			switch ch {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
				if depth == 0 {
					matchedEnd = i
				}
			case ',':
				if depth == 1 && firstComma < 0 {
					firstComma = i
				}
			}
			if matchedEnd >= 0 {
				break
			}
		}
		if matchedEnd == len(s)-1 {
			innerStart := len("urlencode(")
			innerEnd := matchedEnd
			if firstComma > innerStart {
				innerEnd = firstComma
			}
			inner := strings.TrimSpace(s[innerStart:innerEnd])
			if strings.HasPrefix(inner, "value=") {
				inner = strings.TrimSpace(inner[len("value="):])
			}
			return inner
		}
	}

	// Check for trailing top-level "| urlencode" or "| urlencode(...)"
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	lastPipe := -1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if (inSingle || inDouble) && ch == '\\' {
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		switch ch {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '|':
			if depth == 0 {
				lastPipe = i
			}
		}
	}
	if lastPipe > 0 {
		afterPipe := strings.TrimSpace(s[lastPipe+1:])
		if afterPipe == "urlencode" || (strings.HasPrefix(afterPipe, "urlencode(") && strings.HasSuffix(afterPipe, ")")) {
			return strings.TrimSpace(s[:lastPipe])
		}
	}
	return s
}

func escapeJSTemplateLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '`':
			b.WriteString("\\`")
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte('$')
			}
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// --- Jinja Expression Lexer & Parser ---

type jTokKind int

const (
	jEOF jTokKind = iota
	jIdent
	jNumber
	jString
	jOp
	jLParen
	jRParen
	jLBrack
	jRBrack
	jLBrace
	jRBrace
	jComma
	jDot
	jColon
	jPipe
)

type jTok struct {
	kind jTokKind
	val  string
}

func tokenizeJinja(src string) []jTok {
	var toks []jTok
	i := 0
	for i < len(src) {
		ch := src[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		// Two-char operators
		if i+1 < len(src) {
			two := src[i : i+2]
			if two == "==" || two == "!=" || two == "<=" || two == ">=" || two == "//" || two == "**" {
				toks = append(toks, jTok{jOp, two})
				i += 2
				continue
			}
		}
		switch ch {
		case '(':
			toks = append(toks, jTok{jLParen, "("})
			i++
		case ')':
			toks = append(toks, jTok{jRParen, ")"})
			i++
		case '[':
			toks = append(toks, jTok{jLBrack, "["})
			i++
		case ']':
			toks = append(toks, jTok{jRBrack, "]"})
			i++
		case '{':
			toks = append(toks, jTok{jLBrace, "{"})
			i++
		case '}':
			toks = append(toks, jTok{jRBrace, "}"})
			i++
		case ',':
			toks = append(toks, jTok{jComma, ","})
			i++
		case '.':
			toks = append(toks, jTok{jDot, "."})
			i++
		case ':':
			toks = append(toks, jTok{jColon, ":"})
			i++
		case '|':
			toks = append(toks, jTok{jPipe, "|"})
			i++
		case '+', '-', '*', '/', '%', '~', '<', '>', '=':
			toks = append(toks, jTok{jOp, string(ch)})
			i++
		case '\'', '"':
			quote := ch
			i++
			var sb strings.Builder
			for i < len(src) {
				c := src[i]
				if c == '\\' && i+1 < len(src) {
					next := src[i+1]
					switch next {
					case 'n':
						sb.WriteByte('\n')
					case 'r':
						sb.WriteByte('\r')
					case 't':
						sb.WriteByte('\t')
					case '\\', '\'', '"':
						sb.WriteByte(next)
					default:
						sb.WriteByte('\\')
						sb.WriteByte(next)
					}
					i += 2
					continue
				}
				if c == quote {
					i++
					break
				}
				sb.WriteByte(c)
				i++
			}
			toks = append(toks, jTok{jString, sb.String()})
		default:
			if ch >= '0' && ch <= '9' {
				start := i
				hasDot := false
				for i < len(src) && ((src[i] >= '0' && src[i] <= '9') || (!hasDot && src[i] == '.')) {
					if src[i] == '.' {
						hasDot = true
					}
					i++
				}
				toks = append(toks, jTok{jNumber, src[start:i]})
			} else if isIdentStart(ch) {
				start := i
				for i < len(src) && isIdentPart(src[i]) {
					i++
				}
				toks = append(toks, jTok{jIdent, src[start:i]})
			} else {
				i++
			}
		}
	}
	toks = append(toks, jTok{jEOF, ""})
	return toks
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

type jParser struct {
	ctx  *transpileCtx
	toks []jTok
	pos  int
}

func (c *transpileCtx) transpileExpr(src string) string {
	p := &jParser{
		ctx:  c,
		toks: tokenizeJinja(src),
		pos:  0,
	}
	res := p.parseTernary()
	if res == "" {
		return "undefined"
	}
	return res
}

func (p *jParser) peek() jTok {
	if p.pos >= len(p.toks) {
		return jTok{jEOF, ""}
	}
	return p.toks[p.pos]
}

func (p *jParser) peekAt(offset int) jTok {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.toks) {
		return jTok{jEOF, ""}
	}
	return p.toks[idx]
}

func (p *jParser) next() jTok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *jParser) parseTernary() string {
	expr := p.parseOr()
	if p.peek().kind == jIdent && p.peek().val == "if" {
		p.next()
		cond := p.parseOr()
		elseVal := "undefined"
		if p.peek().kind == jIdent && p.peek().val == "else" {
			p.next()
			elseVal = p.parseTernary()
		}
		return "(" + cond + " ? " + expr + " : " + elseVal + ")"
	}
	return expr
}

func (p *jParser) parseOr() string {
	left := p.parseAnd()
	for p.peek().kind == jIdent && p.peek().val == "or" {
		p.next()
		right := p.parseAnd()
		left = "(" + left + " || " + right + ")"
	}
	return left
}

func (p *jParser) parseAnd() string {
	left := p.parseNot()
	for p.peek().kind == jIdent && p.peek().val == "and" {
		p.next()
		right := p.parseNot()
		left = "(" + left + " && " + right + ")"
	}
	return left
}

func (p *jParser) parseNot() string {
	if p.peek().kind == jIdent && p.peek().val == "not" {
		p.next()
		return "!(" + p.parseNot() + ")"
	}
	return p.parseCompare()
}

func (p *jParser) parseCompare() string {
	left := p.parseConcat()
	for {
		t := p.peek()
		if t.kind == jOp && (t.val == "==" || t.val == "!=" || t.val == "<" || t.val == "<=" || t.val == ">" || t.val == ">=") {
			p.next()
			right := p.parseConcat()
			left = "(" + left + " " + t.val + " " + right + ")"
		} else if t.kind == jIdent && t.val == "in" {
			p.next()
			right := p.parseConcat()
			p.ctx.usedHelpers["_qdIn"] = true
			left = "_qdIn(" + left + ", " + right + ")"
		} else if t.kind == jIdent && t.val == "not" && p.peekAt(1).kind == jIdent && p.peekAt(1).val == "in" {
			p.next()
			p.next()
			right := p.parseConcat()
			p.ctx.usedHelpers["_qdIn"] = true
			left = "!_qdIn(" + left + ", " + right + ")"
		} else if t.kind == jIdent && t.val == "is" {
			p.next()
			neg := false
			if p.peek().kind == jIdent && p.peek().val == "not" {
				neg = true
				p.next()
			}
			testName := p.next().val
			var cond string
			switch testName {
			case "defined":
				cond = "(" + left + " !== undefined)"
			case "undefined":
				cond = "(" + left + " === undefined)"
			case "none", "None":
				cond = "(" + left + " === null || " + left + " === undefined)"
			default:
				cond = "Boolean(" + left + ")"
			}
			if neg {
				cond = "!" + cond
			}
			left = cond
		} else {
			break
		}
	}
	return left
}

func (p *jParser) parseConcat() string {
	left := p.parseAddSub()
	for p.peek().kind == jOp && p.peek().val == "~" {
		p.next()
		right := p.parseAddSub()
		left = "(String(" + left + " ?? \"\") + String(" + right + " ?? \"\"))"
	}
	return left
}

func (p *jParser) parseAddSub() string {
	left := p.parseMulDiv()
	for p.peek().kind == jOp && (p.peek().val == "+" || p.peek().val == "-") {
		op := p.next().val
		right := p.parseMulDiv()
		left = "(" + left + " " + op + " " + right + ")"
	}
	return left
}

func (p *jParser) parseMulDiv() string {
	left := p.parseUnary()
	for p.peek().kind == jOp && (p.peek().val == "*" || p.peek().val == "/" || p.peek().val == "%" || p.peek().val == "//" || p.peek().val == "**") {
		op := p.next().val
		right := p.parseUnary()
		if op == "//" {
			left = "Math.floor(" + left + " / " + right + ")"
		} else {
			left = "(" + left + " " + op + " " + right + ")"
		}
	}
	return left
}

func (p *jParser) parseUnary() string {
	if p.peek().kind == jOp && (p.peek().val == "-" || p.peek().val == "+") {
		op := p.next().val
		return op + "(" + p.parseUnary() + ")"
	}
	return p.parsePipe()
}

type jArg struct {
	name string // empty for positional
	val  string
}

func (p *jParser) parseArgList() []jArg {
	var args []jArg
	p.next() // consume '('
	for p.peek().kind != jRParen && p.peek().kind != jEOF {
		if p.peek().kind == jIdent && p.peekAt(1).kind == jOp && p.peekAt(1).val == "=" {
			kw := p.next().val
			p.next() // '='
			val := p.parseTernary()
			args = append(args, jArg{name: kw, val: val})
		} else {
			val := p.parseTernary()
			args = append(args, jArg{val: val})
		}
		if p.peek().kind == jComma {
			p.next()
		} else {
			break
		}
	}
	if p.peek().kind == jRParen {
		p.next()
	}
	return args
}

func (p *jParser) parsePipe() string {
	expr := p.parsePostfix()
	for p.peek().kind == jPipe {
		p.next() // '|'
		if p.peek().kind != jIdent {
			break
		}
		filterName := p.next().val
		var args []jArg
		if p.peek().kind == jLParen {
			args = p.parseArgList()
		}
		expr = p.applyFilter(expr, filterName, args)
	}
	return expr
}

func (p *jParser) parsePostfix() string {
	expr := p.parsePrimary()
	for {
		switch p.peek().kind {
		case jDot:
			p.next()
			attr := p.next().val
			if p.peek().kind == jLParen {
				args := p.parseArgList()
				var argVals []string
				for _, a := range args {
					argVals = append(argVals, a.val)
				}
				expr = expr + "." + attr + "(" + strings.Join(argVals, ", ") + ")"
			} else {
				expr = expr + "?." + attr
			}
		case jLBrack:
			p.next()
			if p.peek().kind == jRBrack {
				p.next()
				continue
			}
			var startExpr, stopExpr, stepExpr string
			isSlice := false
			if p.peek().kind == jColon {
				isSlice = true
				startExpr = "null"
			} else {
				startExpr = p.parseTernary()
				if p.peek().kind == jColon {
					isSlice = true
				}
			}
			if isSlice {
				p.next() // consume first ':'
				if p.peek().kind != jColon && p.peek().kind != jRBrack && p.peek().kind != jEOF {
					stopExpr = p.parseTernary()
				} else {
					stopExpr = "null"
				}
				if p.peek().kind == jColon {
					p.next() // consume second ':'
					if p.peek().kind != jRBrack && p.peek().kind != jEOF {
						stepExpr = p.parseTernary()
					} else {
						stepExpr = "null"
					}
				} else {
					stepExpr = "null"
				}
				if p.peek().kind == jRBrack {
					p.next()
				}
				p.ctx.usedHelpers["_qdSlice"] = true
				expr = fmt.Sprintf("_qdSlice(%s, %s, %s, %s)", expr, startExpr, stopExpr, stepExpr)
			} else {
				if p.peek().kind == jRBrack {
					p.next()
				}
				expr = expr + "[" + startExpr + "]"
			}
		case jLParen:
			args := p.parseArgList()
			expr = p.applyCall(expr, args)
		default:
			return expr
		}
	}
}

func (p *jParser) parsePrimary() string {
	t := p.next()
	switch t.kind {
	case jNumber:
		return t.val
	case jString:
		return strconv.Quote(t.val)
	case jLParen:
		inner := p.parseTernary()
		if p.peek().kind == jRParen {
			p.next()
		}
		return "(" + inner + ")"
	case jLBrack:
		var elems []string
		for p.peek().kind != jRBrack && p.peek().kind != jEOF {
			elems = append(elems, p.parseTernary())
			if p.peek().kind == jComma {
				p.next()
			} else {
				break
			}
		}
		if p.peek().kind == jRBrack {
			p.next()
		}
		return "[" + strings.Join(elems, ", ") + "]"
	case jLBrace:
		var pairs []string
		for p.peek().kind != jRBrace && p.peek().kind != jEOF {
			k := p.parseTernary()
			if p.peek().kind == jColon {
				p.next()
			}
			v := p.parseTernary()
			pairs = append(pairs, "["+k+"]: "+v)
			if p.peek().kind == jComma {
				p.next()
			} else {
				break
			}
		}
		if p.peek().kind == jRBrace {
			p.next()
		}
		return "{" + strings.Join(pairs, ", ") + "}"
	case jIdent:
		switch t.val {
		case "True", "true":
			return "true"
		case "False", "false":
			return "false"
		case "None", "none", "null":
			return "null"
		case "undefined":
			return "undefined"
		default:
			p.ctx.recordIdent(t.val)
			return t.val
		}
	default:
		return "undefined"
	}
}

func posOrKw(args []jArg, idx int, kw string, def string) string {
	for _, a := range args {
		if a.name == kw {
			return a.val
		}
	}
	pos := 0
	for _, a := range args {
		if a.name == "" {
			if pos == idx {
				return a.val
			}
			pos++
		}
	}
	return def
}

func (p *jParser) applyCall(fnName string, args []jArg) string {
	var rawArgs []string
	for _, a := range args {
		rawArgs = append(rawArgs, a.val)
	}

	switch fnName {
	case "int":
		p.ctx.usedHelpers["_qdInt"] = true
		return fmt.Sprintf("_qdInt(%s, %s, %s)", posOrKw(args, 0, "value", "0"), posOrKw(args, 1, "default", "0"), posOrKw(args, 2, "base", "10"))
	case "float":
		p.ctx.usedHelpers["_qdFloat"] = true
		return fmt.Sprintf("_qdFloat(%s, %s)", posOrKw(args, 0, "value", "0"), posOrKw(args, 1, "default", "0"))
	case "bool":
		p.ctx.usedHelpers["_qdBool"] = true
		return fmt.Sprintf("_qdBool(%s)", posOrKw(args, 0, "value", "false"))
	case "str":
		return fmt.Sprintf("String(%s)", posOrKw(args, 0, "value", `""`))
	case "len":
		return fmt.Sprintf("(%s?.length ?? 0)", posOrKw(args, 0, "value", `""`))
	case "list":
		return fmt.Sprintf("Array.from(%s ?? [])", posOrKw(args, 0, "value", "[]"))
	case "range":
		p.ctx.usedHelpers["_qdRange"] = true
		return "_qdRange(" + strings.Join(rawArgs, ", ") + ")"
	case "utf8":
		return fmt.Sprintf("new TextEncoder().encode(String(%s))", posOrKw(args, 0, "value", `""`))
	case "unicode":
		p.ctx.usedHelpers["_qdUnicode"] = true
		return fmt.Sprintf("_qdUnicode(%s, %s)", posOrKw(args, 0, "value", `""`), posOrKw(args, 1, "html_unescape", "false"))
	case "quote_chinese":
		p.ctx.usedHelpers["_qdQuoteChinese"] = true
		return fmt.Sprintf("_qdQuoteChinese(%s, %s)", posOrKw(args, 0, "value", `""`), posOrKw(args, 1, "sep", `""`))
	case "urlencode":
		p.ctx.usedHelpers["_qdUrlencode"] = true
		return fmt.Sprintf("_qdUrlencode(%s, %s)", posOrKw(args, 0, "value", `""`), posOrKw(args, 2, "for_qs", "false"))
	case "b64encode":
		p.ctx.usedHelpers["_qdB64Encode"] = true
		return fmt.Sprintf("_qdB64Encode(%s)", posOrKw(args, 0, "value", `""`))
	case "b64decode":
		p.ctx.usedHelpers["_qdB64Decode"] = true
		return fmt.Sprintf("_qdB64Decode(%s)", posOrKw(args, 0, "value", `""`))
	case "b2a_base64":
		p.ctx.usedHelpers["_qdB2aBase64"] = true
		return fmt.Sprintf("_qdB2aBase64(%s, %s)", posOrKw(args, 0, "data", `""`), posOrKw(args, 1, "newline", "true"))
	case "a2b_base64":
		p.ctx.usedHelpers["_qdA2bBase64"] = true
		return fmt.Sprintf("_qdA2bBase64(%s)", posOrKw(args, 0, "data", `""`))
	case "b2a_hex":
		p.ctx.usedHelpers["_qdB2aHex"] = true
		return fmt.Sprintf("_qdB2aHex(%s, %s, %s)", posOrKw(args, 0, "data", `""`), posOrKw(args, 1, "sep", `""`), posOrKw(args, 2, "bytes_per_sep", "1"))
	case "a2b_hex":
		p.ctx.usedHelpers["_qdA2bHex"] = true
		return fmt.Sprintf("_qdA2bHex(%s)", posOrKw(args, 0, "hexstr", `""`))
	case "crc32":
		p.ctx.usedHelpers["_qdCrc32"] = true
		return fmt.Sprintf("_qdCrc32(%s, %s)", posOrKw(args, 0, "data", `""`), posOrKw(args, 1, "value", "0"))
	case "format":
		p.ctx.usedHelpers["_qdFormat"] = true
		return fmt.Sprintf("_qdFormat(%s, %s)", posOrKw(args, 0, "value", `""`), posOrKw(args, 1, "format_spec", `""`))
	case "md5":
		p.ctx.usedHelpers["_qdMd5"] = true
		return fmt.Sprintf("_qdMd5(%s)", posOrKw(args, 0, "value", `""`))
	case "sha1":
		p.ctx.usedHelpers["_qdHash"] = true
		return fmt.Sprintf("(await _qdHash(%s, \"sha1\"))", posOrKw(args, 0, "value", `""`))
	case "hash":
		p.ctx.usedHelpers["_qdHash"] = true
		return fmt.Sprintf("(await _qdHash(%s, %s))", posOrKw(args, 0, "value", `""`), posOrKw(args, 1, "hashtype", `"sha1"`))
	case "to_uuid":
		p.ctx.usedHelpers["_qdToUuid"] = true
		return fmt.Sprintf("(await _qdToUuid(%s, %s))", posOrKw(args, 0, "value", `""`), posOrKw(args, 1, "namespace", `"6ba7b811-9dad-11d1-80b4-00c04fd430c8"`))
	case "aes_encrypt":
		p.ctx.usedHelpers["_qdAesEncrypt"] = true
		return fmt.Sprintf("(await _qdAesEncrypt(%s, %s, %s, %s, %s))",
			posOrKw(args, 0, "word", `""`),
			posOrKw(args, 1, "key", `""`),
			posOrKw(args, 2, "mode", `"CBC"`),
			posOrKw(args, 3, "iv", `""`),
			posOrKw(args, 4, "output_format", `"base64"`))
	case "aes_decrypt":
		p.ctx.usedHelpers["_qdAesDecrypt"] = true
		return fmt.Sprintf("(await _qdAesDecrypt(%s, %s, %s, %s, %s))",
			posOrKw(args, 0, "word", `""`),
			posOrKw(args, 1, "key", `""`),
			posOrKw(args, 2, "mode", `"CBC"`),
			posOrKw(args, 3, "iv", `""`),
			posOrKw(args, 4, "input_format", `"base64"`))
	case "timestamp":
		p.ctx.usedHelpers["_qdTimestamp"] = true
		return fmt.Sprintf("_qdTimestamp(%s)", posOrKw(args, 0, "type", `"int"`))
	case "date_time":
		p.ctx.usedHelpers["_qdDateTime"] = true
		return fmt.Sprintf("_qdDateTime(%s, %s, %s)", posOrKw(args, 0, "date", "1"), posOrKw(args, 1, "time", "1"), posOrKw(args, 2, "diff", "0"))
	case "is_num":
		p.ctx.usedHelpers["_qdIsNum"] = true
		return fmt.Sprintf("_qdIsNum(%s)", posOrKw(args, 0, "value", `""`))
	case "add":
		p.ctx.usedHelpers["_qdAdd"] = true
		return "_qdAdd(" + strings.Join(rawArgs, ", ") + ")"
	case "sub":
		p.ctx.usedHelpers["_qdSub"] = true
		return "_qdSub(" + strings.Join(rawArgs, ", ") + ")"
	case "multiply":
		p.ctx.usedHelpers["_qdMultiply"] = true
		return "_qdMultiply(" + strings.Join(rawArgs, ", ") + ")"
	case "divide":
		p.ctx.usedHelpers["_qdDivide"] = true
		return "_qdDivide(" + strings.Join(rawArgs, ", ") + ")"
	case "regex_replace":
		p.ctx.usedHelpers["_qdRegexReplace"] = true
		return fmt.Sprintf("_qdRegexReplace(%s, %s, %s, %s, %s, %s)",
			posOrKw(args, 0, "value", `""`),
			posOrKw(args, 1, "pattern", `""`),
			posOrKw(args, 2, "replacement", `""`),
			posOrKw(args, 3, "count", "0"),
			posOrKw(args, 4, "ignorecase", "false"),
			posOrKw(args, 5, "multiline", "false"))
	case "regex_findall":
		p.ctx.usedHelpers["_qdRegexFindall"] = true
		return fmt.Sprintf("_qdRegexFindall(%s, %s, %s, %s)",
			posOrKw(args, 0, "value", `""`),
			posOrKw(args, 1, "pattern", `""`),
			posOrKw(args, 2, "ignorecase", "false"),
			posOrKw(args, 3, "multiline", "false"))
	case "regex_search":
		p.ctx.usedHelpers["_qdRegexSearch"] = true
		var positional []string
		ic := "false"
		ml := "false"
		for _, a := range args {
			if a.name == "ignorecase" {
				ic = a.val
			} else if a.name == "multiline" {
				ml = a.val
			} else {
				positional = append(positional, a.val)
			}
		}
		if len(positional) < 2 {
			return "[]"
		}
		groups := positional[2:]
		return fmt.Sprintf("_qdRegexSearch(%s, %s, [%s], %s, %s)", positional[0], positional[1], strings.Join(groups, ", "), ic, ml)
	case "regex_escape":
		return fmt.Sprintf("String(%s).replace(/[.*+?^${}()|[\\]\\\\]/g, \"\\\\$&\")", posOrKw(args, 0, "value", `""`))
	case "ternary":
		v := posOrKw(args, 0, "value", "false")
		tv := posOrKw(args, 1, "true_val", "true")
		fv := posOrKw(args, 2, "false_val", "false")
		nv := posOrKw(args, 3, "none_val", "null")
		return fmt.Sprintf("((%s) === null || (%s) === undefined ? (%s) : ((%s) ? (%s) : (%s)))", v, v, nv, v, tv, fv)
	case "random":
		p.ctx.usedHelpers["_qdRandom"] = true
		return fmt.Sprintf("_qdRandom(%s, %s, %s)", posOrKw(args, 0, "min", "0"), posOrKw(args, 1, "max", "1"), posOrKw(args, 2, "unit", "0"))
	case "shuffle":
		p.ctx.usedHelpers["_qdShuffle"] = true
		return fmt.Sprintf("_qdShuffle(%s)", posOrKw(args, 0, "mylist", "[]"))
	case "type_debug":
		return fmt.Sprintf("(typeof %s)", posOrKw(args, 0, "value", "undefined"))
	case "Faker", "password_hash", "b2a_uu", "a2b_uu", "b2a_qp", "a2b_qp", "crc_hqx":
		p.ctx.markUnsupported(fnName, fnName)
		return fnName + "(" + strings.Join(rawArgs, ", ") + ")"
	default:
		return fnName + "(" + strings.Join(rawArgs, ", ") + ")"
	}
}

func (p *jParser) applyFilter(expr, filterName string, args []jArg) string {
	switch filterName {
	case "safe":
		return expr
	case "length":
		return "(" + expr + "?.length ?? 0)"
	case "wordcount":
		return "(String(" + expr + ").trim().split(/\\s+/).filter(Boolean).length)"
	case "striptags":
		return `(String(` + expr + `).replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim())`
	case "upper":
		return "(String(" + expr + ").toUpperCase())"
	case "lower":
		return "(String(" + expr + ").toLowerCase())"
	case "capitalize":
		return "(s => s.charAt(0).toUpperCase() + s.slice(1).toLowerCase())(String(" + expr + "))"
	case "title":
		return `(String(` + expr + `).replace(/\b\w/g, c => c.toUpperCase()))`
	case "trim":
		return "(String(" + expr + ").trim())"
	case "ltrim":
		return "(String(" + expr + ").trimStart())"
	case "rtrim":
		return "(String(" + expr + ").trimEnd())"
	case "reverse":
		return "(Array.isArray(" + expr + ") ? [..." + expr + "].reverse() : String(" + expr + `).split("").reverse().join(""))`
	case "first":
		return "(" + expr + "?.[0])"
	case "last":
		return "((v => v?.[v.length - 1])(" + expr + "))"
	case "join":
		sep := posOrKw(args, 0, "d", `""`)
		attr := posOrKw(args, 1, "attribute", "null")
		if attr != "null" {
			return "(Array.from(" + expr + " ?? []).map(x => x?.[" + attr + "]).join(" + sep + "))"
		}
		return "(Array.from(" + expr + " ?? []).join(" + sep + "))"
	case "pprint":
		return "(JSON.stringify(" + expr + ", null, 2))"
	case "default", "d":
		defVal := posOrKw(args, 0, "default_value", `""`)
		booleanFlag := posOrKw(args, 1, "boolean", "false")
		p.ctx.usedHelpers["_qdDefault"] = true
		return fmt.Sprintf("_qdDefault(%s, %s, %s)", expr, defVal, booleanFlag)
	case "indent":
		p.ctx.usedHelpers["_qdIndent"] = true
		return fmt.Sprintf("_qdIndent(%s, %s, %s, %s)", expr, posOrKw(args, 0, "width", "4"), posOrKw(args, 1, "first", "false"), posOrKw(args, 2, "blank", "false"))
	case "min":
		return "(Array.from(" + expr + " ?? []).reduce((a, b) => (a < b ? a : b)))"
	case "max":
		return "(Array.from(" + expr + " ?? []).reduce((a, b) => (a > b ? a : b)))"
	case "replace":
		p.ctx.usedHelpers["_qdStrReplace"] = true
		return fmt.Sprintf("_qdStrReplace(%s, %s, %s, %s)", expr, posOrKw(args, 0, "old", `""`), posOrKw(args, 1, "new", `""`), posOrKw(args, 2, "count", "null"))
	case "round":
		p.ctx.usedHelpers["_qdRound"] = true
		return fmt.Sprintf("_qdRound(%s, %s, %s)", expr, posOrKw(args, 0, "precision", "0"), posOrKw(args, 1, "method", `"common"`))
	case "sort":
		rev := posOrKw(args, 0, "reverse", "false")
		return fmt.Sprintf("((arr, rev) => { const s = Array.from(arr ?? []).sort(); return rev ? s.reverse() : s; })(%s, %s)", expr, rev)
	case "truncate":
		p.ctx.usedHelpers["_qdTruncate"] = true
		return fmt.Sprintf("_qdTruncate(%s, %s, %s, %s)", expr, posOrKw(args, 0, "length", "255"), posOrKw(args, 1, "killwords", "false"), posOrKw(args, 2, "end", `"..."`))
	case "wordwrap":
		p.ctx.usedHelpers["_qdWordwrap"] = true
		return fmt.Sprintf("_qdWordwrap(%s, %s, %s, %s)", expr, posOrKw(args, 0, "width", "79"), posOrKw(args, 1, "break_long_words", "true"), posOrKw(args, 2, "wrapstring", `"\n"`))
	case "urlencode":
		p.ctx.usedHelpers["_qdUrlencode"] = true
		return fmt.Sprintf("_qdUrlencode(%s, %s)", expr, posOrKw(args, 1, "for_qs", "false"))
	case "int":
		p.ctx.usedHelpers["_qdInt"] = true
		return fmt.Sprintf("_qdInt(%s, %s, %s)", expr, posOrKw(args, 0, "default", "0"), posOrKw(args, 1, "base", "10"))
	case "float":
		p.ctx.usedHelpers["_qdFloat"] = true
		return fmt.Sprintf("_qdFloat(%s, %s)", expr, posOrKw(args, 0, "default", "0"))
	case "bool":
		p.ctx.usedHelpers["_qdBool"] = true
		return fmt.Sprintf("_qdBool(%s)", expr)
	case "string":
		return "String(" + expr + ")"
	default:
		return expr
	}
}
