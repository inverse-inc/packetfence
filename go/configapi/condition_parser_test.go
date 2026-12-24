package configapi

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestConditionParserGolden compares the condition parser with the results
// of pf::condition_parser (testdata/condition_parser/capture.pl)
func TestConditionParserGolden(t *testing.T) {
	b, err := os.ReadFile("testdata/condition_parser/golden.json")
	if err != nil {
		t.Fatal(err)
	}

	var golden struct {
		Strings []struct {
			Condition string         `json:"condition"`
			AST       any            `json:"ast"`
			Error     any            `json:"error"`
			Object    map[string]any `json:"object"`
			TopLevel  map[string]any `json:"top_level"`
			String    string         `json:"string"`
			Died      string         `json:"died"`
		} `json:"strings"`
		Objects []struct {
			Object map[string]any `json:"object"`
			String string         `json:"string"`
		} `json:"objects"`
	}

	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}

	arrayRef := regexp.MustCompile(`ARRAY\(0x[0-9a-f]+\)`)
	for _, g := range golden.Strings {
		ast, perr := ParseConditionString(g.Condition)
		var gotErr any = ""
		if perr != nil {
			// as JSON
			json.Unmarshal([]byte(asJSON(perr)), &gotErr)
		}

		if !sameJSON(ast, g.AST) || !sameJSON(gotErr, g.Error) {
			t.Errorf("%q: parse\ngot  %s %s\nwant %s %s", g.Condition, asJSON(ast), asJSON(gotErr), asJSON(g.AST), asJSON(g.Error))
			continue
		}

		obj, err := ASTToObject(ast)
		if g.Died != "" {
			if err == nil || err.Error() != g.Died {
				t.Errorf("%q: ast_to_object: got %v, want the error %q", g.Condition, err, g.Died)
			}

			continue
		}

		if err != nil || !sameJSON(obj, g.Object) {
			t.Errorf("%q: ast_to_object\ngot  %s %v\nwant %s", g.Condition, asJSON(obj), err, asJSON(g.Object))
			continue
		}

		top := TopLevelCondition(obj)
		if !sameJSON(top, g.TopLevel) {
			t.Errorf("%q: top_level_condition\ngot  %s\nwant %s", g.Condition, asJSON(top), asJSON(g.TopLevel))
		}

		got := ObjectToStr(top)
		if arrayRef.MatchString(g.String) {
			// Perl interpolates the array ref of an AST in the condition (a
			// ${var} or a function as a parameter, a function compared): Go
			// writes it as a condition. The value is always a string, as in
			// Perl: a function or an undef there does not give the same
			// condition back.
			if _, perr := ParseConditionString(got); perr != nil || strings.Contains(got, "ARRAY(") {
				t.Errorf("%q: object_to_str: got %q (%v)", g.Condition, got, perr)
			}

			continue
		}

		if got != g.String {
			t.Errorf("%q: object_to_str: got %q, want %q", g.Condition, got, g.String)
		}
	}

	for _, g := range golden.Objects {
		if got := ObjectToStr(g.Object); got != g.String {
			t.Errorf("object_to_str(%s): got %q, want %q", asJSON(g.Object), got, g.String)
		}
	}
}
