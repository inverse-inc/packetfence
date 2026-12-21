package configapi

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/cluster"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/file_paths"
	"github.com/inverse-inc/packetfence/go/jsonrpc2"
)

// Upload makes a pfappserver PathUpload field: the value sent is the content
// of a file, base64 encoded. It is written to
// <UploadsDir>/<Namespace>/<id>_<field><Suffix> (the spaces of the id
// replaced by _), and the value of the field is that path. Without a value
// the stored one is kept. The field is never shown (writeonly).
type Upload struct {
	// Namespace is the upload_namespace, the directory of the files
	Namespace string
	// Suffix is the config_prefix, the extension of the file (.crt)
	Suffix string
}

// UploadsDir is $conf_uploads
var UploadsDir = file_paths.CONF_UPLOADS

// syncUploadedFile pushes an uploaded file to the cluster members
// (pf::cluster::sync_files)
var syncUploadedFile = syncFileToCluster

var spacesRe = regexp.MustCompile(`\s+`)

// validateUpload validates the input of a PathUpload field: it writes the
// file of a value
func (f *Field) validateUpload(raw any, exists bool, id any, errs *errorList) (any, bool) {
	input, kind := "", inputUndef
	if exists {
		input, kind = toInput(raw)
	}

	if kind == inputMultiple {
		errs.add(f.Name, "Field must contain a single value")
		return nil, false
	}

	input = strings.TrimSpace(input)
	if input == "" {
		if f.Required {
			errs.add(f.Name, f.requiredMessage())
		}

		// noupdate: the stored file is kept
		return nil, false
	}

	idValue, _ := toInput(id)
	name := spacesRe.ReplaceAllString(strings.TrimSpace(idValue), "_") + "_" + f.Name + f.Upload.Suffix
	file := filepath.Join(UploadsDir, f.Upload.Namespace, name)
	ctx := context.Background()
	if err := configstore.SafeFileUpdate(ctx, file, decodeBase64(input)); err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("cannot save contents to %s: %s", file, err))
		errs.add(f.Name, "cannot save contents to "+file)
		return nil, false
	}

	if err := syncUploadedFile(ctx, file); err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Error syncing file %s: %s", file, err))
	}

	// TODO: commit the file to the git storage when it is enabled
	return file, true
}

// decodeBase64 is decode_base64 of MIME::Base64: the characters out of the
// base64 alphabet are ignored, the decoding stops at the first =
func decodeBase64(s string) []byte {
	var b strings.Builder
	for _, c := range s {
		if c == '=' {
			break
		}

		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' {
			b.WriteRune(c)
		}
	}

	clean := b.String()
	if len(clean)%4 == 1 {
		// a lone character has no byte
		clean = clean[:len(clean)-1]
	}

	out, _ := base64.RawStdEncoding.DecodeString(clean)
	return out
}

// syncFileToCluster is pf::cluster::sync_files for one file: the other
// members of the cluster download it (distant_download_configfile)
func syncFileToCluster(ctx context.Context, file string) error {
	servers, clustered := cluster.EnabledServers(ctx)
	if !clustered {
		return nil
	}

	hostname, _ := os.Hostname()
	from := ""
	for _, s := range servers {
		if s.Host == hostname {
			from = s.ManagementIp
		}
	}

	var failed []string
	client := jsonrpc2.NewClientFromConfig(ctx)
	client.Proto = "https"
	for _, s := range servers {
		if s.Host == hostname {
			continue
		}

		client.Host = s.ManagementIp
		if _, err := client.Call(ctx, "distant_download_configfile", []any{"conf_file", file, "from", from}); err != nil {
			log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to call distant_download_configfile on %s: %s", s.Host, err))
			failed = append(failed, s.Host)
		}
	}

	if len(failed) > 0 {
		return fmt.Errorf("the members %s failed", strings.Join(failed, ", "))
	}

	return nil
}
