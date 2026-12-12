package asctest

import (
	"crypto/md5"
	"fmt"
	"os"
	"testing"
)

func FileMD5(t testing.TB, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read screenshot fixture: %v", err)
		return ""
	}
	return fmt.Sprintf("%x", md5.Sum(data))
}

func CompletedScreenshot(t testing.TB, id, path string) string {
	t.Helper()
	return fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, id, FileMD5(t, path))
}
