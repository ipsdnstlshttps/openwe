package main

import "openwe/internal/platform/macos"

var (
	defaultCore             = macos.DefaultCore
	defaultPlatformMode     = macos.DefaultMode
	platformCommand         = macos.Command
	platformAdapter         = macos.Adapter
	platformLoginAgent      = macos.LoginAgent
	runPlatformLogin        = macos.RunLogin
	platformUpdateInstaller = macos.UpdateInstaller
)
