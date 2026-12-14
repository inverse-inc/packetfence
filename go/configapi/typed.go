package configapi

import (
	"context"
	"fmt"
	"sort"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// TypedSchemas are the schemas of a resource with a schema per type of item,
// pf::UnifiedApi::Controller::Config::Subtype: the type field of an item
// chooses its schema (type_lookup)
type TypedSchemas struct {
	// Field is the field of the type, "type"
	Field string
	Types map[string]*Schema
}

// Lookup is the form method of Subtype: the schema of the type of the item,
// or the message of the 422
func (t *TypedSchemas) Lookup(item configstore.Item) (*Schema, string) {
	v := item[t.Field]
	if v == nil {
		return nil, "Unable to validate: 'type field is required'"
	}

	name, ok := v.(string)
	if !ok {
		name, _ = toInput(v)
	}

	if s := t.Types[name]; s != nil {
		return s, ""
	}

	return nil, fmt.Sprintf("Unable to validate: 'type field is invalid '%s''", name)
}

// optionsWithNoType is options_with_no_type: the OPTIONS without a valid
// type list the types
func (t *TypedSchemas) optionsWithNoType() map[string]any {
	names := make([]string, 0, len(t.Types))
	for name := range t.Types {
		names = append(names, name)
	}

	sort.Strings(names)
	allowed := make([]map[string]string, 0, len(names))
	for _, name := range names {
		allowed = append(allowed, map[string]string{"value": name, "text": name})
	}

	return map[string]any{"meta": map[string]any{
		t.Field: map[string]any{"allowed": allowed, "type": "string", "allow_custom": false},
	}}
}

// schemaFor is the schema of an item: the SchemaFor hook, then the type of
// the item for a typed resource, else the schema of the resource. A message
// is a 422.
func (res *Resource) schemaFor(ctx context.Context, ss *configstore.Session, item configstore.Item) (*Schema, string) {
	if s, msg := res.hooks().SchemaFor(ctx, ss, item); s != nil || msg != "" {
		return s, msg
	}

	if res.Types != nil {
		return res.Types.Lookup(item)
	}

	return res.Schema, ""
}
