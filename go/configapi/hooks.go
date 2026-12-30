package configapi

import (
	"context"
	"net/http"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// Hooks are the methods a Perl config controller overrides to change the
// standard actions. A resource embeds BaseHooks and overrides what it needs.
//
// The hooks are called where the Perl controller calls them: the bulk
// actions (bulk_update, bulk_delete, bulk_import) call no post hook and no
// CanDelete.
type Hooks interface {
	// SchemaFor is form and form_parameters: the schema of an item, or the
	// message of a 422 when there is none. nil and no message is the schema
	// of the resource (Resource.Types or Resource.Schema). The item is nil
	// when it is not known.
	SchemaFor(ctx context.Context, ss *configstore.Session, item configstore.Item) (schema *Schema, message string)
	// CanDelete is can_delete, checked by DELETE on an item after the item is
	// found: an error status refuses the delete with the message
	CanDelete(ctx context.Context, ss *configstore.Session, id string) (status int, message string)
	// ItemShown is item_shown: false hides a formatted item from list and
	// search (not the raw ones). The total_count is unchanged, as in Perl.
	ItemShown(item configstore.Item) bool
	// ExtraItems are the items cleanup_items adds before the formatted items
	// of list and search (not the raw ones), as they are. The total_count is
	// unchanged, as in Perl.
	ExtraItems() []configstore.Item
	// FieldsToMask is fields_to_mask: the fields masked in the audit log
	// request, in the body and in its items
	FieldsToMask() []string

	// GetJSON is an override of get_json: it changes the decoded request of
	// a create, an update (PATCH) or a replace (PUT), before anything else.
	// ItemID(ctx) is the id of the item of the route, "" for a create.
	GetJSON(ctx context.Context, item configstore.Item)

	// CleanupItemForGet is cleanupItemForGet, the formatted item of a GET
	CleanupItemForGet(item configstore.Item) configstore.Item
	// CleanupItemForList changes a formatted item of a list or a search,
	// before ItemShown (ex: a field the cached form of Perl leaves out)
	CleanupItemForList(item map[string]any)
	// CleanupItemForCreate is cleanupItemForCreate, the request of a create
	// before its validation
	CleanupItemForCreate(item configstore.Item) configstore.Item
	// CleanupItemForValidate is cleanupItemForValidate, called before every
	// validation: create, update, replace, bulk_update and bulk_import
	CleanupItemForValidate(item configstore.Item) configstore.Item
	// CleanupItemForReplace is cleanupItemForReplace, the request of a PUT
	// (with its id) before its validation
	CleanupItemForReplace(item configstore.Item) configstore.Item
	// CleanupItemForUpdate is cleanupItemForUpdate: old is the formatted
	// stored item, value the validated values to write (changed in place),
	// patch the request
	CleanupItemForUpdate(old, value, patch configstore.Item)
	// CleanupItemForBulkUpdate is cleanupItemForBulkUpdate: old is the stored
	// item, value the validated values to write (changed in place), item the
	// stored item merged with the request
	CleanupItemForBulkUpdate(old, value, item configstore.Item)

	// PreRemove is pre_remove, before the delete of an item, old is the
	// stored item
	PreRemove(ctx context.Context, id string, old configstore.Item)
	// PostCreate is post_create, after the commit: old is the item stored
	// under the requested id before the create, nil when there was none
	PostCreate(ctx context.Context, id string, old configstore.Item)
	// PostUpdate is post_update, after the commit: old is the formatted item
	// before a PATCH, nil for a PUT (Perl passes no old item)
	PostUpdate(ctx context.Context, id string, old configstore.Item)
	// PostRemove is post_remove, after the commit, old is the stored item
	PostRemove(ctx context.Context, id string, old configstore.Item)
}

// BaseHooks are the default hooks of pf::UnifiedApi::Controller::Config:
// they change nothing
type BaseHooks struct{}

var _ Hooks = BaseHooks{}

func (BaseHooks) SchemaFor(ctx context.Context, ss *configstore.Session, item configstore.Item) (*Schema, string) {
	return nil, ""
}

func (BaseHooks) GetJSON(ctx context.Context, item configstore.Item) {}

func (BaseHooks) CanDelete(ctx context.Context, ss *configstore.Session, id string) (int, string) {
	return 200, ""
}

func (BaseHooks) ItemShown(item configstore.Item) bool { return true }

func (BaseHooks) ExtraItems() []configstore.Item { return nil }

func (BaseHooks) FieldsToMask() []string { return []string{"password"} }

func (BaseHooks) CleanupItemForGet(item configstore.Item) configstore.Item { return item }

func (BaseHooks) CleanupItemForList(item map[string]any) {}

func (BaseHooks) CleanupItemForCreate(item configstore.Item) configstore.Item { return item }

func (BaseHooks) CleanupItemForValidate(item configstore.Item) configstore.Item { return item }

func (BaseHooks) CleanupItemForReplace(item configstore.Item) configstore.Item { return item }

func (BaseHooks) CleanupItemForUpdate(old, value, patch configstore.Item) {}

func (BaseHooks) CleanupItemForBulkUpdate(old, value, item configstore.Item) {}

func (BaseHooks) PreRemove(ctx context.Context, id string, old configstore.Item) {}

func (BaseHooks) PostCreate(ctx context.Context, id string, old configstore.Item) {}

func (BaseHooks) PostUpdate(ctx context.Context, id string, old configstore.Item) {}

func (BaseHooks) PostRemove(ctx context.Context, id string, old configstore.Item) {}

// hooks returns the hooks of the resource, BaseHooks when none is set
func (res *Resource) hooks() Hooks {
	if res.Hooks == nil {
		return BaseHooks{}
	}

	return res.Hooks
}

// validate is validate_item: CleanupItemForValidate then the schema of the
// item. A message is a 422 without the errors of the fields: the item has no
// schema.
func (res *Resource) validate(ctx context.Context, ss *configstore.Session, item configstore.Item) (configstore.Item, []FieldError, string) {
	value, errs, msg, _ := res.validateWithSchema(ctx, ss, item)
	return value, errs, msg
}

// validateWithSchema is validate, with the schema of the item
func (res *Resource) validateWithSchema(ctx context.Context, ss *configstore.Session, item configstore.Item) (configstore.Item, []FieldError, string, *Schema) {
	item = res.hooks().CleanupItemForValidate(item)
	schema, msg := res.schemaFor(ctx, ss, item)
	if msg != "" {
		return nil, nil, msg, nil
	}

	value, errs := schema.Validate(item)
	return value, errs, "", schema
}

// renderInvalid renders the result of a failed validate
func renderInvalid(w http.ResponseWriter, errs []FieldError, message string) {
	if message != "" {
		render(w, http.StatusUnprocessableEntity, map[string]any{"message": message})
		return
	}

	renderValidationErrors(w, errs)
}

type itemIDKey struct{}

// ItemID is the id of the item of the route (the stash of the primary key
// of the Perl controller), "" on a collection route
func ItemID(ctx context.Context) string {
	id, _ := ctx.Value(itemIDKey{}).(string)
	return id
}
