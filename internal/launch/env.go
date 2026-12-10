package launch

import (
	"strings"
)

// Env is the environment a job starts with. Runs started from a screen can be
// watched, so their drive steps save browser frames for a live view, unless
// the person set TESTEASE_LIVE_BROWSER themselves. It is an environment value
// rather than a flag so a batch or campaign passes it to every run it starts.
func Env(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "TESTEASE_LIVE_BROWSER=") {
			return env
		}
	}
	return append(env, "TESTEASE_LIVE_BROWSER=1")
}
