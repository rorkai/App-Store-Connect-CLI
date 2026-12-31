package asc

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

func gameCenterAchievementsRows(resp *GameCenterAchievementsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Vendor ID", "Points", "Show Before Earned", "Repeatable", "Archived"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.VendorIdentifier,
			attributeCell(item, "points", item.Attributes.Points),
			attributeCell(item, "showBeforeEarned", item.Attributes.ShowBeforeEarned),
			attributeCell(item, "repeatable", item.Attributes.Repeatable),
			attributeCell(item, "archived", item.Attributes.Archived),
		})
	}
	return headers, rows
}

func gameCenterLeaderboardsRows(resp *GameCenterLeaderboardsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Vendor ID", "Formatter", "Sort", "Submission Type", "Archived"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.VendorIdentifier,
			item.Attributes.DefaultFormatter,
			item.Attributes.ScoreSortType,
			item.Attributes.SubmissionType,
			attributeCell(item, "archived", item.Attributes.Archived),
		})
	}
	return headers, rows
}

func gameCenterLeaderboardSetsRows(resp *GameCenterLeaderboardSetsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Vendor ID"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.VendorIdentifier,
		})
	}
	return headers, rows
}

func gameCenterLeaderboardLocalizationsRows(resp *GameCenterLeaderboardLocalizationsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name", "Formatter Override", "Formatter Suffix", "Formatter Suffix Singular", "Description"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Locale,
			compactWhitespace(item.Attributes.Name),
			formatOptionalString(item.Attributes.FormatterOverride),
			formatOptionalString(item.Attributes.FormatterSuffix),
			formatOptionalString(item.Attributes.FormatterSuffixSingular),
			formatOptionalString(item.Attributes.Description),
		})
	}
	return headers, rows
}

func gameCenterLiveReleasesRows[T any](items []Resource[T], isLive func(T) bool) ([]string, [][]string) {
	headers := []string{"ID", "Live"}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{item.ID, fmt.Sprintf("%t", isLive(item.Attributes))})
	}
	return headers, rows
}

func gameCenterLeaderboardReleasesRows(resp *GameCenterLeaderboardReleasesResponse) ([]string, [][]string) {
	return gameCenterLiveReleasesRows(resp.Data, func(a GameCenterLeaderboardReleaseAttributes) bool { return a.Live })
}

func gameCenterAchievementReleasesRows(resp *GameCenterAchievementReleasesResponse) ([]string, [][]string) {
	return gameCenterLiveReleasesRows(resp.Data, func(a GameCenterAchievementReleaseAttributes) bool { return a.Live })
}

func gameCenterLeaderboardSetReleasesRows(resp *GameCenterLeaderboardSetReleasesResponse) ([]string, [][]string) {
	return gameCenterLiveReleasesRows(resp.Data, func(a GameCenterLeaderboardSetReleaseAttributes) bool { return a.Live })
}

func gameCenterLeaderboardSetLocalizationsRows(resp *GameCenterLeaderboardSetLocalizationsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Locale,
			compactWhitespace(item.Attributes.Name),
		})
	}
	return headers, rows
}

func gameCenterAchievementLocalizationsRows(resp *GameCenterAchievementLocalizationsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name", "Before Earned Description", "After Earned Description"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Locale,
			compactWhitespace(item.Attributes.Name),
			compactWhitespace(item.Attributes.BeforeEarnedDescription),
			compactWhitespace(item.Attributes.AfterEarnedDescription),
		})
	}
	return headers, rows
}

func gameCenterImageUploadRows(id, targetHeader, targetID, fileName string, fileSize int64, deliveryState string, uploaded bool) ([]string, [][]string) {
	headers := []string{"ID", targetHeader, "File Name", "File Size", "Delivery State", "Uploaded"}
	rows := [][]string{{
		id,
		targetID,
		fileName,
		fmt.Sprintf("%d", fileSize),
		deliveryState,
		fmt.Sprintf("%t", uploaded),
	}}
	return headers, rows
}

func gameCenterLeaderboardImageUploadResultRows(result *GameCenterLeaderboardImageUploadResult) ([]string, [][]string) {
	return gameCenterImageUploadRows(result.ID, "Localization ID", result.LocalizationID, result.FileName, result.FileSize, result.AssetDeliveryState, result.Uploaded)
}

func gameCenterAchievementImageUploadResultRows(result *GameCenterAchievementImageUploadResult) ([]string, [][]string) {
	return gameCenterImageUploadRows(result.ID, "Localization ID", result.LocalizationID, result.FileName, result.FileSize, result.AssetDeliveryState, result.Uploaded)
}

func gameCenterLeaderboardSetImageUploadResultRows(result *GameCenterLeaderboardSetImageUploadResult) ([]string, [][]string) {
	return gameCenterImageUploadRows(result.ID, "Localization ID", result.LocalizationID, result.FileName, result.FileSize, result.AssetDeliveryState, result.Uploaded)
}

func gameCenterChallengesRows(resp *GameCenterChallengesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Vendor ID", "Type", "Repeatable", "Archived"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.VendorIdentifier,
			item.Attributes.ChallengeType,
			attributeCell(item, "repeatable", item.Attributes.Repeatable),
			attributeCell(item, "archived", item.Attributes.Archived),
		})
	}
	return headers, rows
}

func gameCenterVersionRows[T any](items []Resource[T], fields func(T) (int, GameCenterVersionState)) ([]string, [][]string) {
	headers := []string{"ID", "Version", "State"}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		version, state := fields(item.Attributes)
		rows = append(rows, []string{item.ID, fmt.Sprintf("%d", version), string(state)})
	}
	return headers, rows
}

func gameCenterAchievementVersionsRows(resp *GameCenterAchievementVersionsResponse) ([]string, [][]string) {
	return gameCenterVersionRows(resp.Data, func(a GameCenterAchievementVersionV2Attributes) (int, GameCenterVersionState) {
		return a.Version, a.State
	})
}

func gameCenterLeaderboardVersionsRows(resp *GameCenterLeaderboardVersionsResponse) ([]string, [][]string) {
	return gameCenterVersionRows(resp.Data, func(a GameCenterLeaderboardVersionV2Attributes) (int, GameCenterVersionState) {
		return a.Version, a.State
	})
}

func gameCenterLeaderboardSetVersionsRows(resp *GameCenterLeaderboardSetVersionsResponse) ([]string, [][]string) {
	return gameCenterVersionRows(resp.Data, func(a GameCenterLeaderboardSetVersionV2Attributes) (int, GameCenterVersionState) {
		return a.Version, a.State
	})
}

func gameCenterChallengeVersionsRows(resp *GameCenterChallengeVersionsResponse) ([]string, [][]string) {
	return gameCenterVersionRows(resp.Data, func(a GameCenterChallengeVersionAttributes) (int, GameCenterVersionState) {
		return a.Version, a.State
	})
}

func localeNameDescriptionRows[T any](items []Resource[T], fields func(T) (locale, name, description string)) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name", "Description"}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		locale, name, description := fields(item.Attributes)
		rows = append(rows, []string{item.ID, locale, compactWhitespace(name), compactWhitespace(description)})
	}
	return headers, rows
}

func gameCenterChallengeLocalizationsRows(resp *GameCenterChallengeLocalizationsResponse) ([]string, [][]string) {
	return localeNameDescriptionRows(resp.Data, func(a GameCenterChallengeLocalizationAttributes) (string, string, string) {
		return a.Locale, a.Name, a.Description
	})
}

func gameCenterImagesCollectionRows[T any](items []Resource[T], fields func(T) (fileName string, fileSize int64, deliveryState *AssetDeliveryState)) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "Delivery State"}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		fileName, fileSize, deliveryState := fields(item.Attributes)
		state := ""
		if deliveryState != nil {
			state = deliveryState.State
		}
		rows = append(rows, []string{item.ID, fileName, fmt.Sprintf("%d", fileSize), state})
	}
	return headers, rows
}

func gameCenterChallengeImagesRows(resp *GameCenterChallengeImagesResponse) ([]string, [][]string) {
	return gameCenterImagesCollectionRows(resp.Data, func(a GameCenterChallengeImageAttributes) (string, int64, *AssetDeliveryState) {
		return a.FileName, a.FileSize, a.AssetDeliveryState
	})
}

func gameCenterTargetImageUploadRows(id, localizationID, versionID, fileName string, fileSize int64, state string, uploaded bool) ([]string, [][]string) {
	targetHeader, targetID := "Localization ID", localizationID
	if versionID != "" {
		targetHeader, targetID = "Version ID", versionID
	}
	return gameCenterImageUploadRows(id, targetHeader, targetID, fileName, fileSize, state, uploaded)
}

func gameCenterChallengeImageUploadResultRows(result *GameCenterChallengeImageUploadResult) ([]string, [][]string) {
	return gameCenterTargetImageUploadRows(result.ID, result.LocalizationID, result.VersionID, result.FileName, result.FileSize, result.AssetDeliveryState, result.Uploaded)
}

func idOnlyRows[T any](items []Resource[T]) ([]string, [][]string) {
	headers := []string{"ID"}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{item.ID})
	}
	return headers, rows
}

func gameCenterChallengeReleasesRows(resp *GameCenterChallengeVersionReleasesResponse) ([]string, [][]string) {
	return idOnlyRows(resp.Data)
}

func gameCenterActivitiesRows(resp *GameCenterActivitiesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Vendor ID", "Play Style", "Min Players", "Max Players", "Party Code", "Archived"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.VendorIdentifier,
			item.Attributes.PlayStyle,
			attributeCell(item, "minimumPlayersCount", item.Attributes.MinimumPlayersCount),
			attributeCell(item, "maximumPlayersCount", item.Attributes.MaximumPlayersCount),
			attributeCell(item, "supportsPartyCode", item.Attributes.SupportsPartyCode),
			attributeCell(item, "archived", item.Attributes.Archived),
		})
	}
	return headers, rows
}

func gameCenterActivityVersionsRows(resp *GameCenterActivityVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "State", "Fallback URL"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			attributeCell(item, "version", item.Attributes.Version),
			string(item.Attributes.State),
			item.Attributes.FallbackURL,
		})
	}
	return headers, rows
}

func gameCenterActivityLocalizationsRows(resp *GameCenterActivityLocalizationsResponse) ([]string, [][]string) {
	return localeNameDescriptionRows(resp.Data, func(a GameCenterActivityLocalizationAttributes) (string, string, string) {
		return a.Locale, a.Name, a.Description
	})
}

func gameCenterActivityImagesRows(resp *GameCenterActivityImagesResponse) ([]string, [][]string) {
	return gameCenterImagesCollectionRows(resp.Data, func(a GameCenterActivityImageAttributes) (string, int64, *AssetDeliveryState) {
		return a.FileName, a.FileSize, a.AssetDeliveryState
	})
}

func gameCenterActivityImageUploadResultRows(result *GameCenterActivityImageUploadResult) ([]string, [][]string) {
	return gameCenterTargetImageUploadRows(result.ID, result.LocalizationID, result.VersionID, result.FileName, result.FileSize, result.AssetDeliveryState, result.Uploaded)
}

func gameCenterActivityReleasesRows(resp *GameCenterActivityVersionReleasesResponse) ([]string, [][]string) {
	return idOnlyRows(resp.Data)
}

func gameCenterGroupsRows(resp *GameCenterGroupsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
		})
	}
	return headers, rows
}

func gameCenterAppVersionsRows(resp *GameCenterAppVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Enabled"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{item.ID, attributeCell(item, "enabled", item.Attributes.Enabled)})
	}
	return headers, rows
}

func gameCenterEnabledVersionsRows(resp *GameCenterEnabledVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Platform", "Version", "Icon Template URL"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		iconURL := ""
		if item.Attributes.IconAsset != nil {
			iconURL = item.Attributes.IconAsset.TemplateURL
		}
		rows = append(rows, []string{
			item.ID,
			string(item.Attributes.Platform),
			item.Attributes.VersionString,
			iconURL,
		})
	}
	return headers, rows
}

func gameCenterDetailsRows(resp *GameCenterDetailsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Arcade Enabled", "Challenge Enabled", "Leaderboard Enabled", "Leaderboard Set Enabled", "Achievement Enabled", "Multiplayer Session", "Turn-Based Session"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			attributeCell(item, "arcadeEnabled", item.Attributes.ArcadeEnabled),
			attributeCell(item, "challengeEnabled", item.Attributes.ChallengeEnabled),
			attributeCell(item, "leaderboardEnabled", item.Attributes.LeaderboardEnabled),
			attributeCell(item, "leaderboardSetEnabled", item.Attributes.LeaderboardSetEnabled),
			attributeCell(item, "achievementEnabled", item.Attributes.AchievementEnabled),
			attributeCell(item, "multiplayerSessionEnabled", item.Attributes.MultiplayerSessionEnabled),
			attributeCell(item, "multiplayerTurnBasedSessionEnabled", item.Attributes.MultiplayerTurnBasedSessionEnabled),
		})
	}
	return headers, rows
}

func gameCenterMatchmakingQueuesRows(resp *GameCenterMatchmakingQueuesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Classic Bundle IDs"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			formatStringList(item.Attributes.ClassicMatchmakingBundleIDs),
		})
	}
	return headers, rows
}

func gameCenterMatchmakingRuleSetsRows(resp *GameCenterMatchmakingRuleSetsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Language", "Min Players", "Max Players"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			attributeCell(item, "ruleLanguageVersion", item.Attributes.RuleLanguageVersion),
			attributeCell(item, "minPlayers", item.Attributes.MinPlayers),
			attributeCell(item, "maxPlayers", item.Attributes.MaxPlayers),
		})
	}
	return headers, rows
}

func gameCenterMatchmakingRulesRows(resp *GameCenterMatchmakingRulesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Type", "Weight"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			item.Attributes.Type,
			fmt.Sprintf("%g", item.Attributes.Weight),
		})
	}
	return headers, rows
}

func gameCenterMatchmakingTeamsRows(resp *GameCenterMatchmakingTeamsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Min Players", "Max Players"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
			attributeCell(item, "minPlayers", item.Attributes.MinPlayers),
			attributeCell(item, "maxPlayers", item.Attributes.MaxPlayers),
		})
	}
	return headers, rows
}

func gameCenterMetricsRows(resp *GameCenterMetricsResponse) ([]string, [][]string) {
	headers := []string{"Start", "End", "Granularity", "Values", "Dimensions"}
	var rows [][]string
	for _, item := range resp.Data {
		// The links belong to the JSON output; the column shows only values.
		dimensions := maps.Clone(item.Dimensions)
		for name, dimension := range dimensions {
			dimensions[name] = GameCenterMetricsDimension{Data: dimension.Data}
		}
		for _, point := range item.DataPoints {
			rows = append(rows, []string{
				point.Start,
				point.End,
				formatMetricGranularity(item.Granularity),
				formatMetricJSON(point.Values),
				formatMetricJSON(dimensions),
			})
		}
	}
	return headers, rows
}

func gameCenterMatchmakingRuleSetTestRows(resp *GameCenterMatchmakingRuleSetTestResponse) ([]string, [][]string) {
	headers := []string{"ID"}
	rows := [][]string{{resp.Data.ID}}
	return headers, rows
}

func gameCenterLeaderboardEntrySubmissionRows(resp *GameCenterLeaderboardEntrySubmissionResponse) ([]string, [][]string) {
	attrs := resp.Data.Attributes
	submittedDate := ""
	if attrs.SubmittedDate != nil {
		submittedDate = *attrs.SubmittedDate
	}
	headers := []string{"ID", "Vendor ID", "Score", "Bundle ID", "Scoped Player ID", "Submitted Date"}
	rows := [][]string{{
		resp.Data.ID,
		compactWhitespace(attrs.VendorIdentifier),
		compactWhitespace(attrs.Score),
		compactWhitespace(attrs.BundleID),
		compactWhitespace(attrs.ScopedPlayerID),
		compactWhitespace(submittedDate),
	}}
	return headers, rows
}

func gameCenterPlayerAchievementSubmissionRows(resp *GameCenterPlayerAchievementSubmissionResponse) ([]string, [][]string) {
	attrs := resp.Data.Attributes
	submittedDate := ""
	if attrs.SubmittedDate != nil {
		submittedDate = *attrs.SubmittedDate
	}
	headers := []string{"ID", "Vendor ID", "Percent", "Bundle ID", "Scoped Player ID", "Submitted Date"}
	rows := [][]string{{
		resp.Data.ID,
		compactWhitespace(attrs.VendorIdentifier),
		fmt.Sprintf("%d", attrs.PercentageAchieved),
		compactWhitespace(attrs.BundleID),
		compactWhitespace(attrs.ScopedPlayerID),
		compactWhitespace(submittedDate),
	}}
	return headers, rows
}

func formatStringList(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return strings.Join(items, ",")
}

func formatMetricJSON(value any) string {
	if value == nil {
		return ""
	}
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}

func formatMetricGranularity(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func gameCenterImageRows(id, fileName string, fileSize int64, state *AssetDeliveryState) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "Delivery State"}
	return headers, [][]string{{id, fileName, fmt.Sprintf("%d", fileSize), assetDeliveryStateValue(state)}}
}

func gameCenterAchievementImageRows(resp *GameCenterAchievementImageResponse) ([]string, [][]string) {
	attrs := resp.Data.Attributes
	return gameCenterImageRows(resp.Data.ID, attrs.FileName, attrs.FileSize, attrs.AssetDeliveryState)
}

func gameCenterLeaderboardImageRows(resp *GameCenterLeaderboardImageResponse) ([]string, [][]string) {
	attrs := resp.Data.Attributes
	return gameCenterImageRows(resp.Data.ID, attrs.FileName, attrs.FileSize, attrs.AssetDeliveryState)
}

func gameCenterLeaderboardSetImageRows(resp *GameCenterLeaderboardSetImageResponse) ([]string, [][]string) {
	attrs := resp.Data.Attributes
	return gameCenterImageRows(resp.Data.ID, attrs.FileName, attrs.FileSize, attrs.AssetDeliveryState)
}

func gameCenterLeaderboardSetMemberLocalizationsRows(resp *GameCenterLeaderboardSetMemberLocalizationsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{item.ID, item.Attributes.Locale, compactWhitespace(item.Attributes.Name)})
	}
	return headers, rows
}

func gameCenterLeaderboardSetMembersUpdateResultRows(result *GameCenterLeaderboardSetMembersUpdateResult) ([]string, [][]string) {
	headers := []string{"Set ID", "Member Count", "Member IDs", "Updated"}
	rows := [][]string{{result.SetID, formatInt(result.MemberCount), strings.Join(result.MemberIDs, ", "), fmt.Sprintf("%t", result.Updated)}}
	return headers, rows
}
