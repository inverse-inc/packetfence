package configapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/julienschmidt/httprouter"
)

var testTypes = &TypedSchemas{Field: "type", Types: map[string]*Schema{
	"a": {Fields: []Field{{Name: "id", Type: "string", Required: true}, {Name: "type", Type: "string", Required: true}, {Name: "x", Type: "string"}}},
	"b": {Fields: []Field{{Name: "id", Type: "string", Required: true}, {Name: "type", Type: "string", Required: true}, {Name: "y", Type: "integer", Integer: true, Actions: IntegerActions()}}},
}}

func TestTypedSchemasLookup(t *testing.T) {
	tests := []struct {
		item    configstore.Item
		schema  *Schema
		message string
	}{
		{configstore.Item{"type": "a"}, testTypes.Types["a"], ""},
		{configstore.Item{"type": "b"}, testTypes.Types["b"], ""},
		{nil, nil, "Unable to validate: 'type field is required'"},
		{configstore.Item{}, nil, "Unable to validate: 'type field is required'"},
		{configstore.Item{"type": nil}, nil, "Unable to validate: 'type field is required'"},
		{configstore.Item{"type": ""}, nil, "Unable to validate: 'type field is invalid '''"},
		{configstore.Item{"type": "nope"}, nil, "Unable to validate: 'type field is invalid 'nope''"},
	}

	for _, tt := range tests {
		s, msg := testTypes.Lookup(tt.item)
		if s != tt.schema || msg != tt.message {
			t.Errorf("%v: got %p %q, want %p %q", tt.item, s, msg, tt.schema, tt.message)
		}
	}
}

func newTypedEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "typed.conf")
	if err := os.WriteFile(file, []byte(content), 0664); err != nil {
		t.Fatal(err)
	}

	env := &testEnv{t: t, syncer: &fakeSyncer{}, router: httprouter.New()}
	env.res = &Resource{
		Name:       "Typed",
		Collection: "/api/v1/config/typeds",
		Item:       "/api/v1/config/typed",
		Store: &configstore.Store{
			File: file, LockDir: dir, LockTimeout: 200 * time.Millisecond,
			ConfigVersionFile: filepath.Join(dir, "config_version"), Syncer: env.syncer,
		},
		Types: testTypes,
	}
	env.res.AddToRouter(env.router)
	return env
}

func TestTypedResource(t *testing.T) {
	env := newTypedEnv(t, "[one]\ntype=a\nx=1\n[two]\ntype=b\ny=2\n[bad]\ntype=nope\n")
	_, out, _ := env.do("GET", "/api/v1/config/typeds", "")
	assertJSON(t, out, `{"items":[
		{"id":"one","type":"a","x":"1","not_deletable":false,"not_sortable":false},
		{"id":"two","type":"b","y":2,"not_deletable":false,"not_sortable":false},
		null
	],"prevCursor":0,"total_count":3,"status":200}`)

	code, out, _ := env.do("GET", "/api/v1/config/typed/bad", "")
	if code != 500 {
		t.Errorf("GET of an item without schema %d", code)
	}

	assertJSON(t, out, `{"message":"Unknown error getting item","errors":[],"status":500}`)

	code, out, _ = env.do("POST", "/api/v1/config/typeds", `{"id":"three","type":"nope"}`)
	if code != 422 {
		t.Errorf("create %d", code)
	}

	assertJSON(t, out, `{"message":"Unable to validate: 'type field is invalid 'nope''","status":422}`)

	// each item is validated with the schema of its type
	_, out, _ = env.do("PATCH", "/api/v1/config/typeds/bulk_update", `{"items":[{"id":"one","x":"9"},{"id":"two","y":"z"},{"id":"one","type":"nope"}]}`)
	assertJSON(t, out, `{"items":[
		{"index":0,"id":"one","status":200},
		{"index":1,"id":"two","status":422,"message":"Unable to validate","errors":[{"field":"y","message":"Value must be an integer"}]},
		{"index":2,"id":"one","status":422,"message":"Unable to validate: 'type field is invalid 'nope''"}
	],"status":200}`)

	_, out, _ = env.do("OPTIONS", "/api/v1/config/typeds?type=b", "")
	assertJSON(t, out, `{"meta":{
		"id":{"default":null,"implied":null,"placeholder":null,"required":true,"type":"string"},
		"type":{"default":null,"implied":null,"placeholder":null,"required":true,"type":"string"},
		"y":{"default":null,"implied":null,"placeholder":null,"required":false,"type":"integer"}
	},"status":200}`)

	for _, q := range []string{"", "?type=", "?type=nope"} {
		_, out, _ = env.do("OPTIONS", "/api/v1/config/typeds"+q, "")
		assertJSON(t, out, `{"meta":{"type":{"allow_custom":false,"allowed":[{"text":"a","value":"a"},{"text":"b","value":"b"}],"type":"string"}},"status":200}`)
	}

	// as in Perl, the item without schema cannot give its type
	code, out, _ = env.do("OPTIONS", "/api/v1/config/typed/bad", "")
	if code != 422 {
		t.Errorf("OPTIONS of an item without schema %d", code)
	}

	assertJSON(t, out, `{"message":"Unable to validate: 'type field is required'","errors":[],"status":422}`)
}

// a SchemaFor hook replaces the schema of the resource
type schemaForHooks struct {
	BaseHooks
}

func (schemaForHooks) SchemaFor(ctx context.Context, ss *configstore.Session, item configstore.Item) (*Schema, string) {
	if item["id"] == "two" {
		return nil, "Invalid requests"
	}

	return testTypes.Types["a"], ""
}

func TestSchemaForHook(t *testing.T) {
	env := newTypedEnv(t, "[one]\ntype=a\nx=1\n[two]\ntype=b\ny=2\n")
	env.res.Types = nil
	env.res.Hooks = schemaForHooks{}
	_, out, _ := env.do("GET", "/api/v1/config/typed/one", "")
	assertJSON(t, out, `{"item":{"id":"one","type":"a","x":"1","not_deletable":false,"not_sortable":false},"status":200}`)

	code, out, _ := env.do("PUT", "/api/v1/config/typed/two", `{"type":"b"}`)
	if code != 422 {
		t.Errorf("PUT %d", code)
	}

	assertJSON(t, out, `{"message":"Invalid requests","status":422}`)
}
