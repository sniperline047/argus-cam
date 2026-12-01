// Command argus-door is the spare way in to the machine the app runs on. It is a separate program with its own
// settings file, state folder and Tailscale name, and does one thing: it passes connections from the allowed
// Tailscale sign-ins to the SSH server on this machine (internal/door). It shares nothing with a running argus.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata"

	"argus/internal/door"
)

func main() {
	envPath := flag.String("env", ".env.door", "path to this helper's own settings file")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "argus-door: it takes no commands; run it as: argus-door -env FILE")
		os.Exit(2)
	}

	logger := log.New(os.Stderr, "", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	if err := (door.Helper{Join: door.Join, Logger: logger}).Run(ctx, *envPath); err != nil {
		logger.Fatalf("argus-door: %v", err)
	}
}
