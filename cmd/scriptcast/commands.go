package main

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// version

func cmdVersion(_ context.Context, a *app, args []string) int {
	const usage = "scriptcast version"
	fs := newFlagSet("version")
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, false)
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	if len(pos) > 0 {
		return usageError(ev, "version takes no arguments")
	}
	fmt.Fprintf(a.stdout, "scriptcast %s (commit %s)\n", buildinfo.Version, buildinfo.CommitID())
	return exitOK
}

// status

type statusData struct {
	Version        string         `json:"version"`
	Commit         string         `json:"commit"`
	OS             string         `json:"os"`
	Arch           string         `json:"arch"`
	ConfigPath     string         `json:"config_path"`
	SecretsBackend string         `json:"secrets_backend"` // keychain, secret-service, file or unavailable
	SecretsWarning string         `json:"secrets_warning,omitempty"`
	SecretsDetail  string         `json:"secrets_detail,omitempty"`
	Secrets        []secretStatus `json:"secrets"`
	Connected      connected      `json:"connected"`
	GoogleClient   string         `json:"google_client"` // imported, built_in or none
	WhatsAppMode   string         `json:"whatsapp_mode"`
	EmailMode      string         `json:"email_mode"`
}

// secretStatus never carries the value.
type secretStatus struct {
	Name   string `json:"name"`
	Set    bool   `json:"set"`
	Source string `json:"source,omitempty"` // env or the backend name
}

// connected means the credentials are present; nothing is checked online.
type connected struct {
	ElevenLabs       bool `json:"elevenlabs"`
	Google           bool `json:"google"`
	WhatsAppCloudAPI bool `json:"whatsapp_cloud_api"`
	SMTP             bool `json:"smtp"`
}

func cmdStatus(ctx context.Context, a *app, args []string) int {
	const usage = "scriptcast status [--json]"
	fs := newFlagSet("status")
	jsonOut := jsonFlag(fs)
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	if len(pos) > 0 {
		return usageError(ev, "status takes no arguments")
	}
	cfg, path, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}

	st := statusData{
		Version:      buildinfo.Version,
		Commit:       buildinfo.CommitID(),
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		ConfigPath:   path,
		WhatsAppMode: cfg.WhatsAppMode,
		EmailMode:    cfg.EmailMode,
		GoogleClient: "none",
	}
	switch {
	case cfg.GoogleClientID != "":
		st.GoogleClient = "imported"
	case buildinfo.GoogleClientID != "":
		st.GoogleClient = "built_in"
	}

	set := map[string]bool{}
	store, err := a.openSecrets(ctx)
	if err != nil {
		st.SecretsBackend = "unavailable"
		ev.Warn("Cannot open the secrets store: " + err.Error())
	} else {
		st.SecretsBackend = store.Backend.Name()
		if store.Warning != "" {
			st.SecretsWarning, st.SecretsDetail = store.Warning, store.Detail
			ev.Warn(store.Warning)
		}
	}
	for _, name := range secrets.Names() {
		s := secretStatus{Name: name}
		if store != nil {
			src, err := store.Source(ctx, name)
			if err != nil {
				ev.Warn(fmt.Sprintf("Cannot check %s: %v", name, err))
			}
			s.Set, s.Source = src != "", src
		}
		set[name] = s.Set
		st.Secrets = append(st.Secrets, s)
	}
	st.Connected = connected{
		ElevenLabs:       set[secrets.ElevenLabsAPIKey],
		Google:           set[secrets.GoogleToken],
		WhatsAppCloudAPI: set[secrets.WhatsAppToken] && cfg.WAPhoneNumberID != "",
		SMTP:             set[secrets.SMTPPassword] && cfg.SMTPHost != "",
	}

	ev.Result(st, func(w io.Writer) { printStatus(w, st) })
	ev.Done(true)
	return exitOK
}

func printStatus(w io.Writer, st statusData) {
	yes := map[bool]string{true: "yes", false: "no"}
	fmt.Fprintf(w, "scriptcast %s (commit %s) %s/%s\n", st.Version, st.Commit, st.OS, st.Arch)
	fmt.Fprintf(w, "Config:   %s\n", st.ConfigPath)
	fmt.Fprintf(w, "Secrets:  %s\n", st.SecretsBackend)
	if st.SecretsDetail != "" {
		fmt.Fprintf(w, "          %s\n", st.SecretsDetail)
	}
	for _, s := range st.Secrets {
		state := "not set"
		if s.Set {
			state = "set (" + s.Source + ")"
		}
		fmt.Fprintf(w, "  %-22s %s\n", s.Name, state)
	}
	fmt.Fprintf(w, "ElevenLabs key:     %s\n", yes[st.Connected.ElevenLabs])
	fmt.Fprintf(w, "Google Drive:       %s (OAuth client: %s)\n", yes[st.Connected.Google], strings.ReplaceAll(st.GoogleClient, "_", " "))
	fmt.Fprintf(w, "WhatsApp:           %s (Cloud API credentials: %s)\n", st.WhatsAppMode, yes[st.Connected.WhatsAppCloudAPI])
	fmt.Fprintf(w, "Email:              %s (SMTP credentials: %s)\n", st.EmailMode, yes[st.Connected.SMTP])
}

// config

func cmdConfig(ctx context.Context, a *app, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "show":
			return cmdConfigShow(ctx, a, args[1:])
		case "set":
			return cmdConfigSet(ctx, a, args[1:])
		}
	}
	ev := events.New(a.stdout, a.stderr, hasJSONFlag(args))
	return usageError(ev, "config needs show or set\nUsage:\n  scriptcast config show [--json]\n  scriptcast config set key=value ...")
}

func cmdConfigShow(_ context.Context, a *app, args []string) int {
	const usage = "scriptcast config show [--json]"
	fs := newFlagSet("config show")
	jsonOut := jsonFlag(fs)
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	if len(pos) > 0 {
		return usageError(ev, "config show takes no arguments")
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	ev.Result(cfg, func(w io.Writer) {
		for _, k := range config.Keys() {
			v, _ := cfg.Get(k)
			fmt.Fprintf(w, "%-22s %q\n", k, v)
		}
	})
	ev.Done(true)
	return exitOK
}

func cmdConfigSet(_ context.Context, a *app, args []string) int {
	const usage = "scriptcast config set key=value ..."
	fs := newFlagSet("config set")
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, false)
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	if len(pos) == 0 {
		return usageError(ev, "config set needs at least one key=value\nUsage: "+usage)
	}
	cfg, path, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	var keys []string
	for _, kv := range pos {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			return usageError(ev, fmt.Sprintf("expected key=value, got %q; nothing was saved", kv))
		}
		if secrets.Valid(key) {
			// Do not repeat the value: it is a secret typed in the wrong place.
			return usageError(ev, fmt.Sprintf("%s is a secret, not a setting; pipe it into \"scriptcast secret set %s\" instead. Nothing was saved", key, key))
		}
		if err := cfg.Set(key, value); err != nil {
			return usageError(ev, err.Error()+"; nothing was saved")
		}
		keys = append(keys, key)
	}
	if err := config.Save(path, cfg); err != nil {
		return failure(ev, fmt.Sprintf("cannot save %s: %v", path, err))
	}
	ev.Log(fmt.Sprintf("Saved %s to %s", strings.Join(keys, ", "), path))
	return exitOK
}

// secret

func cmdSecret(ctx context.Context, a *app, args []string) int {
	ev := events.New(a.stdout, a.stderr, false)
	if len(args) > 0 {
		switch args[0] {
		case "set":
			return cmdSecretSet(ctx, a, ev, args[1:])
		case "delete":
			return cmdSecretDelete(ctx, a, ev, args[1:])
		}
	}
	return usageError(ev, "secret needs set or delete\nUsage:\n  scriptcast secret set NAME   (value on stdin)\n  scriptcast secret delete NAME")
}

// secretName checks the single NAME argument. Extra arguments are refused
// without being echoed: they may be the secret itself.
func secretName(ev *events.Emitter, verb string, pos []string) (string, int) {
	switch {
	case len(pos) == 0:
		return "", usageError(ev, fmt.Sprintf("secret %s needs a NAME (%s)", verb, strings.Join(secrets.Names(), ", ")))
	case len(pos) > 1 && verb == "set":
		return "", usageError(ev, "secret set takes only a NAME; pass the value on stdin, never as an argument")
	case len(pos) > 1:
		return "", usageError(ev, "secret delete takes only a NAME")
	case !secrets.Valid(pos[0]):
		return "", usageError(ev, fmt.Sprintf("unknown secret name; use one of %s", strings.Join(secrets.Names(), ", ")))
	}
	return pos[0], exitOK
}

func cmdSecretSet(ctx context.Context, a *app, ev *events.Emitter, args []string) int {
	const usage = "scriptcast secret set NAME   (value on stdin)"
	fs := newFlagSet("secret set")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	name, code := secretName(ev, "set", pos)
	if code != exitOK {
		return code
	}
	if a.stdinIsTTY() {
		fmt.Fprintf(a.stderr, "Paste the value for %s, then press Return and Ctrl-D:\n", name)
	}
	data, err := io.ReadAll(io.LimitReader(a.stdin, secrets.MaxValueLen+1))
	if err != nil {
		return failure(ev, "cannot read stdin: "+err.Error())
	}
	if len(data) > secrets.MaxValueLen {
		return usageError(ev, fmt.Sprintf("the value on stdin is longer than %d bytes", secrets.MaxValueLen))
	}
	value := strings.TrimSpace(string(data))
	ev.AddSecret(value)
	if value == "" {
		return usageError(ev, fmt.Sprintf("no value on stdin; for example: printf '%%s' \"$VALUE\" | scriptcast secret set %s", name))
	}

	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	if store.Warning != "" {
		ev.Warn(store.Warning + ". " + store.Detail)
	}
	if store.EnvOverride(name) {
		ev.Warn(fmt.Sprintf("%s is set in the environment and overrides the stored value", secrets.EnvVar(name)))
	}
	if err := store.Set(ctx, name, value); err != nil {
		return failure(ev, fmt.Sprintf("could not save %s: %v", name, err))
	}
	ev.Log(fmt.Sprintf("Saved %s in %s.", name, store.Backend.Describe()))
	return exitOK
}

func cmdSecretDelete(ctx context.Context, a *app, ev *events.Emitter, args []string) int {
	const usage = "scriptcast secret delete NAME"
	fs := newFlagSet("secret delete")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return flagError(a, ev, usage, err)
	}
	name, code := secretName(ev, "delete", pos)
	if code != exitOK {
		return code
	}
	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	if err := store.Delete(ctx, name); err != nil {
		return failure(ev, fmt.Sprintf("could not delete %s: %v", name, err))
	}
	ev.Log(fmt.Sprintf("Deleted %s from %s.", name, store.Backend.Describe()))
	if store.EnvOverride(name) {
		ev.Warn(fmt.Sprintf("%s is still set in the environment", secrets.EnvVar(name)))
	}
	return exitOK
}
