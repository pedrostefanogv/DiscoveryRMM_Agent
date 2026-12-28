//go:build !windows

package app

import "context"

func (a *App) startMainThreadWatchdog(_ context.Context) {}
func (a *App) vigiaCriacaoJanela(_ string) func()        { return func() {} }
func killOrphanedWebviewBrowsers() int                     { return 0 }
func LogOrphanCleanup(_ *App)                              {}
