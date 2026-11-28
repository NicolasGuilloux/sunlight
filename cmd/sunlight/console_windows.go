package main

import "golang.org/x/sys/windows"

// hideConsole detaches from the console window the scheduled task opens for
// a console program; the window closes when no process uses it anymore.
func hideConsole() { windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call() }
