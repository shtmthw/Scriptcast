// Command scriptcast is the Scriptcast core: the only part that talks to
// ElevenLabs, Google Drive, WhatsApp, mail servers and the OS keychain.
// Both GUIs run it and read one JSON event per line from stdout (--json).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	// SIGTERM is the GUIs' Cancel button; commands stop through ctx.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := newApp(os.Stdin, os.Stdout, os.Stderr).main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
