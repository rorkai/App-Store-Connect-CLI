package web

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// webDownloadDestination anchors a downloaded file at the operator-selected
// output directory (or the working directory when the path is inside it) so
// every component below the root is validated before writing.
type webDownloadDestination struct {
	root       rootfs.Root
	name       string
	flagName   string
	existsHint string
}

func newWebDownloadDestination(d *shared.Deps, outPath, flagName, existsHint string) (webDownloadDestination, error) {
	if outPath == "" {
		return webDownloadDestination{}, errors.New("path is empty")
	}
	if os.IsPathSeparator(outPath[len(outPath)-1]) {
		return webDownloadDestination{}, fmt.Errorf("%q ends with a path separator", outPath)
	}
	base := filepath.Base(outPath)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return webDownloadDestination{}, fmt.Errorf("%q has no file name", outPath)
	}
	if err := rootfs.ValidateRelative(base); err != nil {
		return webDownloadDestination{}, err
	}
	root, prefix, err := newDownloadRootWith(d, filepath.Dir(outPath))
	if err != nil {
		return webDownloadDestination{}, err
	}
	return webDownloadDestination{
		root:       root,
		name:       filepath.Join(prefix, base),
		flagName:   flagName,
		existsHint: existsHint,
	}, nil
}

func (d webDownloadDestination) classifyError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		if d.existsHint != "" {
			err = fmt.Errorf("%w; %s", err, d.existsHint)
		}
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, d.flagName)
	}
	return shared.ClassifyLocalFileError(err, d.flagName, "")
}

func (d webDownloadDestination) check(overwrite bool) error {
	if overwrite {
		return d.classifyError(d.root.CheckWriteFile(d.name))
	}
	return d.classifyError(d.root.CheckCreateNewFile(d.name))
}

func (d webDownloadDestination) writeBytes(body []byte, overwrite bool) error {
	if overwrite {
		return d.classifyError(d.root.WriteFile(d.name, body, 0o600))
	}
	return d.classifyError(d.root.CreateNewFileAtomic(d.name, body, 0o600))
}

func (d webDownloadDestination) writeFrom(reader io.Reader) (int64, error) {
	n, err := d.root.CreateNewFrom(d.name, reader, 0o600)
	if err != nil {
		return n, d.classifyError(err)
	}
	return n, nil
}

func (d webDownloadDestination) close() {
	_ = d.root.Close()
}
