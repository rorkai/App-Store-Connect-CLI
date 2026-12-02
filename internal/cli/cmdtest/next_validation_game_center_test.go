package cmdtest

import (
	"testing"
)

func TestGameCenterAchievementsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "achievements", "localizations", "list"}, wantErr: "game-center achievements localizations list: --next", deps: true},
		{args: []string{"game-center", "achievements", "releases", "list"}, wantErr: "game-center achievements releases list: --next", deps: true},
	})
}

func TestGameCenterAchievementsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "achievements", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterAchievements?cursor=AQ&limit=200",
			dataType: "gameCenterAchievements",
			deps:     true,
		},
		{
			args:     []string{"game-center", "achievements", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterAchievements/ach-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterAchievementLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "achievements", "releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterAchievements/ach-1/releases?cursor=AQ&limit=200",
			dataType: "gameCenterAchievementReleases",
			deps:     true,
		},
	})
}

func TestGameCenterAchievementsV2ListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "achievements", "v2", "list"}, wantErr: "game-center achievements v2 list: --next", deps: true},
		{args: []string{"game-center", "achievements", "v2", "versions", "list"}, wantErr: "game-center achievements v2 versions list: --next", deps: true},
		{args: []string{"game-center", "achievements", "v2", "localizations", "list"}, wantErr: "game-center achievements v2 localizations list: --next", deps: true},
	})
}

func TestGameCenterAchievementsV2ListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "achievements", "v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterAchievementsV2?cursor=AQ&limit=200",
			dataType: "gameCenterAchievements",
			deps:     true,
		},
		{
			args:     []string{"game-center", "achievements", "v2", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterAchievements/ach-v2-1/versions?cursor=AQ&limit=200",
			dataType: "gameCenterAchievementVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "achievements", "v2", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterAchievementVersions/ver-v2-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterAchievementLocalizations",
			deps:     true,
		},
	})
}

func TestGameCenterActivitiesListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "activities", "list"}, wantErr: "game-center activities list: --next", deps: true},
		{args: []string{"game-center", "activities", "versions", "list"}, wantErr: "game-center activities versions list: --next", deps: true},
		{args: []string{"game-center", "activities", "localizations", "list"}, wantErr: "game-center activities localizations list: --next", deps: true},
		{args: []string{"game-center", "activities", "releases", "list"}, wantErr: "game-center activities releases list: --next", deps: true},
	})
}

func TestGameCenterActivitiesListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "activities", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterActivities?cursor=AQ&limit=200",
			dataType: "gameCenterActivities",
			deps:     true,
		},
		{
			args:     []string{"game-center", "activities", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterActivities/activity-1/versions?cursor=AQ&limit=200",
			dataType: "gameCenterActivityVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "activities", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterActivityVersions/version-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterActivityLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "activities", "releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/activityReleases?cursor=AQ&limit=200",
			dataType: "gameCenterActivityVersionReleases",
			deps:     true,
		},
	})
}

func TestGameCenterChallengesListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "challenges", "list"}, wantErr: "game-center challenges list: --next", deps: true},
		{args: []string{"game-center", "challenges", "versions", "list"}, wantErr: "game-center challenges versions list: --next", deps: true},
		{args: []string{"game-center", "challenges", "localizations", "list"}, wantErr: "game-center challenges localizations list: --next", deps: true},
		{args: []string{"game-center", "challenges", "releases", "list"}, wantErr: "game-center challenges releases list: --next", deps: true},
	})
}

func TestGameCenterChallengesListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "challenges", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterChallenges?cursor=AQ&limit=200",
			dataType: "gameCenterChallenges",
			deps:     true,
		},
		{
			args:     []string{"game-center", "challenges", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterChallenges/challenge-1/versions?cursor=AQ&limit=200",
			dataType: "gameCenterChallengeVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "challenges", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterChallengeVersions/version-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterChallengeLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "challenges", "releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/challengeReleases?cursor=AQ&limit=200",
			dataType: "gameCenterChallengeVersionReleases",
			deps:     true,
		},
	})
}

func TestGameCenterVersionsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "app-versions", "list"}, wantErr: "game-center app-versions list: --next", deps: true},
		{args: []string{"game-center", "enabled-versions", "list"}, wantErr: "game-center enabled-versions list: --next", deps: true},
		{args: []string{"game-center", "enabled-versions", "compatible-versions"}, wantErr: "game-center enabled-versions compatible-versions: --next", deps: true},
	})
}

func TestGameCenterVersionsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "app-versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterAppVersions?cursor=AQ&limit=200",
			dataType: "gameCenterAppVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "app-versions", "compatibility", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterAppVersions/gcav-1/compatibilityVersions?cursor=AQ&limit=200",
			dataType: "gameCenterAppVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "enabled-versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/gameCenterEnabledVersions?cursor=AQ&limit=200",
			dataType: "gameCenterEnabledVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "enabled-versions", "compatible-versions"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterEnabledVersions/enabled-1/compatibleVersions?cursor=AQ&limit=200",
			dataType: "gameCenterEnabledVersions",
			deps:     true,
		},
	})
}

func TestGameCenterDetailsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "details", "app-versions", "list"}, wantErr: "game-center details app-versions list: --next", deps: true},
		{args: []string{"game-center", "details", "achievements-v2", "list"}, wantErr: "game-center details achievements-v2 list: --next", deps: true},
		{args: []string{"game-center", "details", "leaderboards-v2", "list"}, wantErr: "game-center details leaderboards-v2 list: --next", deps: true},
		{args: []string{"game-center", "details", "leaderboard-sets-v2", "list"}, wantErr: "game-center details leaderboard-sets-v2 list: --next", deps: true},
		{args: []string{"game-center", "details", "achievement-releases", "list"}, wantErr: "game-center details achievement-releases list: --next", deps: true},
		{args: []string{"game-center", "details", "leaderboard-releases", "list"}, wantErr: "game-center details leaderboard-releases list: --next", deps: true},
		{args: []string{"game-center", "details", "leaderboard-set-releases", "list"}, wantErr: "game-center details leaderboard-set-releases list: --next", deps: true},
	})
}

func TestGameCenterDetailsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "details", "app-versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterAppVersions?cursor=AQ&limit=200",
			dataType: "gameCenterAppVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "achievements-v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterAchievementsV2?cursor=AQ&limit=200",
			dataType: "gameCenterAchievements",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "leaderboards-v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboardsV2?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "leaderboard-sets-v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboardSetsV2?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSets",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "achievement-releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/achievementReleases?cursor=AQ&limit=200",
			dataType: "gameCenterAchievementReleases",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "leaderboard-releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/leaderboardReleases?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardReleases",
			deps:     true,
		},
		{
			args:     []string{"game-center", "details", "leaderboard-set-releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/leaderboardSetReleases?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetReleases",
			deps:     true,
		},
	})
}

func TestGameCenterGroupsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "groups", "list"}, wantErr: "game-center groups list: --next", deps: true},
		{args: []string{"game-center", "groups", "achievements", "list"}, wantErr: "game-center groups achievements list: --next", deps: true},
		{args: []string{"game-center", "groups", "leaderboards", "list"}, wantErr: "game-center groups leaderboards list: --next", deps: true},
		{args: []string{"game-center", "groups", "leaderboard-sets", "list"}, wantErr: "game-center groups leaderboard-sets list: --next", deps: true},
		{args: []string{"game-center", "groups", "activities", "list"}, wantErr: "game-center groups activities list: --next", deps: true},
		{args: []string{"game-center", "groups", "challenges", "list"}, wantErr: "game-center groups challenges list: --next", deps: true},
		{args: []string{"game-center", "groups", "details", "list"}, wantErr: "game-center groups details list: --next", deps: true},
	})
}

func TestGameCenterGroupsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "groups", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups?cursor=AQ&limit=200",
			dataType: "gameCenterGroups",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "achievements", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterAchievements?cursor=AQ&limit=200",
			dataType: "gameCenterAchievements",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "leaderboards", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterLeaderboards?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "leaderboard-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterLeaderboardSets?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSets",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "activities", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterActivities?cursor=AQ&limit=200",
			dataType: "gameCenterActivities",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "challenges", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterChallenges?cursor=AQ&limit=200",
			dataType: "gameCenterChallenges",
			deps:     true,
		},
		{
			args:     []string{"game-center", "groups", "details", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterGroups/group-1/gameCenterDetails?cursor=AQ&limit=200",
			dataType: "gameCenterDetails",
			deps:     true,
		},
	})
}

func TestGameCenterLeaderboardsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "leaderboards", "list"}, wantErr: "game-center leaderboards list: --next", deps: true},
		{args: []string{"game-center", "leaderboards", "localizations", "list"}, wantErr: "game-center leaderboards localizations list: --next", deps: true},
		{args: []string{"game-center", "leaderboards", "releases", "list"}, wantErr: "game-center leaderboards releases list: --next", deps: true},
		{args: []string{"game-center", "leaderboards", "v2", "list"}, wantErr: "game-center leaderboards v2 list: --next", deps: true},
		{args: []string{"game-center", "leaderboards", "v2", "versions", "list"}, wantErr: "game-center leaderboards v2 versions list: --next", deps: true},
		{args: []string{"game-center", "leaderboards", "v2", "localizations", "list"}, wantErr: "game-center leaderboards v2 localizations list: --next", deps: true},
	})
}

func TestGameCenterLeaderboardsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "leaderboards", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboards?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboards", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboards/lb-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboards", "releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboards/lb-1/releases?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardReleases",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboards", "v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboardsV2?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboards", "v2", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterLeaderboards/lb-1/versions?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardVersions",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboards", "v2", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterLeaderboardVersions/ver-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardLocalizations",
			deps:     true,
		},
	})
}

func TestGameCenterLeaderboardSetsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "leaderboard-sets", "list"}, wantErr: "game-center leaderboard-sets list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "localizations", "list"}, wantErr: "game-center leaderboard-sets localizations list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "member-localizations", "list"}, wantErr: "game-center leaderboard-sets member-localizations list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "members", "list"}, wantErr: "game-center leaderboard-sets members list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "releases", "list"}, wantErr: "game-center leaderboard-sets releases list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "v2", "list"}, wantErr: "game-center leaderboard-sets v2 list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "v2", "localizations", "list"}, wantErr: "game-center leaderboard-sets v2 localizations list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "v2", "members", "list"}, wantErr: "game-center leaderboard-sets v2 members list: --next", deps: true},
		{args: []string{"game-center", "leaderboard-sets", "v2", "versions", "list"}, wantErr: "game-center leaderboard-sets v2 versions list: --next", deps: true},
	})
}

func TestGameCenterLeaderboardSetsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "leaderboard-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboardSets?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSets",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboardSets/set-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "member-localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboardSetMemberLocalizations?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetMemberLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "members", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboardSets/set-1/gameCenterLeaderboards?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "releases", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterLeaderboardSets/set-1/releases?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetReleases",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterDetails/detail-1/gameCenterLeaderboardSetsV2?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSets",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "v2", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterLeaderboardSetVersions/ver-1/localizations?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetLocalizations",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "v2", "members", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterLeaderboardSets/set-1/gameCenterLeaderboards?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboards",
			deps:     true,
		},
		{
			args:     []string{"game-center", "leaderboard-sets", "v2", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/gameCenterLeaderboardSets/set-1/versions?cursor=AQ&limit=200",
			dataType: "gameCenterLeaderboardSetVersions",
			deps:     true,
		},
	})
}

func TestGameCenterMatchmakingListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"game-center", "matchmaking", "queues", "list"}, wantErr: "game-center matchmaking queues list: --next", deps: true},
		{args: []string{"game-center", "matchmaking", "rule-sets", "list"}, wantErr: "game-center matchmaking rule-sets list: --next", deps: true},
		{args: []string{"game-center", "matchmaking", "rule-sets", "queues", "list"}, wantErr: "game-center matchmaking rule-sets queues list: --next", deps: true},
		{args: []string{"game-center", "matchmaking", "rules", "list"}, wantErr: "game-center matchmaking rules list: --next", deps: true},
		{args: []string{"game-center", "matchmaking", "teams", "list"}, wantErr: "game-center matchmaking teams list: --next", deps: true},
	})
}

func TestGameCenterMatchmakingListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"game-center", "matchmaking", "queues", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterMatchmakingQueues?cursor=AQ&limit=200",
			dataType: "gameCenterMatchmakingQueues",
			deps:     true,
		},
		{
			args:     []string{"game-center", "matchmaking", "rule-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterMatchmakingRuleSets?cursor=AQ&limit=200",
			dataType: "gameCenterMatchmakingRuleSets",
			deps:     true,
		},
		{
			args:     []string{"game-center", "matchmaking", "rule-sets", "queues", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterMatchmakingRuleSets/rule-set-1/matchmakingQueues?cursor=AQ&limit=200",
			dataType: "gameCenterMatchmakingQueues",
			deps:     true,
		},
		{
			args:     []string{"game-center", "matchmaking", "rules", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterMatchmakingRuleSets/rule-set-1/rules?cursor=AQ&limit=200",
			dataType: "gameCenterMatchmakingRules",
			deps:     true,
		},
		{
			args:     []string{"game-center", "matchmaking", "teams", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/gameCenterMatchmakingRuleSets/rule-set-1/teams?cursor=AQ&limit=200",
			dataType: "gameCenterMatchmakingTeams",
			deps:     true,
		},
	})
}
