package app

import (
	"testing"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/team"
)

func TestTeamResultCount(t *testing.T) {
	for _, c := range []struct {
		card team.Card
		want int
	}{
		{team.Card{}, 0},
		{team.Card{Gaps: true, Level: team.LevelCaution}, scheduler.TeamGaps | scheduler.TeamCaution},
		{team.Card{Level: team.LevelCaution}, scheduler.TeamCaution},
		{team.Card{Level: team.LevelProblem}, scheduler.TeamProblem},
		{team.Card{Gaps: true, Level: team.LevelProblem}, scheduler.TeamGaps | scheduler.TeamProblem},
	} {
		if got := teamResultCount(c.card); got != c.want {
			t.Errorf("%+v: %d, want %d", c.card, got, c.want)
		}
	}
}
