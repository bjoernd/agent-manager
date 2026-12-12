package agentsession

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

const crushCLITimeout = 15 * time.Second

// crushSession is one entry of `crush session list --json`. UUID is the full
// conversation id accepted by crush --session; ID is its shortened display hash.
type crushSession struct {
	ID       string    `json:"id"`
	UUID     string    `json:"uuid"`
	Created  time.Time `json:"created"`
	Modified time.Time `json:"modified"`
}

// The list is scoped to the calling directory, so it runs in the session's
// cwd. A package variable so tests substitute canned output.
var crushSessionList = func(cwd string, env Env) ([]crushSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crushCLITimeout)
	defer cancel()
	cmd := env.command(ctx, "crush", "session", "list", "--json")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("crush session list --json: %w", opencodeListError(err, out))
	}
	sessions, err := parseCrushSessions(out)
	if err != nil {
		return nil, fmt.Errorf("crush session list --json: %w", opencodeListError(err, out))
	}
	return sessions, nil
}

func parseCrushSessions(out []byte) ([]crushSession, error) {
	var sessions []crushSession
	if err := json.Unmarshal(out, &sessions); err != nil {
		return nil, fmt.Errorf("printed no session list: %w", err)
	}
	return sessions, nil
}

// creation ranks a first capture by when Crush created the conversation;
// recapture instead ranks the activity timestamp that a resumed turn moves.
func crushCandidates(cwd string, env Env, cutoff time.Time, claimed map[string]bool, creation bool) ([]candidate, error) {
	sessions, err := crushSessionList(cwd, env)
	if err != nil {
		return nil, err
	}
	var cands []candidate
	for _, session := range sessions {
		activity := session.Modified
		if creation {
			activity = session.Created
		}
		if !sessionIDPattern.MatchString(session.UUID) || claimed[session.UUID] || activity.IsZero() || activity.Before(cutoff) {
			continue
		}
		cands = append(cands, candidate{id: session.UUID, modTime: activity})
	}
	return cands, nil
}

func captureCrush(cwd string, launchedAt time.Time, claimed map[string]bool) (string, bool) {
	return captureCandidates(crushCandidates(cwd, managerEnv, launchedAt.Add(-clockSlack), claimed, true))
}

func snapshotCrush(cwd string, env Env) (map[string]int64, error) {
	cands, err := crushCandidates(cwd, env, time.Time{}, nil, false)
	if err != nil {
		return nil, err
	}
	snapshot, _ := snapshotCandidates(cands, nil)
	return snapshot, nil
}

func recaptureCrush(cwd string, snapshot map[string]int64, claimed map[string]bool) []candidate {
	cands, err := crushCandidates(cwd, managerEnv, time.Time{}, claimed, false)
	return recaptureCandidates(cands, err, snapshot)
}
