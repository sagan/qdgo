package qdimport

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// --- Jinja2 Template Tokenizer (supporting {{ }}, {% %}, {# #}, raw, and whitespace trimming) ---

type jTplTokKind int

const (
	jTplText jTplTokKind = iota
	jTplExpr             // {{ ... }}
	jTplStmt             // {% ... %}
	jTplComment          // {# ... #}
)

type jTplTok struct {
	kind      jTplTokKind
	val       string
	trimLeft  bool
	trimRight bool
}

// findJinjaTagEnd finds the index of the closing two-byte delimiter (closeChar followed by '}')
// starting from start, respecting single/double quoted strings when closeChar != '#'.
func findJinjaTagEnd(s string, start int, closeChar byte) int {
	if closeChar == '#' {
		for i := start; i < len(s)-1; i++ {
			if s[i] == '#' && s[i+1] == '}' {
				return i
			}
		}
		return -1
	}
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
		if !inSingle && !inDouble && ch == closeChar && s[i+1] == '}' {
			return i
		}
	}
	return -1
}

func tokenizeJinjaTemplate(s string) []jTplTok {
	var raw []jTplTok
	i := 0
	textStart := 0

	flushText := func(end int) {
		if end > textStart {
			raw = append(raw, jTplTok{kind: jTplText, val: s[textStart:end]})
		}
	}

	for i < len(s) {
		if s[i] == '{' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '%' || s[i+1] == '#') {
			var kind jTplTokKind
			var closeChar byte
			switch s[i+1] {
			case '{':
				kind = jTplExpr
				closeChar = '}'
			case '%':
				kind = jTplStmt
				closeChar = '%'
			case '#':
				kind = jTplComment
				closeChar = '#'
			}
			end := findJinjaTagEnd(s, i+2, closeChar)
			if end < 0 {
				// Unclosed tag: treat remainder as literal text.
				i++
				continue
			}
			flushText(i)
			inner := s[i+2 : end]
			trimLeft := false
			trimRight := false
			if strings.HasPrefix(inner, "-") {
				trimLeft = true
				inner = inner[1:]
			}
			if strings.HasSuffix(inner, "-") {
				trimRight = true
				inner = inner[:len(inner)-1]
			}
			trimmed := strings.TrimSpace(inner)

			// Handle {% raw %} ... {% endraw %}
			if kind == jTplStmt && trimmed == "raw" {
				rawStart := end + 2
				foundEndRaw := false
				for j := rawStart; j < len(s); j++ {
					if s[j] == '{' && j+1 < len(s) && s[j+1] == '%' {
						e2 := findJinjaTagEnd(s, j+2, '%')
						if e2 >= 0 {
							in2 := s[j+2 : e2]
							tl2 := strings.HasPrefix(in2, "-")
							tr2 := strings.HasSuffix(in2, "-")
							in2 = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(in2, "-"), "-"))
							if in2 == "endraw" {
								rawContent := s[rawStart:j]
								if trimRight {
									rawContent = strings.TrimLeftFunc(rawContent, unicode.IsSpace)
								}
								if tl2 {
									rawContent = strings.TrimRightFunc(rawContent, unicode.IsSpace)
								}
								if trimLeft && len(raw) > 0 && raw[len(raw)-1].kind == jTplText {
									raw[len(raw)-1].val = strings.TrimRightFunc(raw[len(raw)-1].val, unicode.IsSpace)
								}
								if rawContent != "" {
									raw = append(raw, jTplTok{kind: jTplText, val: rawContent})
								}
								// Record a dummy comment token with trimRight if endraw had -%}
								if tr2 {
									raw = append(raw, jTplTok{kind: jTplComment, trimRight: true})
								}
								i = e2 + 2
								textStart = i
								foundEndRaw = true
								break
							}
						}
					}
				}
				if foundEndRaw {
					continue
				}
			}

			raw = append(raw, jTplTok{
				kind:      kind,
				val:       trimmed,
				trimLeft:  trimLeft,
				trimRight: trimRight,
			})
			i = end + 2
			textStart = i
			continue
		}
		i++
	}
	flushText(len(s))

	// Apply whitespace control trims ({%-, -%}, {{-, -}}, {#-, -#})
	for idx := range raw {
		if raw[idx].kind == jTplText {
			continue
		}
		if raw[idx].trimLeft && idx > 0 && raw[idx-1].kind == jTplText {
			raw[idx-1].val = strings.TrimRightFunc(raw[idx-1].val, unicode.IsSpace)
		}
		if raw[idx].trimRight && idx+1 < len(raw) && raw[idx+1].kind == jTplText {
			raw[idx+1].val = strings.TrimLeftFunc(raw[idx+1].val, unicode.IsSpace)
		}
	}

	// Filter out comments and empty text tokens, merging adjacent text tokens.
	out := make([]jTplTok, 0, len(raw))
	for _, tok := range raw {
		if tok.kind == jTplComment {
			continue
		}
		if tok.kind == jTplText {
			if tok.val == "" {
				continue
			}
			if len(out) > 0 && out[len(out)-1].kind == jTplText {
				out[len(out)-1].val += tok.val
				continue
			}
		}
		out = append(out, tok)
	}
	return out
}

// --- Jinja2 Template AST ---

type jTplNodeKind int

const (
	jNodeText jTplNodeKind = iota
	jNodeExpr
	jNodeSet      // {% set a = expr %} or {% set a, b = expr %}
	jNodeSetAttr  // {% set obj.attr = expr %}
	jNodeSetBlock // {% set var [| filter] %}...{% endset %}
	jNodeIf
	jNodeFor
	jNodeWith
	jNodeDo
	jNodeBreak
	jNodeContinue
)

type jIfBranch struct {
	cond string // empty for else
	body []*jTplNode
}

type jWithBinding struct {
	name string
	expr string
}

type jTplNode struct {
	kind       jTplNodeKind
	text       string         // jNodeText / jNodeExpr / jNodeDo
	targets    []string       // jNodeSet / jNodeFor
	attrTarget string         // jNodeSetAttr (e.g. "ns.total")
	expr       string         // jNodeSet / jNodeSetAttr / jNodeFor (iter)
	filterExpr string         // jNodeFor optional "if <cond>" / jNodeSetBlock optional "| filter"
	body       []*jTplNode    // jNodeSetBlock / jNodeFor / jNodeWith
	elseBody   []*jTplNode    // jNodeFor optional {% else %}
	branches   []jIfBranch    // jNodeIf
	bindings   []jWithBinding // jNodeWith
}

type jTplParser struct {
	toks []jTplTok
	pos  int
}

func parseJinjaTemplateAST(toks []jTplTok) []*jTplNode {
	p := &jTplParser{toks: toks}
	nodes, _ := p.parseBlock(nil)
	return nodes
}

func stmtKeyword(stmt string) string {
	for i := 0; i < len(stmt); i++ {
		if unicode.IsSpace(rune(stmt[i])) {
			return stmt[:i]
		}
	}
	return stmt
}

func (p *jTplParser) parseBlock(stopKeywords map[string]bool) ([]*jTplNode, string) {
	var nodes []*jTplNode
	for p.pos < len(p.toks) {
		tok := p.toks[p.pos]
		switch tok.kind {
		case jTplText:
			p.pos++
			nodes = append(nodes, &jTplNode{kind: jNodeText, text: tok.val})
		case jTplExpr:
			p.pos++
			nodes = append(nodes, &jTplNode{kind: jNodeExpr, text: tok.val})
		case jTplStmt:
			kw := stmtKeyword(tok.val)
			if stopKeywords[kw] {
				return nodes, kw
			}
			p.pos++
			switch kw {
			case "set":
				rest := strings.TrimSpace(strings.TrimPrefix(tok.val, "set"))
				if node := p.parseSetStmt(rest); node != nil {
					nodes = append(nodes, node)
				}
			case "if":
				cond := strings.TrimSpace(strings.TrimPrefix(tok.val, "if"))
				nodes = append(nodes, p.parseIfStmt(cond))
			case "for":
				rest := strings.TrimSpace(strings.TrimPrefix(tok.val, "for"))
				if node := p.parseForStmt(rest); node != nil {
					nodes = append(nodes, node)
				}
			case "with":
				rest := strings.TrimSpace(strings.TrimPrefix(tok.val, "with"))
				nodes = append(nodes, p.parseWithStmt(rest))
			case "do":
				expr := strings.TrimSpace(strings.TrimPrefix(tok.val, "do"))
				if expr != "" {
					nodes = append(nodes, &jTplNode{kind: jNodeDo, text: expr})
				}
			case "break":
				nodes = append(nodes, &jTplNode{kind: jNodeBreak})
			case "continue":
				nodes = append(nodes, &jTplNode{kind: jNodeContinue})
			}
		default:
			p.pos++
		}
	}
	return nodes, ""
}

func (p *jTplParser) parseSetStmt(rest string) *jTplNode {
	lhs, rhs, hasEq := splitTopLevelAssign(rest)
	if hasEq {
		if strings.Contains(lhs, ".") && !strings.Contains(lhs, ",") {
			return &jTplNode{
				kind:       jNodeSetAttr,
				attrTarget: strings.TrimSpace(lhs),
				expr:       rhs,
			}
		}
		targets := parseTargetList(lhs)
		if len(targets) == 0 {
			return nil
		}
		return &jTplNode{
			kind:    jNodeSet,
			targets: targets,
			expr:    rhs,
		}
	}

	// Block set: {% set var [| filter] %} ... {% endset %}
	varName := rest
	filterExpr := ""
	if pipeIdx := findTopLevelChar(rest, '|'); pipeIdx > 0 {
		varName = strings.TrimSpace(rest[:pipeIdx])
		filterExpr = strings.TrimSpace(rest[pipeIdx+1:])
	}
	body, stopKw := p.parseBlock(map[string]bool{"endset": true})
	if stopKw == "endset" && p.pos < len(p.toks) {
		p.pos++
	}
	if varName == "" {
		return nil
	}
	return &jTplNode{
		kind:       jNodeSetBlock,
		targets:    []string{varName},
		filterExpr: filterExpr,
		body:       body,
	}
}

func (p *jTplParser) parseIfStmt(cond string) *jTplNode {
	node := &jTplNode{kind: jNodeIf}
	stops := map[string]bool{"elif": true, "else": true, "endif": true}
	curCond := cond
	for {
		body, stopKw := p.parseBlock(stops)
		node.branches = append(node.branches, jIfBranch{cond: curCond, body: body})
		if stopKw == "" || p.pos >= len(p.toks) {
			break
		}
		tok := p.toks[p.pos]
		p.pos++
		if stopKw == "endif" {
			break
		}
		if stopKw == "elif" {
			curCond = strings.TrimSpace(strings.TrimPrefix(tok.val, "elif"))
			continue
		}
		if stopKw == "else" {
			curCond = ""
			stops = map[string]bool{"endif": true}
			continue
		}
	}
	return node
}

func (p *jTplParser) parseForStmt(rest string) *jTplNode {
	targets, iterExpr, filterExpr, ok := parseInlineForHeader(rest)
	body, stopKw := p.parseBlock(map[string]bool{"else": true, "endfor": true})
	var elseBody []*jTplNode
	if stopKw == "else" && p.pos < len(p.toks) {
		p.pos++
		elseBody, stopKw = p.parseBlock(map[string]bool{"endfor": true})
	}
	if stopKw == "endfor" && p.pos < len(p.toks) {
		p.pos++
	}
	if !ok {
		return nil
	}
	return &jTplNode{
		kind:       jNodeFor,
		targets:    targets,
		expr:       iterExpr,
		filterExpr: filterExpr,
		body:       body,
		elseBody:   elseBody,
	}
}

func (p *jTplParser) parseWithStmt(rest string) *jTplNode {
	var bindings []jWithBinding
	if rest != "" {
		for _, part := range splitTopLevelCommas(rest) {
			k, v, ok := splitTopLevelAssign(part)
			if ok && k != "" {
				bindings = append(bindings, jWithBinding{name: strings.TrimSpace(k), expr: v})
			}
		}
	}
	body, stopKw := p.parseBlock(map[string]bool{"endwith": true})
	if stopKw == "endwith" && p.pos < len(p.toks) {
		p.pos++
	}
	return &jTplNode{
		kind:     jNodeWith,
		bindings: bindings,
		body:     body,
	}
}

// --- Parsing Helpers for Jinja Statement Headers ---

func splitTopLevelAssign(s string) (string, string, bool) {
	depth := 0
	inSingle, inDouble, escaped := false, false, false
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
			if depth > 0 {
				depth--
			}
		case '=':
			if depth == 0 {
				prev := byte(0)
				if i > 0 {
					prev = s[i-1]
				}
				next := byte(0)
				if i+1 < len(s) {
					next = s[i+1]
				}
				if prev != '!' && prev != '<' && prev != '>' && prev != '=' && next != '=' {
					return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
				}
			}
		}
	}
	return strings.TrimSpace(s), "", false
}

func findTopLevelChar(s string, target byte) int {
	depth := 0
	inSingle, inDouble, escaped := false, false, false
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
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && ch == target {
				return i
			}
		}
	}
	return -1
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	start := 0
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
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func parseTargetList(lhs string) []string {
	s := strings.TrimSpace(lhs)
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	var targets []string
	for _, part := range strings.Split(s, ",") {
		name := strings.TrimSpace(part)
		if name != "" && isValidIdent(name) {
			targets = append(targets, name)
		}
	}
	return targets
}

func isValidIdent(s string) bool {
	if len(s) == 0 || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

// findTopLevelKeyword returns the start index of keyword kw at depth 0 outside strings,
// ensuring word boundaries on both sides.
func findTopLevelKeyword(s string, kw string) int {
	depth := 0
	inSingle, inDouble, escaped := false, false, false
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
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && strings.HasPrefix(s[i:], kw) {
				leftOK := i == 0 || !isIdentPart(s[i-1])
				rightIdx := i + len(kw)
				rightOK := rightIdx == len(s) || !isIdentPart(s[rightIdx])
				if leftOK && rightOK {
					return i
				}
			}
		}
	}
	return -1
}

func parseInlineForHeader(rest string) ([]string, string, string, bool) {
	inIdx := findTopLevelKeyword(rest, "in")
	if inIdx <= 0 {
		return nil, "", "", false
	}
	targets := parseTargetList(rest[:inIdx])
	if len(targets) == 0 {
		return nil, "", "", false
	}
	rhs := strings.TrimSpace(rest[inIdx+2:])
	if rhs == "" {
		return nil, "", "", false
	}
	// Check for optional trailing "if <cond>" filter (without a matching top-level "else").
	if ifIdx := findTopLevelKeyword(rhs, "if"); ifIdx > 0 {
		afterIf := strings.TrimSpace(rhs[ifIdx+2:])
		if findTopLevelKeyword(afterIf, "else") < 0 {
			return targets, strings.TrimSpace(rhs[:ifIdx]), afterIf, true
		}
	}
	return targets, rhs, "", true
}

// --- Template Code Generator ---

func (c *transpileCtx) transpileTemplate(s string, unwrapAPIUrlencode bool) string {
	if !hasJinjaExpr(s) {
		return strconv.Quote(s)
	}

	toks := tokenizeJinjaTemplate(s)
	if len(toks) == 0 {
		return `""`
	}

	// Fast path: no {% ... %} statements at all.
	hasStmt := false
	for _, tok := range toks {
		if tok.kind == jTplStmt {
			hasStmt = true
			break
		}
	}
	if !hasStmt {
		if len(toks) == 1 {
			if toks[0].kind == jTplText {
				return strconv.Quote(toks[0].val)
			}
			exprSrc := toks[0].val
			if unwrapAPIUrlencode {
				exprSrc = unwrapOuterUrlencode(exprSrc)
			}
			return "String(" + c.transpileExpr(exprSrc) + ")"
		}
		var b strings.Builder
		b.WriteByte('`')
		for _, tok := range toks {
			if tok.kind == jTplText {
				b.WriteString(escapeJSTemplateLiteral(tok.val))
			} else {
				exprSrc := tok.val
				if unwrapAPIUrlencode {
					exprSrc = unwrapOuterUrlencode(exprSrc)
				}
				b.WriteString("${")
				b.WriteString(c.transpileExpr(exprSrc))
				b.WriteByte('}')
			}
		}
		b.WriteByte('`')
		return b.String()
	}

	nodes := parseJinjaTemplateAST(toks)
	return c.emitTemplateIIFE(nodes, unwrapAPIUrlencode)
}

func (c *transpileCtx) emitTemplateIIFE(nodes []*jTplNode, unwrapAPIUrlencode bool) string {
	// Optimize the common pattern: only set/do statements followed by a single {{ expr }} or no output.
	isSingleReturn := false
	hasOutput := false
	for i, n := range nodes {
		switch n.kind {
		case jNodeSet, jNodeSetAttr, jNodeSetBlock, jNodeDo:
			// non-outputting statement
		case jNodeExpr, jNodeText:
			hasOutput = true
			if i == len(nodes)-1 {
				isSingleReturn = true
			} else {
				isSingleReturn = false
			}
		default:
			hasOutput = true
			isSingleReturn = false
		}
		if hasOutput && i < len(nodes)-1 {
			isSingleReturn = false
			break
		}
	}

	c.pushScope()
	defer c.popScope()

	var lines []string
	indent := 1
	emit := func(line string) {
		pad := strings.Repeat("  ", indent)
		for _, sub := range strings.Split(line, "\n") {
			if sub == "" {
				lines = append(lines, "")
			} else {
				lines = append(lines, pad+sub)
			}
		}
	}

	if !hasOutput {
		c.hoistConditionalSets(nodes, emit)
		c.emitNodes(nodes, "", false, &indent, emit, 0)
		emit(`return "";`)
	} else if isSingleReturn {
		c.hoistConditionalSets(nodes[:len(nodes)-1], emit)
		c.emitNodes(nodes[:len(nodes)-1], "", false, &indent, emit, 0)
		last := nodes[len(nodes)-1]
		if last.kind == jNodeText {
			emit("return " + strconv.Quote(last.text) + ";")
		} else {
			exprSrc := last.text
			if unwrapAPIUrlencode {
				exprSrc = unwrapOuterUrlencode(exprSrc)
			}
			emit("return String(" + c.transpileExpr(exprSrc) + ");")
		}
	} else {
		outVar := c.allocTmpVar("_out")
		emit(fmt.Sprintf(`let %s = "";`, outVar))
		c.hoistConditionalSets(nodes, emit)
		c.emitNodes(nodes, outVar, unwrapAPIUrlencode, &indent, emit, 0)
		emit(fmt.Sprintf("return %s;", outVar))
	}

	body := strings.Join(lines, "\n")
	if strings.Contains(body, "await ") {
		return "(await (async () => {\n" + body + "\n})())"
	}
	return "(() => {\n" + body + "\n})()"
}

// hoistConditionalSets scans for variables first assigned inside {% if %} branches
// in the current scope (without descending into {% for %} or {% with %}), so they
// remain accessible after {% endif %} just like in Jinja2.
func (c *transpileCtx) hoistConditionalSets(nodes []*jTplNode, emit func(string)) {
	topDeclared := make(map[string]bool)
	condTargets := make(map[string]bool)
	var condOrder []string

	var scanIf func(ns []*jTplNode)
	scanIf = func(ns []*jTplNode) {
		for _, n := range ns {
			switch n.kind {
			case jNodeSet, jNodeSetBlock:
				for _, t := range n.targets {
					if !topDeclared[t] && !condTargets[t] {
						condTargets[t] = true
						condOrder = append(condOrder, t)
					}
				}
			case jNodeIf:
				for _, br := range n.branches {
					scanIf(br.body)
				}
			}
		}
	}

	for _, n := range nodes {
		switch n.kind {
		case jNodeSet, jNodeSetBlock:
			for _, t := range n.targets {
				topDeclared[t] = true
			}
		case jNodeIf:
			for _, br := range n.branches {
				scanIf(br.body)
			}
		}
	}

	scope := c.currentScope()
	for _, name := range condOrder {
		if _, exists := scope[name]; exists {
			continue
		}
		if outerExpr, hasOuter := c.lookupOuterIdent(name); hasOuter {
			jsName := c.allocLocalJSName(name)
			scope[name] = jsName
			emit(fmt.Sprintf("let %s = %s;", jsName, outerExpr))
		} else {
			jsName := c.allocLocalJSName(name)
			scope[name] = jsName
			emit(fmt.Sprintf("let %s;", jsName))
		}
	}
}

func (c *transpileCtx) emitNodes(nodes []*jTplNode, outVar string, unwrapAPIUrlencode bool, indent *int, emit func(string), loopDepth int) {
	for _, n := range nodes {
		switch n.kind {
		case jNodeText:
			if n.text != "" && outVar != "" {
				emit(fmt.Sprintf("%s += %s;", outVar, strconv.Quote(n.text)))
			}
		case jNodeExpr:
			if outVar != "" {
				exprSrc := n.text
				if unwrapAPIUrlencode {
					exprSrc = unwrapOuterUrlencode(exprSrc)
				}
				jsExpr := c.transpileExpr(exprSrc)
				emit(fmt.Sprintf("%s += String(%s ?? \"\");", outVar, jsExpr))
			}
		case jNodeSet:
			rhsSrc := n.expr
			if len(n.targets) > 1 && findTopLevelChar(rhsSrc, ',') >= 0 {
				rhsSrc = "[" + rhsSrc + "]"
			}
			// Evaluate RHS BEFORE binding new targets in local scope (avoids shadowing/TDZ bugs).
			jsRhs := c.transpileExpr(rhsSrc)
			if len(n.targets) == 1 {
				c.emitLocalAssign(n.targets[0], jsRhs, emit)
			} else {
				tmpArr := c.allocTmpVar("_tup")
				emit(fmt.Sprintf("const %s = Array.from(%s ?? []);", tmpArr, jsRhs))
				for i, t := range n.targets {
					c.emitLocalAssign(t, fmt.Sprintf("%s[%d]", tmpArr, i), emit)
				}
			}
		case jNodeSetAttr:
			jsRhs := c.transpileExpr(n.expr)
			jsTarget := c.transpileAttrTarget(n.attrTarget)
			emit(fmt.Sprintf("%s = %s;", jsTarget, jsRhs))
		case jNodeSetBlock:
			jsVal := c.emitTemplateIIFE(n.body, false)
			if n.filterExpr != "" {
				jsVal = c.applyFilterChain(jsVal, n.filterExpr)
			}
			c.emitLocalAssign(n.targets[0], jsVal, emit)
		case jNodeDo:
			emit(c.transpileExpr(n.text) + ";")
		case jNodeBreak:
			emit("break;")
		case jNodeContinue:
			emit("continue;")
		case jNodeIf:
			for i, br := range n.branches {
				if i == 0 {
					emit(fmt.Sprintf("if (%s) {", c.transpileExpr(br.cond)))
				} else if br.cond != "" {
					*indent--
					emit(fmt.Sprintf("} else if (%s) {", c.transpileExpr(br.cond)))
				} else {
					*indent--
					emit("} else {")
				}
				*indent++
				c.emitNodes(br.body, outVar, unwrapAPIUrlencode, indent, emit, loopDepth)
			}
			*indent--
			emit("}")
		case jNodeFor:
			c.emitForNode(n, outVar, unwrapAPIUrlencode, indent, emit, loopDepth+1)
		case jNodeWith:
			emit("{")
			*indent++
			// Evaluate all RHS expressions in outer scope first, then bind in child scope.
			vals := make([]string, len(n.bindings))
			for i, b := range n.bindings {
				vals[i] = c.transpileExpr(b.expr)
			}
			c.pushScope()
			for i, b := range n.bindings {
				c.emitLocalAssign(b.name, vals[i], emit)
			}
			c.hoistConditionalSets(n.body, emit)
			c.emitNodes(n.body, outVar, unwrapAPIUrlencode, indent, emit, loopDepth)
			c.popScope()
			*indent--
			emit("}")
		}
	}
}

func (c *transpileCtx) emitForNode(n *jTplNode, outVar string, unwrapAPIUrlencode bool, indent *int, emit func(string), loopDepth int) {
	jsIter := c.transpileExpr(n.expr)
	usesLoop := nodesReferenceIdent(n.body, "loop")
	hasElse := len(n.elseBody) > 0

	var ranVar string
	if hasElse {
		ranVar = c.allocTmpVar("_ran")
		emit(fmt.Sprintf("let %s = false;", ranVar))
	}

	c.pushScope()
	targetJS := make([]string, len(n.targets))
	scope := c.currentScope()
	for i, t := range n.targets {
		jsName := c.allocLocalJSName(t)
		scope[t] = jsName
		targetJS[i] = jsName
	}

	bindItem := func(itemExpr string) string {
		if len(targetJS) == 1 {
			return fmt.Sprintf("const %s = %s;", targetJS[0], itemExpr)
		}
		return fmt.Sprintf("const [%s] = %s;", strings.Join(targetJS, ", "), itemExpr)
	}

	if usesLoop {
		arrVar := c.allocTmpVar("_arr")
		idxVar := c.allocTmpVar("_i")
		if n.filterExpr != "" {
			rawVar := c.allocTmpVar("_item")
			jsFilter := c.transpileExpr(n.filterExpr)
			emit(fmt.Sprintf("const %s = Array.from(%s ?? []).filter(%s => { %s return Boolean(%s); });", arrVar, jsIter, rawVar, bindItem(rawVar), jsFilter))
		} else {
			emit(fmt.Sprintf("const %s = Array.from(%s ?? []);", arrVar, jsIter))
		}
		scope["loop"] = "loop"
		emit(fmt.Sprintf("for (let %s = 0; %s < %s.length; %s++) {", idxVar, idxVar, arrVar, idxVar))
		*indent++
		emit(bindItem(fmt.Sprintf("%s[%s]", arrVar, idxVar)))
		emit(fmt.Sprintf("const loop = { index: %s + 1, index0: %s, revindex: %s.length - %s, revindex0: %s.length - 1 - %s, first: %s === 0, last: %s === %s.length - 1, length: %s.length, depth: %d, depth0: %d, cycle: (..._a) => _a[%s %% _a.length] };",
			idxVar, idxVar, arrVar, idxVar, arrVar, idxVar, idxVar, idxVar, arrVar, arrVar, loopDepth, loopDepth-1, idxVar))
		if hasElse {
			emit(fmt.Sprintf("%s = true;", ranVar))
		}
		c.hoistConditionalSets(n.body, emit)
		c.emitNodes(n.body, outVar, unwrapAPIUrlencode, indent, emit, loopDepth)
		*indent--
		emit("}")
	} else {
		if len(targetJS) == 1 {
			emit(fmt.Sprintf("for (const %s of Array.from(%s ?? [])) {", targetJS[0], jsIter))
		} else {
			emit(fmt.Sprintf("for (const [%s] of Array.from(%s ?? [])) {", strings.Join(targetJS, ", "), jsIter))
		}
		*indent++
		if n.filterExpr != "" {
			emit(fmt.Sprintf("if (!(%s)) continue;", c.transpileExpr(n.filterExpr)))
		}
		if hasElse {
			emit(fmt.Sprintf("%s = true;", ranVar))
		}
		c.hoistConditionalSets(n.body, emit)
		c.emitNodes(n.body, outVar, unwrapAPIUrlencode, indent, emit, loopDepth)
		*indent--
		emit("}")
	}
	c.popScope()

	if hasElse {
		emit(fmt.Sprintf("if (!%s) {", ranVar))
		*indent++
		c.emitNodes(n.elseBody, outVar, unwrapAPIUrlencode, indent, emit, loopDepth-1)
		*indent--
		emit("}")
	}
}

func (c *transpileCtx) emitLocalAssign(name string, jsRhs string, emit func(string)) {
	scope := c.currentScope()
	if jsName, exists := scope[name]; exists {
		emit(fmt.Sprintf("%s = %s;", jsName, jsRhs))
		return
	}
	jsName := c.allocLocalJSName(name)
	scope[name] = jsName
	emit(fmt.Sprintf("let %s = %s;", jsName, jsRhs))
}

func (c *transpileCtx) transpileAttrTarget(raw string) string {
	parts := strings.Split(raw, ".")
	if len(parts) == 0 {
		return raw
	}
	root := strings.TrimSpace(parts[0])
	resolved := c.resolveIdent(root)
	parts[0] = resolved
	for i := 1; i < len(parts); i++ {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, ".")
}

func (c *transpileCtx) applyFilterChain(jsExpr string, filterChain string) string {
	p := &jParser{
		ctx:  c,
		toks: tokenizeJinja("|" + filterChain),
		pos:  0,
	}
	for p.peek().kind == jPipe {
		p.next()
		if p.peek().kind != jIdent {
			break
		}
		filterName := p.next().val
		var args []jArg
		if p.peek().kind == jLParen {
			args = p.parseArgList()
		}
		jsExpr = p.applyFilter(jsExpr, filterName, args)
	}
	return jsExpr
}

// nodesReferenceIdent reports whether any expression inside nodes references ident.
func nodesReferenceIdent(nodes []*jTplNode, ident string) bool {
	checkExpr := func(src string) bool {
		if !strings.Contains(src, ident) {
			return false
		}
		for _, tok := range tokenizeJinja(src) {
			if tok.kind == jIdent && tok.val == ident {
				return true
			}
		}
		return false
	}
	for _, n := range nodes {
		switch n.kind {
		case jNodeExpr, jNodeDo:
			if checkExpr(n.text) {
				return true
			}
		case jNodeSet, jNodeSetAttr:
			if checkExpr(n.expr) {
				return true
			}
		case jNodeSetBlock:
			if nodesReferenceIdent(n.body, ident) {
				return true
			}
		case jNodeIf:
			for _, br := range n.branches {
				if (br.cond != "" && checkExpr(br.cond)) || nodesReferenceIdent(br.body, ident) {
					return true
				}
			}
		case jNodeFor:
			if checkExpr(n.expr) || (n.filterExpr != "" && checkExpr(n.filterExpr)) || nodesReferenceIdent(n.elseBody, ident) {
				return true
			}
			// Nested for-loop shadows `loop` inside its own body.
			if ident != "loop" && nodesReferenceIdent(n.body, ident) {
				return true
			}
		case jNodeWith:
			for _, b := range n.bindings {
				if checkExpr(b.expr) {
					return true
				}
			}
			if nodesReferenceIdent(n.body, ident) {
				return true
			}
		}
	}
	return false
}
