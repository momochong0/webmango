package webman

import (
	"os"
	"os/signal"
	"syscall"
)

// notifyMasterSignals listens for master signals: SIGINT/SIGTERM trigger onStop,
// SIGHUP triggers onReload (Unix only; on Windows reload via CLI).
func notifyMasterSignals(onStop func(), onReload func()) func() {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	reloadCh := make(chan os.Signal, 2)
	notifyReloadSignal(reloadCh)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ch:
				onStop()
			case <-reloadCh:
				if onReload != nil {
					onReload()
				}
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		signal.Stop(reloadCh)
		close(done)
	}
}

// notifyWorkerSignals listens for worker termination signals.
func notifyWorkerSignals(onStop func()) func() {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ch:
				onStop()
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
	}
}
