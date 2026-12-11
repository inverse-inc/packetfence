package configstore

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// SortSpec is a sort field, Dir is "asc" or "desc"
type SortSpec struct {
	Field string
	Dir   string
}

var sortDirRe = regexp.MustCompile(`(?i)  *(DESC|ASC)$`)

// NormalizeSort parses "field [ASC|DESC]" specs (normalize_sort_specs)
func NormalizeSort(specs []string) []SortSpec {
	out := make([]SortSpec, 0, len(specs))
	for _, s := range specs {
		dir := "asc"
		if m := sortDirRe.FindStringSubmatchIndex(s); m != nil {
			dir = strings.ToLower(s[m[2]:m[3]])
			s = s[:m[0]]
		}

		out = append(out, SortSpec{Field: s, Dir: dir})
	}

	return out
}

// SearchInfo is a search on the items, Query is the decoded JSON query
type SearchInfo struct {
	Query  any
	Sort   []SortSpec
	Cursor int
	Limit  int
}

// SearchResult is a page of raw items (with the "id" key)
type SearchResult struct {
	Items      []Item
	PrevCursor int
	NextCursor *int
	TotalCount int
}

// Search is pf::UnifiedApi::Search::Builder::Config::search, quirks
// included: with a query and no sort, total_count is the number of items, not
// of matches
func (ss *Session) Search(info SearchInfo) (*SearchResult, error) {
	var cond condition
	if info.Query != nil {
		var err error
		if cond, err = buildCondition(info.Query); err != nil {
			return nil, err
		}
	}

	if info.Limit <= 0 {
		info.Limit = 25
	}

	if info.Cursor < 0 {
		info.Cursor = 0
	}

	sortByID := len(info.Sort) == 1 && info.Sort[0].Field == "id"
	if len(info.Sort) == 0 || (cond == nil && sortByID) {
		return ss.searchSimple(info, cond, sortByID), nil
	}

	if cond == nil {
		cond = func(Item) bool { return true }
	}

	var items []Item
	for _, item := range ss.ReadAll("id") {
		if cond(item) {
			items = append(items, item)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		return compareItems(items[i], items[j], info.Sort) < 0
	})

	r := &SearchResult{PrevCursor: info.Cursor, TotalCount: len(items)}
	if info.Cursor < len(items) {
		items = items[info.Cursor:]
	} else {
		items = nil
	}

	if len(items) > info.Limit {
		next := info.Cursor + info.Limit
		r.NextCursor = &next
		items = items[:info.Limit]
	}

	r.Items = nonNil(items)
	return r, nil
}

// searchSimple is search_simple and search_filtered_simple: the items in the
// file order, or by id
func (ss *Session) searchSimple(info SearchInfo, cond condition, sortByID bool) *SearchResult {
	ids := ss.IDs()
	if sortByID {
		if info.Sort[0].Dir == "desc" {
			sort.Sort(sort.Reverse(sort.StringSlice(ids)))
		} else {
			sort.Strings(ids)
		}
	}

	r := &SearchResult{PrevCursor: info.Cursor, TotalCount: len(ids)}
	items := []Item{}
	if cond == nil {
		if info.Cursor < len(ids) {
			ids = ids[info.Cursor:]
		} else {
			ids = nil
		}

		if len(ids) > info.Limit {
			next := info.Cursor + info.Limit
			r.NextCursor = &next
			ids = ids[:info.Limit]
		}

		for _, id := range ids {
			items = append(items, ss.Read(id, "id"))
		}

		r.Items = items
		return r
	}

	toSkip := info.Cursor
	for _, id := range ids {
		item := ss.Read(id, "id")
		if !cond(item) {
			continue
		}

		if len(items) >= info.Limit {
			next := info.Cursor + info.Limit
			r.NextCursor = &next
			break
		}

		if toSkip > 0 {
			toSkip--
			continue
		}

		items = append(items, item)
	}

	r.Items = items
	return r
}

func nonNil(items []Item) []Item {
	if items == nil {
		return []Item{}
	}

	return items
}

// compareItems is pf::util::mcmp with make_string_cmp/make_string_rcmp: a
// missing value sorts first
func compareItems(a, b Item, specs []SortSpec) int {
	for _, s := range specs {
		x, y := a, b
		if s.Dir == "desc" {
			x, y = b, a
		}

		if r := compareKey(x, y, s.Field); r != 0 {
			return r
		}
	}

	return 0
}

func compareKey(a, b Item, key string) int {
	av, aok := a[key]
	bv, bok := b[key]
	switch {
	case aok && bok:
		as, adef := scalarString(av)
		bs, bdef := scalarString(bv)
		switch {
		case !adef && !bdef:
			return 0
		case !bdef:
			return 1
		case !adef:
			return -1
		}

		return strings.Compare(as, bs)
	case aok:
		return 1
	case bok:
		return -1
	}

	return 0
}

// scalarString is the string value of an item value, false when undefined
func scalarString(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	case []string:
		// Perl would compare an array ref address, join is more useful
		return strings.Join(v, "\n"), true
	default:
		return fmt.Sprint(v), true
	}
}

// condition matches an item
type condition func(Item) bool

var logicalOps = map[string]bool{"and": true, "or": true}

// buildCondition is query_to_condition on the decoded JSON query
func buildCondition(q any) (condition, error) {
	query, ok := q.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("query is an invalid type")
	}

	opName, _ := query["op"].(string)
	op := strings.ToLower(opName)
	value := query["value"]
	switch op {
	case "and", "or":
		values, ok := query["values"].([]any)
		if !ok {
			return nil, fmt.Errorf("Op '%s' values must be an array", op)
		}

		conds := make([]condition, 0, len(values))
		for _, v := range values {
			c, err := buildCondition(v)
			if err != nil {
				return nil, err
			}

			conds = append(conds, c)
		}

		if len(conds) == 1 {
			return conds[0], nil
		}

		if op == "and" {
			return func(i Item) bool {
				for _, c := range conds {
					if !c(i) {
						return false
					}
				}

				return true
			}, nil
		}

		return func(i Item) bool {
			for _, c := range conds {
				if c(i) {
					return true
				}
			}

			return false
		}, nil
	case "not":
		c, err := buildCondition(value)
		if err != nil {
			return nil, err
		}

		return func(i Item) bool { return !c(i) }, nil
	case "equals", "not_equals", "contains", "starts_with", "ends_with":
	default:
		return nil, fmt.Errorf("%s is an invalid op", op)
	}

	field, _ := query["field"].(string)
	if value == nil {
		// key_undef with not_defined/is_defined, the others never match
		switch op {
		case "equals":
			return func(i Item) bool { _, def := scalarString(i[field]); return !def }, nil
		case "not_equals":
			return func(i Item) bool { _, def := scalarString(i[field]); return def }, nil
		default:
			return func(Item) bool { return false }, nil
		}
	}

	want := jsonScalarString(value)
	var match func(string) bool
	switch op {
	case "equals":
		match = func(s string) bool { return s == want }
	case "not_equals":
		match = func(s string) bool { return s != want }
	case "contains":
		lw := strings.ToLower(want)
		match = func(s string) bool { return strings.Contains(strings.ToLower(s), lw) }
	case "starts_with":
		lw := strings.ToLower(want)
		match = func(s string) bool { return strings.HasPrefix(strings.ToLower(s), lw) }
	case "ends_with":
		lw := strings.ToLower(want)
		match = func(s string) bool { return strings.HasSuffix(strings.ToLower(s), lw) }
	}

	// pf::condition::key: no match on a missing key; an undefined value only
	// matches not_equals
	return func(i Item) bool {
		v, ok := i[field]
		if !ok {
			return false
		}

		s, def := scalarString(v)
		if !def {
			return op == "not_equals"
		}

		return match(s)
	}, nil
}

// jsonScalarString is the Perl string of a decoded JSON scalar
func jsonScalarString(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case bool:
		if v {
			return "1"
		}

		return "0"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
