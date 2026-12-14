package main

import (
	"log"
	"os"

	"github.com/ziomciopoziomcio/digital-music-stand/client/updater"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == updater.FlagApplyUpdate {
		args = args[1:]
	}
	if err := updater.RunCLI(args); err != nil {
		log.Fatalf("update failed: %v", err)
	}
}
