// Command argus serves the home camera page and keeps the video engine private behind it.
// "argus -env FILE devices ..." manages the device list instead (internal/devicecmd), and
// "argus -env FILE cloud test" checks the cloud storage settings; "argus cloud keygen", "keynumber", "lock" and
// "unlock" make the keys for locked clips, show which pair a key belongs to, lock a trial file and open a
// downloaded clip, without any settings file (internal/cloudcmd).
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	_ "time/tzdata"

	"argus/internal/app"
	"argus/internal/cloudcmd"
	"argus/internal/devicecmd"
)

func main() {
	envPath := flag.String("env", ".env", "path to the settings file")
	flag.Parse()

	if args := flag.Args(); len(args) > 0 {
		run := devicecmd.Run
		if args[0] == "cloud" {
			run = cloudcmd.Run
		}
		if err := run(*envPath, args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "argus:", err)
			os.Exit(1)
		}
		return
	}

	logger := log.New(os.Stderr, "", log.LstdFlags)
	if err := app.Run(*envPath, logger); err != nil {
		logger.Fatalf("argus: %v", err)
	}
}
