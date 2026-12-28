package asc

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func TestImageUploadsFailWhenCommittedDeliveryFailed(t *testing.T) {
	tests := []struct {
		name   string
		upload func(*Client, string) error
	}{
		{"leaderboard", func(c *Client, file string) error {
			_, err := c.UploadGameCenterLeaderboardImage(context.Background(), "loc-1", file)
			return err
		}},
		{"achievement", func(c *Client, file string) error {
			_, err := c.UploadGameCenterAchievementImage(context.Background(), "loc-1", file)
			return err
		}},
		{"leaderboard set", func(c *Client, file string) error {
			_, err := c.UploadGameCenterLeaderboardSetImage(context.Background(), "loc-1", file)
			return err
		}},
		{"achievement v2", func(c *Client, file string) error {
			_, err := c.UploadGameCenterAchievementImageV2(context.Background(), "loc-1", file)
			return err
		}},
		{"leaderboard v2", func(c *Client, file string) error {
			_, err := c.UploadGameCenterLeaderboardImageV2(context.Background(), "loc-1", file)
			return err
		}},
		{"leaderboard set v2", func(c *Client, file string) error {
			_, err := c.UploadGameCenterLeaderboardSetImageV2(context.Background(), "loc-1", file)
			return err
		}},
		{"activity", func(c *Client, file string) error {
			_, err := c.UploadGameCenterActivityImage(context.Background(), "loc-1", "", file)
			return err
		}},
		{"challenge", func(c *Client, file string) error {
			_, err := c.UploadGameCenterChallengeImage(context.Background(), "loc-1", "", file)
			return err
		}},
		{"app clip header", func(c *Client, file string) error {
			_, err := c.UploadAppClipHeaderImage(context.Background(), "loc-1", file)
			return err
		}},
		{"app clip advanced experience", func(c *Client, file string) error {
			_, err := c.UploadAppClipAdvancedExperienceImage(context.Background(), file)
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "image.png")
			if err := os.WriteFile(filePath, []byte("image"), 0o600); err != nil {
				t.Fatalf("write file: %v", err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			client := newUploadTestClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.Method {
				case http.MethodPost:
					body := fmt.Sprintf(`{"data":{"type":%q,"id":"img-1","attributes":{"fileName":"image.png","fileSize":5,"uploadOperations":[{"method":"PUT","url":%q,"length":5,"offset":0}]}}}`, path.Base(req.URL.Path), server.URL)
					return jsonResponse(http.StatusCreated, body), nil
				case http.MethodPatch:
					body := fmt.Sprintf(`{"data":{"type":%q,"id":"img-1","attributes":{"fileName":"image.png","fileSize":5,"assetDeliveryState":{"state":"FAILED","errors":[{"code":"IMAGE_INCORRECT_DIMENSIONS","description":"The image dimensions are incorrect."}]}}}}`, path.Base(path.Dir(req.URL.Path)))
					return jsonResponse(http.StatusOK, body), nil
				default:
					return jsonResponse(http.StatusNotFound, `{"errors":[{"title":"not found"}]}`), nil
				}
			})

			err := tt.upload(client, filePath)
			if err == nil {
				t.Fatal("upload error = nil, want delivery failure")
			}
			for _, want := range []string{"img-1", "IMAGE_INCORRECT_DIMENSIONS", "The image dimensions are incorrect."} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("upload error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}
