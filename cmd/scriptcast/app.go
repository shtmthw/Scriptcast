package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Exit codes from docs/PLAN.md.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2 // usage or config error
)

// app carries the process's streams and the seams tests replace.
type app struct {
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	stdinIsTTY  func() bool
	configPath  func() (string, error)
	openSecrets func(ctx context.Context) (*secrets.Store, error)
	// openURL opens a web link in the user's browser, or a whatsapp://
	// link in the macOS WhatsApp app.
	openURL func(ctx context.Context, url string) error
	// nativeWhatsApp reports whether the macOS WhatsApp app is installed;
	// nil means no.
	nativeWhatsApp func() bool
}

func newApp(stdin *os.File, stdout, stderr io.Writer) *app {
	return &app{
		stdin:  stdin,
		stdout: stdout,
		stderr: stderr,
		stdinIsTTY: func() bool {
			fi, err := stdin.Stat()
			return err == nil && fi.Mode()&os.ModeCharDevice != 0
		},
		configPath: config.Path,
		openSecrets: func(ctx context.Context) (*secrets.Store, error) {
			dir, err := config.Dir()
			if err != nil {
				return nil, err
			}
			return secrets.Open(ctx, secrets.Options{FallbackDir: dir})
		},
		openURL:        openBrowser,
		nativeWhatsApp: macWhatsAppInstalled,
	}
}

type command struct {
	name  string
	usage string // shown in help; empty hides the command
	run   func(ctx context.Context, a *app, args []string) int
}

func commands() []command {
	return []command{
		{"version", "scriptcast version", cmdVersion},
		{"status", "scriptcast status [--json]", cmdStatus},
		{"config", "scriptcast config show [--json]\n  scriptcast config set key=value ...", cmdConfig},
		{"secret", "scriptcast secret set NAME        (the value is read from stdin)\n  scriptcast secret delete NAME", cmdSecret},
		{"run", "", notBuilt("run", 6)},
		{"parse", "", notBuilt("parse", 6)},
		{"voices", "scriptcast voices [--json]", cmdVoices},
		{"models", "scriptcast models [--json]", cmdModels},
		{"quota", "scriptcast quota [--json]", cmdQuota},
		{"auth", authGoogleUsage, cmdAuth},
		{"test", testUsage, cmdTest},
	}
}

func (a *app) main(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.usage(a.stderr)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		a.usage(a.stdout)
		return exitOK
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(ctx, a, args[1:])
		}
	}
	ev := events.New(a.stdout, a.stderr, hasJSONFlag(args[1:]))
	return usageError(ev, fmt.Sprintf("unknown command %q; run \"scriptcast help\"", args[0]))
}

func (a *app) usage(w io.Writer) {
	var b strings.Builder
	b.WriteString("Scriptcast turns a script into an ElevenLabs voiceover, files it in Google Drive\nand sends the folder link by WhatsApp or email.\n\nUsage:\n")
	for _, c := range commands() {
		if c.usage != "" {
			b.WriteString("  " + c.usage + "\n")
		}
	}
	b.WriteString("\nNot built yet: run, parse.\n")
	b.WriteString("\nSecret names: " + strings.Join(secrets.Names(), ", ") + "\n")
	b.WriteString("Settings: scriptcast config show\n")
	b.WriteString("With --json, stdout carries one JSON event per line and logs go to stderr.\n")
	b.WriteString("Exit codes: 0 ok, 1 failed, 2 usage or config error.\n")
	io.WriteString(w, b.String())
}

func notBuilt(name string, phase int) func(context.Context, *app, []string) int {
	return func(_ context.Context, a *app, args []string) int {
		ev := events.New(a.stdout, a.stderr, hasJSONFlag(args))
		return usageError(ev, fmt.Sprintf("scriptcast %s is not built yet (build phase %d)", name, phase))
	}
}

// usageError reports a usage or config error and returns exit code 2.
func usageError(ev *events.Emitter, msg string) int {
	ev.Error("", msg)
	ev.Done(false)
	return exitUsage
}

// failure reports a runtime failure and returns exit code 1.
func failure(ev *events.Emitter, msg string) int {
	ev.Error("", msg)
	ev.Done(false)
	return exitFailed
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// flagError turns a parse error into help output (exit 0) or a usage error.
func flagError(a *app, ev *events.Emitter, usage string, err error) int {
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintf(a.stdout, "Usage:\n  %s\n", usage)
		return exitOK
	}
	return usageError(ev, err.Error()+"\nUsage: "+usage)
}

// parseArgs parses flags anywhere among the positional arguments (the
// contract writes "scriptcast parse FILE --json"). Everything after "--" is
// positional.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if consumed := len(args) - len(rest); consumed > 0 && args[consumed-1] == "--" {
			return append(pos, rest...), nil
		}
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// hasJSONFlag reports whether args ask for JSON output, so that even an
// argument error is reported as a JSON event.
func hasJSONFlag(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-json", "--json", "-json=true", "--json=true":
			return true
		}
	}
	return false
}

// jsonFlag registers --json on fs.
func jsonFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("json", false, "write one JSON event per line to stdout")
}

// loadConfig loads the settings file and passes its warnings to ev.
func loadConfig(a *app, ev *events.Emitter) (config.Config, string, error) {
	path, err := a.configPath()
	if err != nil {
		return config.Config{}, "", err
	}
	cfg, warnings, err := config.Load(path)
	if err != nil {
		return cfg, path, err
	}
	for _, w := range warnings {
		ev.Warn(w)
	}
	return cfg, path, nil
}
