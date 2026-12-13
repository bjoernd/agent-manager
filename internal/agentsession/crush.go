package agentsession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"time"
)

const crushShowTimeout = 15 * time.Second

// crushSaved validates an explicit resume id without using it for heuristic
// capture. The caller's profile selects the same store as the agent launch.
func crushSaved(id string, launch Launch) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crushShowTimeout)
	defer cancel()
	env := maps.Clone(launch.Env)
	if env == nil {
		env = Env{}
	}
	env["CRUSH_CLIENT_SERVER"] = "0"
	cmd := env.command(ctx, "crush", "session", "show", id, "--json")
	cmd.Dir = launch.Cwd
	out, err := cmd.Output()
	if err != nil {
		detail := out
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail = append(detail, exitErr.Stderr...)
		}
		if bytes.Contains(detail, []byte("session not found")) {
			return false, nil
		}
		return false, fmt.Errorf("crush session show: %w", opencodeListError(err, detail))
	}
	var document struct {
		Meta struct {
			UUID string `json:"uuid"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(out, &document); err != nil {
		return false, fmt.Errorf("crush session show: %w", opencodeListError(err, out))
	}
	return document.Meta.UUID == id, nil
}
