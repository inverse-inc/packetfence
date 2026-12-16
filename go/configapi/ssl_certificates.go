package configapi

import (
	"strings"

	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
	"gorm.io/gorm"
)

// SSLCertificateSchema is pfappserver::Form::Config::SSLCertificate
var SSLCertificateSchema = &Schema{
	Fields: []Field{
		{
			Name: "id", Label: "SSL Profile Name", Type: "string", Required: true,
			RequiredMessage: "Please specify the profile name.",
		},
		{Name: "cert", Type: "string", Required: true},
		{Name: "key", Type: "string", Required: true},
		{Name: "intermediate", Type: "string", Required: true},
		{Name: "ca", Type: "string"},
		{Name: "private_key_password", Label: "Private Key Password", Type: "string"},
	},
}

// sslCertificateLines are the parameters that can be here-docs
// (pf::ConfigStore::SSLCertificate::_fields_expanded)
var sslCertificateLines = []string{"cert", "key", "ca", "intermediate"}

// joinLines is pf::ConfigStore::SSLCertificate::cleanupAfterRead: the lines
// of a here-doc joined with "\n"
func joinLines(id string, item configstore.Item) {
	for _, f := range sslCertificateLines {
		if v, ok := item[f].([]string); ok {
			item[f] = strings.Join(v, "\n")
		}
	}
}

type sslCertificateHooks struct {
	BaseHooks
}

// ItemShown hides the profile of the RADIUS server from the list
func (sslCertificateHooks) ItemShown(item configstore.Item) bool {
	return item["id"] != "radius"
}

// FieldsToMask adds the private key and its password, Perl only masks
// password
func (sslCertificateHooks) FieldsToMask() []string {
	return []string{"password", "key", "private_key_password"}
}

// NewSSLCertificates is pf::UnifiedApi::Controller::Config::SSLCertificates
// and pf::ConfigStore::SSLCertificate
func NewSSLCertificates(db **gorm.DB) *Resource {
	res := &Resource{
		Name:       "SSLCertificates",
		Collection: "/api/v1/config/ssl_certificates",
		Item:       "/api/v1/config/ssl_certificate",
		Store: &configstore.Store{
			File:              file_paths.SSL_CONFIG_FILE,
			ImportFile:        file_paths.SSL_DEFAULT_CONFIG_FILE,
			PfconfigNamespace: "config::Ssl",
			CleanupAfterRead:  joinLines,
		},
		Schema: SSLCertificateSchema,
		Hooks:  sslCertificateHooks{},
	}

	if db != nil {
		res.Audit = GormAuditor(db)
	}

	return res
}
