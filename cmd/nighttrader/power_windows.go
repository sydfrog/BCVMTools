//go:build windows

package main

import "syscall"

var procSetThreadExecutionState = syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// preventSleep asks Windows not to put the PC to sleep while the bot is trading (a sleeping PC
// stops the bot, although its open orders would stay on the exchange). Call from the UI thread.
func preventSleep(on bool) {
	const esContinuous, esSystemRequired = 0x80000000, 0x00000001
	flags := uintptr(esContinuous)
	if on {
		flags |= esSystemRequired
	}
	procSetThreadExecutionState.Call(flags)
}
