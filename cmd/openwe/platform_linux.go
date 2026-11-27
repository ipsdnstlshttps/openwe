package main

import "openwe/internal/platform/linux"

var (
	defaultPlatformMode = linux.DefaultMode
	platformAdapter     = linux.Adapter
	platformLoginAgent  = linux.LoginAgent
	runPlatformLogin    = linux.RunLogin
)

func platformCommand() (int, bool) { return linux.Command(defaultProfile) }
