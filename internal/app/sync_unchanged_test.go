package app

import (
	"context"
	"testing"
	"time"

	"cybersport-predictor/internal/domain/competition"
	"cybersport-predictor/internal/domain/prediction"
	"cybersport-predictor/internal/platform/common"
)

type finalSnapshotCatalog struct {
	*fakeSyncCatalog
	pendingSettlementStore
	saves  int
	queued []bool
}

func (c *finalSnapshotCatalog) SaveMatch(ctx context.Context, match competition.Match) (competition.Match, error) {
	c.saves++
	return c.fakeSyncCatalog.SaveMatch(ctx, match)
}

func (c *finalSnapshotCatalog) QueueMatchSettlement(_ context.Context, _ common.MatchID, resultChanged bool) error {
	c.queued = append(c.queued, resultChanged)
	return nil
}

func TestSaveMatchSnapshotReusesOnlyUnchangedFinal(t *testing.T) {
	now := time.Now()
	previous := competition.Match{
		ID: common.NewMatchID(), EventID: common.NewEventID(), Status: competition.MatchFinished, FinishedAt: &now,
		PollScheduleObservedAt: &now, Score: &competition.MatchScore{First: 2, Second: 1},
		FirstTeam: &competition.Team{ID: common.NewTeamID(), Name: "A", Location: "DE", HLTVLogoURL: "cached-crest"},
	}
	for _, tc := range []struct {
		name      string
		change    func(*competition.Match)
		wantSaves int
		wantDirty bool
	}{
		{name: "unchanged", change: func(*competition.Match) {}},
		{name: "corrected result", change: func(m *competition.Match) { m.Score = &competition.MatchScore{First: 1, Second: 2} }, wantSaves: 1, wantDirty: true},
		{name: "new stream", change: func(m *competition.Match) { m.Streams = []competition.Stream{{URL: "https://example.com/stream"}} }, wantSaves: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incoming := previous
			first := *previous.FirstTeam
			first.Location, first.HLTVLogoURL = "", ""
			incoming.FirstTeam = &first
			incoming.FinishedAt, incoming.PollScheduleObservedAt = nil, nil
			tc.change(&incoming)
			catalog := &finalSnapshotCatalog{fakeSyncCatalog: newFakeSyncCatalog()}
			syncer := &CompetitionSynchronization{Catalog: catalog}
			got, err := syncer.saveMatchSnapshot(context.Background(), &previous, incoming)
			if err != nil {
				t.Fatal(err)
			}
			if catalog.saves != tc.wantSaves || len(catalog.queued) != 1 || catalog.queued[0] != tc.wantDirty {
				t.Fatalf("saves=%d queued=%v; want saves=%d dirty=%v", catalog.saves, catalog.queued, tc.wantSaves, tc.wantDirty)
			}
			if tc.wantSaves == 0 && (got.FirstTeam.HLTVLogoURL != "cached-crest" || got.PollScheduleObservedAt == nil || got.FinishedAt == nil) {
				t.Fatalf("cached metadata was lost: %+v", got)
			}
		})
	}
}

func TestIncompleteFinalCannotEraseEarlierResult(t *testing.T) {
	format, _ := competition.NewSeriesFormat(competition.BestOf, 3)
	previous := competition.Match{
		ID: common.NewMatchID(), EventID: common.NewEventID(), ExternalID: "fixture", Status: competition.MatchFinished,
		FirstTeam: &competition.Team{ID: common.NewTeamID()}, SecondTeam: &competition.Team{ID: common.NewTeamID()},
		Format: format, Score: &competition.MatchScore{First: 2, Second: 1}, Maps: []competition.MapScore{{Position: 1, First: 13, Second: 6}},
	}
	for _, tc := range []struct {
		name   string
		change func(*competition.Match)
		keep   bool
	}{
		{"score omitted", func(*competition.Match) {}, true},
		{"changed opponents", func(m *competition.Match) { m.SecondTeam = &competition.Team{ID: common.NewTeamID()} }, false},
		{"changed format", func(m *competition.Match) { m.Format.Size = 5 }, false},
		{"other match", func(m *competition.Match) { m.ID = common.NewMatchID() }, false},
		{"new event", func(m *competition.Match) { m.EventID = common.NewEventID() }, false},
		{"resumed", func(m *competition.Match) { m.Status = competition.MatchRunning }, false},
		{"forfeit", func(m *competition.Match) { m.Status = competition.MatchForfeit }, false},
		{"cancelled", func(m *competition.Match) { m.Status = competition.MatchCancelled }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incoming := previous
			incoming.Score = nil
			incoming.Maps = nil
			tc.change(&incoming)
			catalog := &finalSnapshotCatalog{fakeSyncCatalog: newFakeSyncCatalog()}
			syncer := &CompetitionSynchronization{Catalog: catalog}
			got, err := syncer.saveMatchSnapshot(t.Context(), &previous, incoming)
			if err != nil {
				t.Fatal(err)
			}
			if tc.keep {
				if got.Score == nil || *got.Score != *previous.Score || len(got.Maps) != 1 || catalog.saves != 0 || len(catalog.queued) != 1 || catalog.queued[0] {
					t.Fatal("incomplete response replaced confirmed score")
				}
			} else if got.Score != nil || len(got.Maps) != 0 || catalog.saves != 1 || len(catalog.queued) != 0 {
				t.Fatal("reused score outside its original context")
			}
		})
	}
}

func TestSnapshotPreservesConfirmedKickoff(t *testing.T) {
	started := time.Now().UTC().Truncate(time.Microsecond)
	corrected := started.Add(-time.Minute)
	original := competition.Match{
		ID: common.NewMatchID(), EventID: common.NewEventID(), ExternalID: "series", Status: competition.MatchFinished, ActualStartedAt: &started,
		FirstTeam: &competition.Team{ID: common.NewTeamID(), ExternalID: "a"}, SecondTeam: &competition.Team{ID: common.NewTeamID(), ExternalID: "b"},
		Format: competition.SeriesFormat{Kind: competition.BestOf, Size: 3}, Score: &competition.MatchScore{First: 2, Second: 1},
	}
	for _, tc := range []struct {
		name   string
		change func(*competition.Match, *competition.Match)
		want   *time.Time
		dirty  bool
	}{
		{"repeat", func(_, _ *competition.Match) {}, &started, false},
		{"reversed", func(_, m *competition.Match) {
			m.SecondTeam, m.FirstTeam = m.FirstTeam, m.SecondTeam
			m.Score = &competition.MatchScore{First: 1, Second: 2}
		}, &started, false},
		{"running to finished", func(p, _ *competition.Match) { p.Status = competition.MatchRunning; p.Score = nil }, &started, true},
		{"corrected score", func(_, m *competition.Match) { m.Score = &competition.MatchScore{First: 2} }, &started, true},
		{"corrected kickoff", func(_, m *competition.Match) { m.ActualStartedAt = &corrected }, &corrected, true},
		{"kickoff without score", func(_, m *competition.Match) { m.ActualStartedAt = &corrected; m.Score = nil }, &corrected, true},
		{"replacement", func(_, m *competition.Match) {
			m.FirstTeam = &competition.Team{ID: common.NewTeamID(), ExternalID: "c"}
		}, nil, true},
		{"other event", func(_, m *competition.Match) { m.EventID = common.NewEventID() }, nil, true},
		{"other format", func(_, m *competition.Match) { m.Format.Size = 5 }, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous, incoming := original, original
			incoming.ActualStartedAt = nil
			tc.change(&previous, &incoming)
			catalog := &finalSnapshotCatalog{fakeSyncCatalog: newFakeSyncCatalog()}
			syncer := CompetitionSynchronization{Catalog: catalog}
			got, _, err := syncer.saveReconciledMatch(t.Context(), &previous, incoming)
			if err != nil || !sameOptionalTime(got.ActualStartedAt, tc.want) || got.Score == nil || len(catalog.queued) != 1 || catalog.queued[0] != tc.dirty {
				t.Fatalf("kickoff matches=%t queued=%v err=%v", sameOptionalTime(got.ActualStartedAt, tc.want), catalog.queued, err)
			}
			if tc.want != nil && !voteCutoff(got, prediction.Poll{ClosesAt: started.Add(time.Hour)}).Equal(*tc.want) {
				t.Fatal("vote cutoff moved")
			}
		})
	}
}
