package distribute

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	core "github.com/rudrankriyam/App-Store-Connect-CLI/internal/distribution"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

type publicationStore struct {
	delegate      core.ObjectStore
	uploadTimeout func(context.Context) (context.Context, context.CancelFunc)
}

func (store publicationStore) Ensure(ctx context.Context, object core.PutObject) (core.StoredObject, error) {
	requestCtx, cancel := store.uploadTimeout(ctx)
	defer cancel()
	return store.delegate.Ensure(requestCtx, object)
}

func (store publicationStore) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	requestCtx, cancel := store.uploadTimeout(ctx)
	defer cancel()
	return store.delegate.PresignGet(requestCtx, key, ttl)
}

// publishExecutionResult is safe to return from an in-process workflow. Exact
// bearer links remain exclusively in the protected link artifact.
type publishExecutionResult struct {
	Receipt   core.PublishReceipt `json:"receipt"`
	Recovered bool                `json:"recovered"`
}

type privatePublishVerificationRequest struct {
	BundleDir     string
	ReceiptPath   string
	LinkPath      string
	VerifyTimeout time.Duration
}

func openExistingArtifactPaths(receiptPath, linkPath string) (artifactPaths, error) {
	paths, err := anchorArtifactPaths(strings.TrimSpace(receiptPath), strings.TrimSpace(linkPath))
	if err != nil {
		return artifactPaths{}, err
	}

	var infos [2]os.FileInfo
	for index, item := range []struct {
		path  artifactPath
		label string
	}{{paths.receipt, "receipt"}, {paths.link, "sensitive link artifact"}} {
		info, found, err := inspectExistingProtectedPublishArtifact(item.path.root, item.path.relative, item.label)
		if err != nil {
			paths.close()
			return artifactPaths{}, err
		}
		if !found {
			paths.close()
			return artifactPaths{}, fmt.Errorf("%s does not exist", filepath.Join(item.path.rootPath, item.path.relative))
		}
		infos[index] = info
	}
	if os.SameFile(infos[0], infos[1]) {
		paths.close()
		return artifactPaths{}, fmt.Errorf("receipt and link paths resolve to the same physical destination")
	}
	paths.receiptExists = true
	paths.linkExists = true
	return paths, nil
}

func inspectExistingProtectedPublishArtifact(root *os.Root, name, label string) (os.FileInfo, bool, error) {
	file, err := secureopen.OpenExistingNoFollowInRoot(root, name)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if err := validateProtectedPublishArtifact(file, info, label); err != nil {
		return nil, false, err
	}
	return info, true, nil
}

func validPublishBucket(bucket string) bool {
	return core.ValidateBucket(bucket) == nil
}

func validPrivatePublishLifetime(urlTTL, downloadGrace time.Duration) bool {
	const maximumPrivateLifetime = 7 * 24 * time.Hour
	return urlTTL > 0 &&
		downloadGrace >= 0 &&
		urlTTL <= maximumPrivateLifetime &&
		downloadGrace <= maximumPrivateLifetime-urlTTL
}
