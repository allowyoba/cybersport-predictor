package app

import (
	"slices"

	"cybersport-predictor/internal/domain/competition"
)

// Missing start times must not reopen the voting window for a live or finished series.
func reconcileStartedSeries(previous *competition.Match, incoming competition.Match) competition.Match {
	if previous == nil || (previous.Status != competition.MatchRunning && previous.Status != competition.MatchFinished) ||
		(incoming.Status != competition.MatchRunning && incoming.Status != competition.MatchFinished) ||
		!sameSeriesIdentity(*previous, incoming) || !sameProviderTeam(previous.FirstTeam, incoming.FirstTeam) ||
		!sameProviderTeam(previous.SecondTeam, incoming.SecondTeam) {
		return incoming
	}
	if incoming.ActualStartedAt == nil {
		incoming.ActualStartedAt = previous.ActualStartedAt
	}
	if previous.Status == competition.MatchFinished && incoming.Status == competition.MatchFinished &&
		previous.Score != nil && previous.Format.IsFinalScore(*previous.Score) && incoming.Score == nil {
		// The provider can correct kickoff independently of the final score.
		retained := *previous
		retained.ActualStartedAt = incoming.ActualStartedAt
		return retained
	}
	return incoming
}

func unchangedFinalSnapshot(previous *competition.Match, incoming competition.Match) bool {
	if previous == nil || previous.Status != competition.MatchFinished || incoming.Status != competition.MatchFinished ||
		previous.Score == nil || incoming.Score == nil || *previous.Score != *incoming.Score {
		return false
	}
	return sameFinalSnapshotMetadata(*previous, incoming) &&
		sameProviderTeamDetails(previous.FirstTeam, incoming.FirstTeam) &&
		sameProviderTeamDetails(previous.SecondTeam, incoming.SecondTeam) &&
		slices.Equal(previous.Maps, incoming.Maps) && slices.Equal(previous.Streams, incoming.Streams)
}

func sameSeriesIdentity(previous, incoming competition.Match) bool {
	return previous.ID == incoming.ID && previous.EventID == incoming.EventID && previous.ExternalID == incoming.ExternalID &&
		previous.Format == incoming.Format
}

func sameFinalSnapshotMetadata(previous, incoming competition.Match) bool {
	return sameSeriesIdentity(previous, incoming) && previous.Round == incoming.Round && sameOptionalString(previous.Stage, incoming.Stage) &&
		sameOptionalString(previous.StageExternalID, incoming.StageExternalID) &&
		sameOptionalTime(previous.ScheduledAt, incoming.ScheduledAt) &&
		sameOptionalTime(previous.ActualStartedAt, incoming.ActualStartedAt) &&
		(incoming.FinishedAt == nil || sameOptionalTime(previous.FinishedAt, incoming.FinishedAt))
}

func sameOptionalString(previous, incoming *string) bool {
	if previous == nil || incoming == nil {
		return previous == incoming
	}
	return *previous == *incoming
}

func sameProviderTeamDetails(previous, incoming *competition.Team) bool {
	if previous == nil || incoming == nil {
		return previous == incoming
	}
	// The catalog retains enrichment and omitted provider details on a save.
	return previous.ID == incoming.ID && previous.ExternalID == incoming.ExternalID && previous.Name == incoming.Name &&
		(incoming.Location == "" || previous.Location == incoming.Location) &&
		(incoming.LogoURL == "" || previous.LogoURL == incoming.LogoURL)
}
