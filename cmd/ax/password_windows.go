package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
)

func readSecret(prompt string) ([]byte, error) {
	h := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, fmt.Errorf("use a console or --backup-password-file: %w", err)
	}
	if err := windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT); err != nil {
		return nil, err
	}
	defer windows.SetConsoleMode(h, mode)
	return readLine(prompt)
}
