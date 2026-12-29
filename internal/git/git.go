// Package git asks the git program about a clone.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Run runs a command that only reads. Nothing that the configuration of the
// repository names may run, so no caller may use checkouts or filters.
func Run(ctx context.Context, root string, in io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "safe.directory=*", "-c", "core.fsmonitor=false", "-C", root}, args...)...) // #nosec G204 -- the user names the folder and the commit
	// A part of a clone must not get the rest from a server.
	c.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	c.Stdin = in
	out, err := c.Output()
	var e *exec.ExitError
	if errors.As(err, &e) {
		return nil, fmt.Errorf("git %s: %s", args[0], bytes.TrimSpace(e.Stderr))
	}
	return out, err
}
