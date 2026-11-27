package main

import "openwe/internal/platform/windows"

var (
	defaultPlatformMode = windows.DefaultMode
	platformCommand     = windows.Command
	platformAdapter     = windows.Adapter
	platformLoginAgent  = windows.LoginAgent
	runPlatformLogin    = windows.RunLogin
)
