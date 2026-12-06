package detector

// CohortConfig defines parameters for identifying brand-new, high-ID, low-reputation users.
type CohortConfig struct {
	MinHighUserID int64 `mapstructure:"min_high_user_id" yaml:"min_high_user_id"`
	MaxReputation int   `mapstructure:"max_reputation" yaml:"max_reputation"`
	MaxUserPosts  int   `mapstructure:"max_user_posts" yaml:"max_user_posts"`
}

// MatchesLowRepCohort checks whether ctx belongs to a non-admin, non-whitelisted (<100 rep)
// user with reputation <= maxReputation (default 5). If checkPosts is true, it also requires
// IsNewUser or UserMessageCount <= maxUserPosts (default 5 if <= 0).
func MatchesLowRepCohort(ctx *TriggerContext, maxReputation, maxUserPosts int, checkPosts bool) bool {
	if ctx == nil || ctx.User == nil {
		return false
	}
	if ctx.User.IsAdmin || ctx.User.Reputation >= 100 {
		return false
	}

	maxRep := maxReputation
	if maxRep <= 0 {
		maxRep = 5
	}
	if ctx.User.Reputation > maxRep {
		return false
	}

	if checkPosts {
		maxPosts := maxUserPosts
		if maxPosts <= 0 {
			maxPosts = 5
		}
		if !ctx.IsNewUser && ctx.UserMessageCount > maxPosts {
			return false
		}
	}

	return true
}

// MatchesCohort evaluates whether the context belongs to the target new high-ID low-reputation cohort.
// It returns false if the user is nil, an admin, has reputation >= 100 (whitelisted),
// has reputation exceeding maxReputation, is an established user exceeding maxUserPosts,
// or has a user ID below minHighUserID.
func MatchesCohort(ctx *TriggerContext, minHighUserID int64, maxReputation, maxUserPosts int) bool {
	if !MatchesLowRepCohort(ctx, maxReputation, maxUserPosts, true) {
		return false
	}

	minHighID := minHighUserID
	if minHighID <= 0 {
		minHighID = 1000000000
	}
	return ctx.User.UserID >= minHighID || ctx.User.IsBot
}
