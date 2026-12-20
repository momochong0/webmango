//go:build windows

package webman

import "os"

// Windows has no SIGHUP; reload is triggered via the CLI / control port.
func notifyReloadSignal(ch chan<- os.Signal) {}
