package gamecenter

import (
	"context"
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// gameCenterImageExistsCodes lists Apple's 409 code for an image upload to a
// localization that already holds its one image.
var gameCenterImageExistsCodes = []string{"ENTITY_ERROR.IMAGE_ALREADY_EXISTS"}

// gameCenterImageCommands names the commands that act on one kind of Game
// Center localization image. viewImage and deleteImage take IMAGE_ID and
// localizationImage takes LOC_ID; a group without a view-by-ID command shows
// the image through its localization in viewImage too.
type gameCenterImageCommands struct {
	viewImage         string
	localizationImage string
	deleteImage       string
}

var (
	achievementImageCommands = gameCenterImageCommands{
		viewImage:         "asc game-center achievements images view --id IMAGE_ID",
		localizationImage: "asc game-center achievements localizations image view --id LOC_ID",
		deleteImage:       "asc game-center achievements images delete --id IMAGE_ID --confirm",
	}
	achievementImageV2Commands = gameCenterImageCommands{
		viewImage:         "asc game-center achievements v2 images view --id IMAGE_ID",
		localizationImage: "asc game-center achievements v2 images view --localization-id LOC_ID",
		deleteImage:       "asc game-center achievements v2 images delete --id IMAGE_ID --confirm",
	}
	leaderboardImageCommands = gameCenterImageCommands{
		viewImage:         "asc game-center leaderboards localizations image view --id LOC_ID",
		localizationImage: "asc game-center leaderboards localizations image view --id LOC_ID",
		deleteImage:       "asc game-center leaderboards images delete --id IMAGE_ID --confirm",
	}
	leaderboardImageV2Commands = gameCenterImageCommands{
		viewImage:         "asc game-center leaderboards v2 images view --id IMAGE_ID",
		localizationImage: "asc game-center leaderboards v2 images view --localization-id LOC_ID",
		deleteImage:       "asc game-center leaderboards v2 images delete --id IMAGE_ID --confirm",
	}
	leaderboardSetImageCommands = gameCenterImageCommands{
		viewImage:         "asc game-center leaderboard-sets localizations image view --id LOC_ID",
		localizationImage: "asc game-center leaderboard-sets localizations image view --id LOC_ID",
		deleteImage:       "asc game-center leaderboard-sets images delete --id IMAGE_ID --confirm",
	}
	leaderboardSetImageV2Commands = gameCenterImageCommands{
		viewImage:         "asc game-center leaderboard-sets v2 images view --id IMAGE_ID",
		localizationImage: "asc game-center leaderboard-sets v2 images view --localization-id LOC_ID",
		deleteImage:       "asc game-center leaderboard-sets v2 images delete --id IMAGE_ID --confirm",
	}
	challengeImageCommands = gameCenterImageCommands{
		viewImage:         "asc game-center challenges images view --id IMAGE_ID",
		localizationImage: "asc game-center challenges localizations image view --id LOC_ID",
		deleteImage:       "asc game-center challenges images delete --id IMAGE_ID --confirm",
	}
	activityImageCommands = gameCenterImageCommands{
		viewImage:         "asc game-center activities images view --id IMAGE_ID",
		localizationImage: "asc game-center activities localizations image view --id LOC_ID",
		deleteImage:       "asc game-center activities images delete --id IMAGE_ID --confirm",
	}
)

// withGameCenterImageExistsHint explains Apple's 409 for an upload to a
// localization that already has an image. It reads the localization's image
// to name it; when that read fails, the hint names the command that shows it.
// Any other error, or an upload without a localization, is returned unchanged.
func withGameCenterImageExistsHint[T any](ctx context.Context, d *shared.Deps, uploadErr error, localizationID string, commands gameCenterImageCommands, readImage func(context.Context, string) (*asc.SingleResponse[T], error)) error {
	if localizationID == "" || !shared.IsIfExistsConflict(uploadErr, gameCenterImageExistsCodes) {
		return uploadErr
	}
	readCtx, cancel := d.Timeout(ctx)
	defer cancel()
	image, err := readImage(readCtx, localizationID)
	if err != nil || image == nil || image.Data.ID == "" {
		const recovery = "Localization LOC_ID already has an image, and a localization holds one image. Show it with `%s`; to replace it, delete it with `%s` and rerun the upload."
		return shared.WithRecoveryTemplate(uploadErr, shared.JSONHint(fmt.Sprintf(recovery, commands.localizationImage, commands.deleteImage)), "LOC_ID", localizationID)
	}
	const recovery = "Localization LOC_ID already has image IMAGE_ID, and a localization holds one image. View it with `%s`; to replace it, delete it with `%s` and rerun the upload."
	return shared.WithRecoveryTemplate(uploadErr, shared.JSONHint(fmt.Sprintf(recovery, commands.viewImage, commands.deleteImage)), "LOC_ID", localizationID, "IMAGE_ID", image.Data.ID)
}
