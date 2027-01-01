package cloudkit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// applyAssetFiles points each asset file of the records at its path: a
// records-file path relative to the records file, and --asset FIELD=PATH
// relative to the working directory, which needs exactly one record.
func applyAssetFiles(records []cloudkitcore.InputRecord, recordsFile string, assetFlags []string) error {
	dir := filepath.Dir(recordsFile)
	for _, record := range records {
		for field, raw := range record.Fields {
			path, ok := cloudkitcore.AssetFilePath(raw)
			if !ok {
				continue
			}
			if !filepath.IsLocal(path) {
				return fmt.Errorf("record %q field %q: asset file %q must stay inside the records file's directory; pass a file elsewhere with --asset %s=PATH", record.RecordName, field, path, field)
			}
			var value map[string]any
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			value["file"] = filepath.Join(dir, path)
			encoded, err := json.Marshal(value)
			if err != nil {
				return err
			}
			record.Fields[field] = encoded
		}
	}
	if len(assetFlags) == 0 {
		return nil
	}
	if len(records) != 1 {
		return fmt.Errorf("--asset needs a records file with exactly one record, found %d; set {\"type\": \"ASSETID\", \"file\": PATH} on each record's field instead", len(records))
	}
	for _, flagValue := range assetFlags {
		field, path, ok := strings.Cut(flagValue, "=")
		field, path = strings.TrimSpace(field), strings.TrimSpace(path)
		if !ok || field == "" || path == "" {
			return fmt.Errorf("--asset must be FIELD=PATH, got %q", flagValue)
		}
		encoded, err := json.Marshal(map[string]string{"type": "ASSETID", "file": path})
		if err != nil {
			return err
		}
		if records[0].Fields == nil {
			records[0].Fields = map[string]json.RawMessage{}
		}
		records[0].Fields[field] = encoded
	}
	return nil
}

// checkAssetFiles opens every asset file of the records once, so a missing,
// unreadable or oversized file fails before any request. Apple refuses asset
// uploads to the private and shared databases without the encryption keys
// only CloudKit on a device holds.
func checkAssetFiles(records []cloudkitcore.InputRecord, database string) error {
	for _, record := range records {
		for field, raw := range record.Fields {
			path, ok := cloudkitcore.AssetFilePath(raw)
			if !ok {
				continue
			}
			if database != cloudkitcore.DatabasePublic {
				return fmt.Errorf("record %q field %q: asc uploads assets only to the public database; CloudKit encrypts %s database assets with keys only a device has, so upload them from the app", record.RecordName, field, database)
			}
			file, _, err := openAssetFile(path)
			if err != nil {
				return fmt.Errorf("record %q field %q: %w", record.RecordName, field, err)
			}
			_ = file.Close()
		}
	}
	return nil
}

// openError describes a failed open of the local file at path, naming a
// missing file plainly instead of with the system call rootfs made.
func openError(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: no such file", path)
	}
	return fmt.Errorf("%q: %w", path, err)
}

// openAssetFile opens a regular asset file through rootfs and returns its size.
func openAssetFile(path string) (io.ReadCloser, int64, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("open asset file %w", openError(path, err))
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, 0, fmt.Errorf("asset file %q must be a regular file", path)
	}
	if info.Size() > cloudkitcore.MaxAssetBytes {
		_ = file.Close()
		return nil, 0, fmt.Errorf("asset file %q is %d bytes; CloudKit assets from asc are limited to %d bytes (250 MB)", path, info.Size(), cloudkitcore.MaxAssetBytes)
	}
	return file, info.Size(), nil
}

// downloadAssets saves every asset of records to dir/<recordName>/<field><ext>
// and lists the saved paths on stderr. An existing file is kept unless
// overwrite is set.
func downloadAssets(ctx context.Context, d *shared.Deps, records []json.RawMessage, dir string, overwrite bool) error {
	assets, err := cloudkitcore.RecordAssets(records)
	if err != nil {
		return err
	}
	sort.Slice(assets, func(i, j int) bool {
		return assets[i].RecordName+"/"+assets[i].Field < assets[j].RecordName+"/"+assets[j].Field
	})
	if len(assets) == 0 {
		fmt.Fprintln(d.IO.ErrOut, "No assets to download.")
		return nil
	}
	root, err := rootfs.New(dir)
	if err != nil {
		return fmt.Errorf("--download-assets: %w", err)
	}
	defer func() { _ = root.Close() }()
	var errs []error
	saved := map[string]os.FileInfo{}
	for _, asset := range assets {
		path, err := downloadAsset(ctx, d, root, asset, overwrite, saved)
		if err != nil {
			errs = append(errs, fmt.Errorf("record %q field %q: %w", asset.RecordName, asset.Field, err))
			continue
		}
		fmt.Fprintf(d.IO.ErrOut, "Saved %s\n", shared.SanitizeTerminal(path))
	}
	return errors.Join(errs...)
}

// downloadAsset saves one asset and adds its file to saved, the files of this
// run by path. On volumes that ignore case, records such as Note and note
// share a file, and the second must not replace the first.
func downloadAsset(ctx context.Context, d *shared.Deps, root rootfs.Root, asset cloudkitcore.RecordAsset, overwrite bool, saved map[string]os.FileInfo) (string, error) {
	for _, part := range []string{asset.RecordName, asset.Field} {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) || asc.HasInterpretedTerminalSequence(part) {
			return "", fmt.Errorf("cannot save to a file named %q", part)
		}
	}
	resp, err := cloudkitcore.DownloadAsset(ctx, d.HTTPTransport(), asset.DownloadURL)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body := bufio.NewReader(resp.Body)
	name := filepath.Join(asset.RecordName, asset.Field+assetExtension(resp.Header.Get("Content-Type"), body))
	path := filepath.Join(root.Path(), name)
	existing, err := statAsset(root, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil {
		for other, info := range saved {
			if other != path && os.SameFile(info, existing) {
				return "", fmt.Errorf("on this volume %s is the same file as %s, which was just saved; download this record on its own into another folder", shared.SanitizeTerminal(path), shared.SanitizeTerminal(other))
			}
		}
	}
	if overwrite {
		_, err = root.WriteFrom(name, body, 0o644)
	} else {
		_, err = root.CreateNewFrom(name, body, 0o644)
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%s already exists; pass --overwrite to replace it", shared.SanitizeTerminal(path))
		}
	}
	if err != nil {
		return "", err
	}
	if saved[path], err = statAsset(root, name); err != nil {
		delete(saved, path)
		return "", fmt.Errorf("check the saved file: %w", err)
	}
	return path, nil
}

func statAsset(root rootfs.Root, name string) (os.FileInfo, error) {
	opened, err := root.OpenRoot()
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	return opened.Lstat(name)
}

// assetExtension picks a file extension from the Content-Type, or from the
// first bytes when the CDN answers with a generic type.
func assetExtension(contentType string, body *bufio.Reader) string {
	media, _, _ := mime.ParseMediaType(contentType)
	if media == "" || media == "application/octet-stream" || media == "binary/octet-stream" {
		head, _ := body.Peek(512)
		media, _, _ = mime.ParseMediaType(http.DetectContentType(head))
	}
	if media == "application/octet-stream" || media == "text/plain" {
		return ""
	}
	exts, _ := mime.ExtensionsByType(media)
	if slices.Contains(exts, ".jpg") {
		return ".jpg"
	}
	if len(exts) == 0 {
		return ""
	}
	return exts[0]
}

type downloadFlags struct {
	dir       *string
	overwrite *bool
}

func bindDownloadFlags(fs *flag.FlagSet) downloadFlags {
	return downloadFlags{
		dir:       fs.String("download-assets", "", "Save each asset field to DIR/<recordName>/<field><ext>"),
		overwrite: fs.Bool("overwrite", false, "Replace asset files that already exist in --download-assets"),
	}
}

func (f downloadFlags) check(d *shared.Deps) error {
	if *f.overwrite && strings.TrimSpace(*f.dir) == "" {
		return d.UsageError("--overwrite needs --download-assets")
	}
	return nil
}

func (f downloadFlags) save(ctx context.Context, d *shared.Deps, records []json.RawMessage) error {
	if dir := strings.TrimSpace(*f.dir); dir != "" {
		return downloadAssets(ctx, d, records, dir, *f.overwrite)
	}
	return nil
}
