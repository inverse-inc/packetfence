package configapi

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The condition parser is pf::condition_parser: the conditions of the filter
// engines, as strings in the files and as objects in the API.
//
//	EXPR = OR || OR | OR
//	OR   = CMP && CMP | CMP
//	CMP  = VAL OP ID | VAL OP STRING | FACT
//	OP   = '==' | '!=' | '=~' | '!~' | '>' | '>=' | '<' | '<='
//	VAL  = ID | FUNC
//	FUNC = ID '(' PARAMS ')'
//	PARAM  = VAR | STRING | FUNC | ID
//	VAR    = '${' VAR_ID '}'
//	FACT = ! FACT | '(' EXPR ')' | ID | FUNC
//
// An AST is a string (an id) or a []any: {"AND"|"OR", ast...}, {op, ast,
// ast} for a comparison, {"NOT", ast}, {"FUNC", name, []any params},
// {"VAR", id}. nil is an undef.

// trueCondition is $TRUE_CONDITION of pf::constants::condition_parser
const trueCondition = "true"

// ConditionParseError is the error of parse_condition_string
// (format_parse_error)
type ConditionParseError struct {
	Offset           int    `json:"offset"`
	Message          string `json:"message"`
	Condition        string `json:"condition"`
	HighlightedError string `json:"highlighted_error"`
}

func (e *ConditionParseError) Error() string { return e.Message }

func newConditionParseError(msg, s string, pos int) *ConditionParseError {
	return &ConditionParseError{Offset: pos, Message: msg, Condition: s, HighlightedError: highlightConditionError(msg, s, pos)}
}

// highlightConditionError is highlight_error: the condition with a marker
// under the position of the error
func highlightConditionError(msg, s string, pos int) string {
	out := "parse error: " + msg + "\n" + s + "\n"
	if pos == 0 {
		return out + "^ " + strings.Repeat("~", max(len(s)-2, 0)) + "\n"
	}

	pre := strings.Repeat("~", pos-1) + " "
	post := " " + strings.Repeat("~", max(len(s)-len(pre)-2, 0))
	return out + pre + "^" + post + "\n"
}

var (
	condSpaceRe   = regexp.MustCompile(`^\s*`)
	condOrRe      = regexp.MustCompile(`^\s*\|{1,2}`)
	condAndRe     = regexp.MustCompile(`^\s*&{1,2}`)
	condOpenRe    = regexp.MustCompile(`^\s*\(`)
	condCloseRe   = regexp.MustCompile(`^\s*\)`)
	condCommaRe   = regexp.MustCompile(`^\s*,\s*`)
	condNotRe     = regexp.MustCompile(`^\s*!`)
	condCmpRe     = regexp.MustCompile(`^\s*(==|!=|=~|!~|<=|<|>=|>)`)
	condIDRe      = regexp.MustCompile(`^\s*([a-zA-Z0-9_]+(?:[.\-][a-zA-Z0-9_]+)*)`)
	condVarRe     = regexp.MustCompile(`^\s*\$\{([a-zA-Z0-9_]+(?:[.\-][a-zA-Z0-9_]+)*)\}`)
	condDQuoteRe  = regexp.MustCompile(`^\s*"((?:[^"\\]|\\"|\\\\)*?)"`)
	condSQuoteRe  = regexp.MustCompile(`^\s*'((?:[^'\\]|\\'|\\\\)*?)'`)
	condAnyCharRe = regexp.MustCompile(`^(?s).`)
)

// conditionParser is the state of a parse: the string and the position
// (pos of $_)
type conditionParser struct {
	s   string
	pos int
}

// match matches re at the position, and moves past the match (a /\G.../gc)
func (p *conditionParser) match(re *regexp.Regexp) []string {
	m := re.FindStringSubmatch(p.s[p.pos:])
	if m != nil {
		p.pos += len(m[0])
	}

	return m
}

func (p *conditionParser) fail(msg string) {
	panic(newConditionParseError(msg, p.s, p.pos))
}

// ParseConditionString is parse_condition_string: the AST of a condition,
// or the error. An empty condition is true().
func ParseConditionString(s string) (ast any, err *ConditionParseError) {
	p := &conditionParser{s: s}
	p.match(condSpaceRe)
	if p.pos == len(s) {
		return []any{"FUNC", trueCondition, []any{}}, nil
	}

	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*ConditionParseError)
			if !ok {
				panic(r)
			}

			ast, err = nil, e
		}
	}()

	expr := p.parseExpr()
	p.match(condSpaceRe)
	if p.match(condAnyCharRe) != nil {
		return nil, newConditionParseError("Invalid character(s)", s, p.pos-1)
	}

	return expr, nil
}

func (p *conditionParser) parseExpr() any {
	expr := []any{p.parseOr()}
	for p.match(condOrRe) != nil {
		expr = append(expr, p.parseOr())
	}

	if len(expr) == 1 {
		return expr[0]
	}

	return append([]any{"OR"}, expr...)
}

func (p *conditionParser) parseOr() any {
	expr := []any{p.parseCmp()}
	for p.match(condAndRe) != nil {
		expr = append(expr, p.parseCmp())
	}

	if len(expr) == 1 {
		return expr[0]
	}

	return append([]any{"AND"}, expr...)
}

func (p *conditionParser) parseCmp() any {
	old := p.pos
	if id, ok := p.parseID(); ok {
		var a any = id
		if p.match(condOpenRe) != nil {
			a = p.parseFunc(id)
		}

		if m := p.match(condCmpRe); m != nil {
			var b any
			if id, ok := p.parseID(); ok {
				b = id
			} else if s, ok := p.parseString(); ok {
				b = s
			} else {
				p.fail("Invalid format")
			}

			return []any{m[1], a, b}
		}
	}

	p.pos = old
	return p.parseFact()
}

func (p *conditionParser) parseString() (string, bool) {
	if m := p.match(condDQuoteRe); m != nil {
		return strings.ReplaceAll(strings.ReplaceAll(m[1], `\"`, `"`), `\\`, `\`), true
	}

	if m := p.match(condSQuoteRe); m != nil {
		return strings.ReplaceAll(strings.ReplaceAll(m[1], `\'`, `'`), `\\`, `\`), true
	}

	return "", false
}

func (p *conditionParser) parseFunc(f string) any {
	params := []any{}
	if p.match(condCloseRe) != nil {
		return []any{"FUNC", f, params}
	}

	params = append(params, p.parseParam())
	for p.match(condCommaRe) != nil {
		params = append(params, p.parseParam())
	}

	if p.match(condCloseRe) == nil {
		p.fail("Function " + f + " is not closed ")
	}

	return []any{"FUNC", f, params}
}

// parseParam is _parse_param: an invalid parameter is an undef (Perl
// formats the error but does not die)
func (p *conditionParser) parseParam() any {
	if id, ok := p.parseID(); ok {
		if p.match(condOpenRe) != nil {
			return p.parseFunc(id)
		}

		return id
	}

	if m := p.match(condVarRe); m != nil {
		return []any{"VAR", m[1]}
	}

	if s, ok := p.parseString(); ok {
		return s
	}

	return nil
}

func (p *conditionParser) parseFact() any {
	if p.match(condNotRe) != nil {
		return []any{"NOT", p.parseFact()}
	}

	if p.match(condOpenRe) != nil {
		expr := p.parseExpr()
		if p.match(condCloseRe) != nil {
			return expr
		}

		p.match(condSpaceRe)
		p.fail("No closing ')' invalid character or end of line found")
	}

	if id, ok := p.parseID(); ok {
		if p.match(condOpenRe) != nil {
			return p.parseFunc(id)
		}

		return id
	}

	p.match(condSpaceRe)
	p.fail("Invalid character(s)")
	return nil
}

func (p *conditionParser) parseID() (string, bool) {
	if m := p.match(condIDRe); m != nil {
		return m[1], true
	}

	return "", false
}

var (
	condOpsWithValues = map[string]string{"AND": "and", "OR": "or"}
	condObjOps        = map[string]string{"and": "&&", "or": "||"}
	condObjNotOps     = map[string]string{"not_and": "&&", "not_or": "||"}
	condOpBinary      = map[string]string{
		"==": "equals", "!=": "not_equals", "=~": "regex", "!~": "not_regex",
		">": "greater", ">=": "greater_equals", "<": "lower", "<=": "lower_equals",
	}
	condOpBinaryInverse = map[string]string{
		"==": "not_equals", "!=": "equals", "=~": "not_regex", "!~": "regex",
		">": "lower_equals", ">=": "lower", "<": "greater_equals", "<=": "greater",
	}
	condROpBinary = func() map[string]string {
		m := map[string]string{}
		for k, v := range condOpBinary {
			m[v] = k
		}

		return m
	}()
	condTopLevelOps = map[string]bool{"and": true, "or": true, "not_and": true, "not_or": true}
)

// ConditionASTError is a tree ast_to_object cannot convert: Perl dies on it
type ConditionASTError string

func (e ConditionASTError) Error() string { return string(e) }

// ASTToObject is ast_to_object: the condition object of an AST. A ! on an
// id is an error (Perl dies).
func ASTToObject(ast any) (map[string]any, error) {
	node, ok := ast.([]any)
	if !ok {
		// an id, or the undef of a failed parse
		return map[string]any{"op": "var", "field": ast}, nil
	}

	op, _ := node[0].(string)
	if o, ok := condOpsWithValues[op]; ok {
		values, err := astListToObjects(node[1:])
		if err != nil {
			return nil, err
		}

		return map[string]any{"op": o, "values": values}, nil
	}

	if o, ok := condOpBinary[op]; ok {
		return map[string]any{"op": o, "field": node[1], "value": node[2]}, nil
	}

	switch op {
	case "FUNC":
		f, _ := node[1].(string)
		if f == trueCondition {
			return map[string]any{"op": f}, nil
		}

		args, _ := node[2].([]any)
		return map[string]any{"op": f, "field": listAt(args, 0), "value": listAt(args, 1)}, nil
	case "NOT":
		sub, ok := node[1].([]any)
		if !ok {
			return nil, ConditionASTError(fmt.Sprintf("Can't use string (%q) as an ARRAY ref while \"strict refs\" in use", fmt.Sprint(node[1])))
		}

		subOp, _ := sub[0].(string)
		if o, ok := condOpsWithValues[subOp]; ok {
			values, err := astListToObjects(sub[1:])
			if err != nil {
				return nil, err
			}

			return map[string]any{"op": "not_" + o, "values": values}, nil
		}

		if o, ok := condOpBinaryInverse[subOp]; ok {
			return map[string]any{"op": o, "field": sub[1], "value": sub[2]}, nil
		}

		obj, err := ASTToObject(sub)
		if err != nil {
			return nil, err
		}

		return map[string]any{"op": "not_and", "values": []any{obj}}, nil
	}

	return nil, nil
}

func astListToObjects(asts []any) ([]any, error) {
	values := make([]any, 0, len(asts))
	for _, a := range asts {
		obj, err := ASTToObject(a)
		if err != nil {
			return nil, err
		}

		values = append(values, obj)
	}

	return values, nil
}

func listAt(l []any, i int) any {
	if i < len(l) {
		return l[i]
	}

	return nil
}

// TopLevelCondition is top_level_condition: the condition with an op that
// has values at the top, else wrapped in an and
func TopLevelCondition(condition map[string]any) map[string]any {
	if op, _ := condition["op"].(string); condTopLevelOps[op] {
		return condition
	}

	return map[string]any{"op": "and", "values": []any{condition}}
}

// ObjectToStr is object_to_str: the string of a condition object, without
// its outer parentheses
func ObjectToStr(obj map[string]any) string {
	str := objectToStr(obj)
	if strings.HasPrefix(str, "(") {
		str = strings.TrimSuffix(str[1:], ")")
	}

	return str
}

var (
	condEscapeRe = regexp.MustCompile(`(["\\])`)
	condBareIDRe = regexp.MustCompile(`^[a-zA-Z0-9_]+(?:[.\-][a-zA-Z0-9_]+)*$`)
)

func objectToStr(obj map[string]any) string {
	op := conditionString(obj["op"])
	if op == trueCondition {
		return "true()"
	}

	values, _ := obj["values"].([]any)
	if join, ok := condObjOps[op]; ok {
		if len(values) == 1 {
			return ObjectToStr(conditionObject(values[0]))
		}

		return "(" + joinConditions(values, join) + ")"
	}

	if join, ok := condObjNotOps[op]; ok {
		return "!(" + joinConditions(values, join) + ")"
	}

	value := condEscapeRe.ReplaceAllString(conditionString(obj["value"]), `\$1`)
	field := conditionString(obj["field"])
	if rop, ok := condROpBinary[op]; ok {
		return field + " " + rop + ` "` + value + `"`
	}

	return op + "(" + field + `, "` + value + `")`
}

func joinConditions(values []any, join string) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, objectToStr(conditionObject(v)))
	}

	return strings.Join(parts, " "+join+" ")
}

func conditionObject(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}

	return m
}

// conditionString is the string of a value of a condition object as Perl
// interpolates it. The field of a function can be an AST (a ${var}, a
// function): it is written back as a condition (Perl writes ARRAY(0x...)).
func conditionString(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'g', 15, 64)
	case bool:
		if v {
			return "1"
		}

		return ""
	case []any:
		return astToStr(v)
	}

	return fmt.Sprint(v)
}

// astToStr writes an AST parameter back as a condition
func astToStr(node []any) string {
	op, _ := listAt(node, 0).(string)
	switch op {
	case "VAR":
		return "${" + conditionString(listAt(node, 1)) + "}"
	case "FUNC":
		params, _ := listAt(node, 2).([]any)
		parts := make([]string, 0, len(params))
		for _, p := range params {
			if s, ok := p.(string); ok && !condBareIDRe.MatchString(s) {
				parts = append(parts, `"`+condEscapeRe.ReplaceAllString(s, `\$1`)+`"`)
				continue
			}

			parts = append(parts, conditionString(p))
		}

		return conditionString(listAt(node, 1)) + "(" + strings.Join(parts, ", ") + ")"
	}

	return fmt.Sprint(node)
}
