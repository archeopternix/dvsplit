//go:build !windows

package gui

const wholeWindowClick = false

func installWindowHooks(*wizard) error { return nil }
