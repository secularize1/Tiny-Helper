//go:build !windows

package main

func installedProgramFallback(name string) string { return "" }
