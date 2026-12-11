package configstore

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

const searchConf = `[c]
name=Charlie
group=x
[a]
name=alpha
group=y
[b]
name=Bravo
[d]
name=delta
group=x
`

func searchSession(t *testing.T) *Session {
	t.Helper()
	s, _ := newTestStore(t, searchConf)
	ss, err := s.Open(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(ss.Close)
	return ss
}

func ids(items []Item) []string {
	out := []string{}
	for _, i := range items {
		out = append(out, i["id"].(string))
	}

	return out
}

func query(t *testing.T, s string) any {
	t.Helper()
	var q any
	if err := json.Unmarshal([]byte(s), &q); err != nil {
		t.Fatal(err)
	}

	return q
}

func intPtr(i int) *int { return &i }

func TestNormalizeSort(t *testing.T) {
	got := NormalizeSort([]string{"id", "name DESC", "group  asc", "other desc"})
	want := []SortSpec{{"id", "asc"}, {"name", "desc"}, {"group", "asc"}, {"other", "desc"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("NormalizeSort %v, want %v", got, want)
	}
}

func TestSearchSimple(t *testing.T) {
	ss := searchSession(t)
	r, err := ss.Search(SearchInfo{})
	if err != nil {
		t.Fatal(err)
	}

	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"c", "a", "b", "d"}) {
		t.Errorf("file order %v", got)
	}

	if r.TotalCount != 4 || r.PrevCursor != 0 || r.NextCursor != nil {
		t.Errorf("unexpected paging %+v", r)
	}

	if !reflect.DeepEqual(r.Items[0], Item{"id": "c", "name": "Charlie", "group": "x"}) {
		t.Errorf("item %v", r.Items[0])
	}

	r, _ = ss.Search(SearchInfo{Limit: 2, Cursor: 1})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("page %v", got)
	}

	if r.NextCursor == nil || *r.NextCursor != 3 || r.PrevCursor != 1 || r.TotalCount != 4 {
		t.Errorf("unexpected paging %+v", r)
	}

	r, _ = ss.Search(SearchInfo{Sort: []SortSpec{{"id", "desc"}}})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"d", "c", "b", "a"}) {
		t.Errorf("id desc %v", got)
	}
}

func TestSearchSortByField(t *testing.T) {
	ss := searchSession(t)
	// string compare, case sensitive like Perl cmp; missing keys sort first
	r, _ := ss.Search(SearchInfo{Sort: []SortSpec{{"group", "asc"}, {"name", "desc"}}})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"b", "d", "c", "a"}) {
		t.Errorf("sorted %v", got)
	}
}

func TestSearchQuery(t *testing.T) {
	ss := searchSession(t)
	for _, tt := range []struct {
		name  string
		query string
		want  []string
	}{
		{"equals", `{"op":"equals","field":"group","value":"x"}`, []string{"c", "d"}},
		{"equals is case sensitive", `{"op":"equals","field":"name","value":"charlie"}`, []string{}},
		{"not_equals skips missing keys", `{"op":"not_equals","field":"group","value":"x"}`, []string{"a"}},
		{"equals null", `{"op":"equals","field":"group","value":null}`, []string{"b"}},
		{"not_equals null", `{"op":"not_equals","field":"group","value":null}`, []string{"c", "a", "d"}},
		{"contains is case insensitive", `{"op":"contains","field":"name","value":"RAV"}`, []string{"b"}},
		{"contains empty", `{"op":"contains","field":"group","value":""}`, []string{"c", "a", "d"}},
		{"contains null", `{"op":"contains","field":"group","value":null}`, []string{}},
		{"starts_with", `{"op":"starts_with","field":"name","value":"d"}`, []string{"d"}},
		{"ends_with", `{"op":"ends_with","field":"name","value":"LIE"}`, []string{"c"}},
		{"regexp chars are literal", `{"op":"contains","field":"name","value":"."}`, []string{}},
		{"and", `{"op":"and","values":[{"op":"equals","field":"group","value":"x"},{"op":"starts_with","field":"name","value":"c"}]}`, []string{"c"}},
		{"or", `{"op":"or","values":[{"op":"equals","field":"id","value":"a"},{"op":"equals","field":"id","value":"b"}]}`, []string{"a", "b"}},
		{"not", `{"op":"not","value":{"op":"equals","field":"group","value":"x"}}`, []string{"a", "b"}},
		{"upper case op", `{"op":"EQUALS","field":"id","value":"d"}`, []string{"d"}},
		{"number value", `{"op":"equals","field":"id","value":1}`, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := ss.Search(SearchInfo{Query: query(t, tt.query)})
			if err != nil {
				t.Fatal(err)
			}

			if got := ids(r.Items); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSearchQueryErrors(t *testing.T) {
	ss := searchSession(t)
	for _, q := range []string{
		`"string"`,
		`{"op":"bogus","field":"id","value":"a"}`,
		`{"op":"and","values":"notarray"}`,
		`{"op":"not","value":null}`,
	} {
		if _, err := ss.Search(SearchInfo{Query: query(t, q)}); err == nil {
			t.Errorf("query %s: expected an error", q)
		}
	}
}

func TestSearchFilteredPaging(t *testing.T) {
	ss := searchSession(t)
	q := `{"op":"contains","field":"name","value":"a"}`
	// Perl quirk kept: total_count is the number of sections, not of matches
	r, _ := ss.Search(SearchInfo{Query: query(t, q), Limit: 2})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"c", "a"}) {
		t.Errorf("page 1 %v", got)
	}

	if r.TotalCount != 4 || r.NextCursor == nil || *r.NextCursor != 2 {
		t.Errorf("unexpected paging %+v", r)
	}

	r, _ = ss.Search(SearchInfo{Query: query(t, q), Limit: 2, Cursor: 2})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"b", "d"}) {
		t.Errorf("page 2 %v", got)
	}

	if r.NextCursor != nil || r.PrevCursor != 2 {
		t.Errorf("unexpected paging %+v", r)
	}

	// with a sort, total_count is the number of matches
	r, _ = ss.Search(SearchInfo{Query: query(t, `{"op":"equals","field":"group","value":"x"}`), Sort: []SortSpec{{"name", "desc"}}, Limit: 1})
	if got := ids(r.Items); !reflect.DeepEqual(got, []string{"d"}) {
		t.Errorf("sorted filtered %v", got)
	}

	if r.TotalCount != 2 || r.NextCursor == nil || *r.NextCursor != 1 {
		t.Errorf("unexpected paging %+v", r)
	}

	_ = intPtr
}
