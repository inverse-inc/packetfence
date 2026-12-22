package configapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/config/pfcrypt"
	"github.com/inverse-inc/packetfence/go/configstore"
)

// rapid7Lists are the Rapid7 fields update_fields of
// pfappserver::Form::Config::Scan::Rapid7 fills from the Rapid7 API, with
// the path of their list (pf::scan::rapid7 listScanEngines,
// listScanTemplates, listSites)
var rapid7Lists = []struct{ field, path string }{
	{"engine_id", "scan_engines"},
	{"template_id", "scan_templates"},
	{"site_id", "sites?size=1000"},
}

// rapid7Client is the HTTP client of the Rapid7 API, its transport set by
// the scan engine (verify_hostname). Tests replace it.
var rapid7Client = func(verifyHostname bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: !verifyHostname}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

// rapid7Options are the options of the Rapid7 fields of a scan engine: nil
// for a field when its list cannot be read. noScan is a scan engine that is
// not configured (a create).
type rapid7Options struct {
	noScan bool
	lists  map[string][]Option
}

// rapid7Schema is the schema of a Rapid7 scan engine with its update_fields:
// the options of engine_id, template_id and site_id are the lists of the
// Rapid7 API of the configured scan engine (item id). Without a configured
// engine, or when its list cannot be read, the field is disabled (not
// validated, its stored value kept) and its option is the empty one. The
// API is called once, when the options or the validation need it (not to
// format an item).
func rapid7Schema(ctx context.Context, s *Schema, ss *configstore.Session, item configstore.Item) *Schema {
	id, _ := item["id"].(string)
	var stored configstore.Item
	if id != "" {
		stored = ss.ReadRaw(id, "id")
	}

	fetch := sync.OnceValue(func() rapid7Options {
		// pf::factory::scan->new dies (an undef scan) without a configured
		// engine of a type
		if stored == nil || stored["type"] != "rapid7" {
			return rapid7Options{noScan: true}
		}

		return rapid7Fetch(ctx, stored)
	})

	out := *s
	out.Fields = make([]Field, len(s.Fields))
	copy(out.Fields, s.Fields)
	for i := range out.Fields {
		f := &out.Fields[i]
		for _, l := range rapid7Lists {
			if f.Name != l.field {
				continue
			}

			name := l.field
			if id == "" {
				// the OPTIONS of the collection: the form is not processed,
				// update_fields does not run
				f.Options = StaticOptions()
				f.Disabled = func() bool { return true }
				continue
			}

			f.Options = func() []Option {
				o := fetch()
				if o.noScan {
					return []Option{{}}
				}

				if list := o.lists[name]; list != nil {
					return list
				}

				// the value of the request, undef for the OPTIONS
				return []Option{{Extra: map[string]any{"value": nil}}}
			}
			f.Disabled = func() bool {
				o := fetch()
				return o.noScan || o.lists[name] == nil
			}
		}
	}

	return &out
}

// rapid7Fetch reads the lists of the Rapid7 API of a scan engine
func rapid7Fetch(ctx context.Context, scan configstore.Item) rapid7Options {
	str := func(k string) string { s, _ := scan[k].(string); return s }
	password := str("password")
	if plain, err := pfcrypt.PfDecrypt(password); err == nil {
		password = string(plain)
	}

	// isdisabled: verify unless disabled
	verify := !isDisabledValue(str("verify_hostname"))
	client := rapid7Client(verify)
	base := "https://" + net.JoinHostPort(str("host"), str("port")) + "/api/3/"

	options := rapid7Options{lists: map[string][]Option{}}
	for _, l := range rapid7Lists {
		list, err := rapid7List(ctx, client, base+l.path, str("username"), password)
		if err != nil {
			log.LoggerWContext(ctx).Warn("Rapid7 API request on " + base + l.path + " failed: " + err.Error())
			continue
		}

		options.lists[l.field] = list
	}

	return options
}

var disabledValueRe = regexp.MustCompile(`(?i)^\s*(n|no|false|disabled|0|off)\s*$`)

// isDisabledValue is isdisabled of pf::util
func isDisabledValue(s string) bool {
	return disabledValueRe.MatchString(s)
}

// rapid7Error is a failed request of the Rapid7 API
type rapid7Error string

func (e rapid7Error) Error() string { return string(e) }

// rapid7List reads the resources of a list of the Rapid7 API, as options:
// their name the label, their id the value
func rapid7List(ctx context.Context, client *http.Client, url, username, password string) ([]Option, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	req.SetBasicAuth(username, password)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, rapid7Error(resp.Status)
	}

	var body struct {
		Resources []struct {
			ID   json.RawMessage `json:"id"`
			Name any             `json:"name"`
		} `json:"resources"`
	}

	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&body); err != nil {
		return nil, err
	}

	options := []Option{}
	for _, r := range body.Resources {
		// the id as Perl decodes it: a number stays a number in the OPTIONS
		var id any
		d := json.NewDecoder(bytes.NewReader(r.ID))
		d.UseNumber()
		if err := d.Decode(&id); err != nil {
			id = nil
		}

		label, _ := r.Name.(string)
		value := ""
		switch v := id.(type) {
		case string:
			value = v
		case json.Number:
			value = v.String()
		}

		options = append(options, Option{Value: value, Label: label, Extra: map[string]any{"value": id}})
	}

	return options, nil
}
