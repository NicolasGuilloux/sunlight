package sunshine

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Restarter restarts Sunshine (synchronously: Restart returns once the
// restart was asked and done by the service manager).
type Restarter interface {
	Restart(ctx context.Context) error
	String() string
}

// CommandRestarter runs a shell command (--sunshine-restart-cmd).
type CommandRestarter struct{ Cmd string }

func (c CommandRestarter) String() string { return c.Cmd }

func (c CommandRestarter) Restart(ctx context.Context) error {
	cmd := shellCommand(ctx, c.Cmd)
	cmd.WaitDelay = 5 * time.Second // a child left holding the output pipes
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if msg != "" {
			return fmt.Errorf("%s: %v: %s", c.Cmd, err, msg)
		}
		return fmt.Errorf("%s: %v", c.Cmd, err)
	}
	return nil
}

// NewRestarter returns the restart method of --sunshine-restart-cmd: "" picks
// the platform default (DefaultRestarter), "none" or "off" disables
// restarts, anything else is a shell command. why explains a nil result.
func NewRestarter(cmd string) (r Restarter, why string) {
	switch strings.TrimSpace(cmd) {
	case "":
		return DefaultRestarter()
	case "none", "off":
		return nil, "disabled by --sunshine-restart-cmd"
	}
	return CommandRestarter{Cmd: cmd}, ""
}
