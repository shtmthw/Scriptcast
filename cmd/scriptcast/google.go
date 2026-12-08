package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

const authGoogleUsage = "scriptcast auth google [--client-json PATH] [--json]\n  scriptcast auth google --logout [--json]"

func cmdAuth(ctx context.Context, a *app, args []string) int {
	if len(args) > 0 && args[0] == "google" {
		return cmdAuthGoogle(ctx, a, args[1:])
	}
	ev := events.New(a.stdout, a.stderr, hasJSONFlag(args))
	return usageError(ev, "auth needs a service (google)\nUsage:\n  "+authGoogleUsage)
}

// authGoogleData is the result of `auth google --json`.
type authGoogleData struct {
	Connected bool   `json:"connected"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`  // drive.file or drive
	Client    string `json:"client"` // imported or built_in
}

// logoutData is the result of `auth google --logout --json`.
type logoutData struct {
	Connected    bool   `json:"connected"` // always false afterwards
	WasConnected bool   `json:"was_connected"`
	Revoked      bool   `json:"revoked"`
	RevokeError  string `json:"revoke_error,omitempty"`
}

func cmdAuthGoogle(ctx context.Context, a *app, args []string) int {
	fs := newFlagSet("auth google")
	jsonOut := jsonFlag(fs)
	clientJSON := fs.String("client-json", "", "import a Desktop app client_secret.json")
	logout := fs.Bool("logout", false, "revoke the Google token and delete it")
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return flagError(a, ev, authGoogleUsage, err)
	}
	switch {
	case len(pos) > 0:
		return usageError(ev, "auth google takes no arguments\nUsage:\n  "+authGoogleUsage)
	case *logout && *clientJSON != "":
		return usageError(ev, "--logout and --client-json cannot be used together")
	case *logout:
		return authGoogleLogout(ctx, a, ev)
	}
	return authGoogleConnect(ctx, a, ev, *clientJSON)
}

// googleFailure reports a Google error with its GUI code and returns 1.
func googleFailure(ctx context.Context, ev *events.Emitter, err error) int {
	msg := err.Error()
	if ctx.Err() != nil {
		msg = "Cancelled"
	}
	ev.Error(google.ErrorCode(err), msg)
	ev.Done(false)
	return exitFailed
}

func authGoogleConnect(ctx context.Context, a *app, ev *events.Emitter, clientJSON string) int {
	cfg, path, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	endpoints, err := google.EndpointsFromEnv()
	if err != nil {
		return usageError(ev, err.Error())
	}
	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	if store.Warning != "" {
		ev.Warn(store.Warning + ". " + store.Detail)
	}

	if clientJSON != "" {
		if code := importClientJSON(ctx, ev, store, &cfg, path, clientJSON); code != exitOK {
			return code
		}
	}
	client, source, err := google.ResolveClient(ctx, cfg.GoogleClientID, store.Get)
	if err != nil {
		var ge *google.Error
		if errors.As(err, &ge) {
			return usageError(ev, err.Error())
		}
		return failure(ev, err.Error())
	}
	ev.AddSecret(client.Secret)

	oauth := google.NewOAuth(client, endpoints)
	oauth.Secret = ev.AddSecret
	scope := google.Scope(cfg.DriveFullAccess)
	tok, err := oauth.Authorize(ctx, google.AuthOptions{
		Scope: scope,
		OnURL: func(u string) { ev.Emit(events.Event{Type: events.TypeAuthURL, URL: u}) },
		Open:  func(u string) error { return a.openURL(ctx, u) },
		OnOpenError: func(err error) {
			ev.Warn("Could not open the browser (" + err.Error() + "); open the sign-in link yourself")
		},
	})
	if err != nil {
		return googleFailure(ctx, ev, err)
	}

	// Check the new token on Drive before keeping it.
	user, err := google.NewDrive(endpoints, google.StaticToken(tok.AccessToken)).About(ctx)
	if err != nil {
		return googleFailure(ctx, ev, err)
	}
	if err := store.Set(ctx, secrets.GoogleToken, tok.JSON()); err != nil {
		return failure(ev, "signed in, but could not save google_token: "+err.Error())
	}
	if store.EnvOverride(secrets.GoogleToken) {
		ev.Warn(secrets.EnvVar(secrets.GoogleToken) + " is set in the environment and overrides the token just saved")
	}
	data := authGoogleData{Connected: true, Email: user.EmailAddress, Name: user.DisplayName, Scope: google.ShortScope(scope), Client: source}
	ev.Result(data, func(w io.Writer) {
		who := data.Email
		if who == "" {
			who = data.Name
		}
		fmt.Fprintf(w, "Connected as %s\n", who)
		if scope == google.ScopeDrive {
			fmt.Fprintln(w, "Drive access: full (drive)")
		} else {
			fmt.Fprintln(w, "Drive access: only the files and folders Scriptcast creates (drive.file)")
		}
	})
	ev.Done(true)
	return exitOK
}

// maxClientJSON bounds client_secret.json; real ones are under 1 KB.
const maxClientJSON = 64 << 10

// importClientJSON saves the client ID to the config and the secret to the
// keychain. It never repeats the file's contents.
func importClientJSON(ctx context.Context, ev *events.Emitter, store *secrets.Store, cfg *config.Config, cfgPath, file string) int {
	f, err := os.Open(file)
	if err != nil {
		return usageError(ev, "cannot open the client JSON: "+err.Error())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxClientJSON+1))
	f.Close()
	if err != nil {
		return usageError(ev, "cannot read the client JSON: "+err.Error())
	}
	if len(data) > maxClientJSON {
		return usageError(ev, file+" is too large to be a client_secret.json")
	}
	client, err := google.ParseClientJSON(data)
	if err != nil {
		return usageError(ev, file+": "+err.Error())
	}
	ev.AddSecret(client.Secret)
	if err := cfg.Set("google_client_id", client.ID); err != nil {
		return usageError(ev, file+": "+err.Error())
	}
	if err := store.Set(ctx, secrets.GoogleClientSecret, client.Secret); err != nil {
		return failure(ev, "could not save google_client_secret: "+err.Error())
	}
	if err := config.Save(cfgPath, *cfg); err != nil {
		return failure(ev, fmt.Sprintf("cannot save %s: %v", cfgPath, err))
	}
	ev.Log("Imported the Google OAuth client from " + file)
	if store.EnvOverride(secrets.GoogleClientSecret) {
		ev.Warn(secrets.EnvVar(secrets.GoogleClientSecret) + " is set in the environment and overrides the imported secret")
	}
	return exitOK
}

// googleAccessPage is where a user removes an app's access by hand.
const googleAccessPage = "https://myaccount.google.com/connections"

// authGoogleLogout revokes the stored token at Google, then deletes it.
// The token is deleted even when the revoke fails, and the result says so.
func authGoogleLogout(ctx context.Context, a *app, ev *events.Emitter) int {
	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	envNote := func() {
		if store.EnvOverride(secrets.GoogleToken) {
			ev.Warn(secrets.EnvVar(secrets.GoogleToken) + " is still set in the environment")
		}
	}
	// The stored token, not an environment override: that one is the
	// user's own and stays untouched.
	raw, err := store.Backend.Get(ctx, secrets.GoogleToken)
	if errors.Is(err, secrets.ErrNotFound) {
		envNote()
		ev.Result(logoutData{}, func(w io.Writer) { fmt.Fprintln(w, "Google Drive was not connected.") })
		ev.Done(true)
		return exitOK
	}
	if err != nil {
		return failure(ev, "cannot read google_token: "+err.Error())
	}
	ev.AddSecret(raw)

	data := logoutData{WasConnected: true}
	if tok, perr := google.ParseToken(raw); perr != nil {
		data.RevokeError = "the stored token was unreadable, so nothing could be revoked"
	} else if endpoints, eerr := google.EndpointsFromEnv(); eerr != nil {
		data.RevokeError = eerr.Error()
	} else {
		ev.AddSecret(tok.AccessToken)
		ev.AddSecret(tok.RefreshToken)
		o := google.NewOAuth(google.Client{}, endpoints)
		o.Secret = ev.AddSecret
		o.MaxRetries = 1 // the user is waiting; Google drops the grant anyway when unused
		t := tok.RefreshToken
		if t == "" {
			t = tok.AccessToken
		}
		if err := o.Revoke(ctx, t); err != nil {
			data.RevokeError = err.Error()
			if ctx.Err() != nil {
				data.RevokeError = "cancelled"
			}
		} else {
			data.Revoked = true
		}
	}

	// Delete even if the revoke failed or was cancelled.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := store.Delete(dctx, secrets.GoogleToken); err != nil {
		msg := "could not delete google_token: " + err.Error()
		if data.Revoked {
			msg += " (the token was revoked at Google, so it no longer works)"
		}
		return failure(ev, msg)
	}
	if data.RevokeError != "" {
		ev.Warn("Could not revoke the Google token at Google (" + data.RevokeError + "). It was deleted from this computer anyway; to remove Scriptcast's access completely, visit " + googleAccessPage)
	}
	envNote()
	ev.Result(data, func(w io.Writer) {
		if data.Revoked {
			fmt.Fprintln(w, "Disconnected Google Drive: the token was revoked at Google and deleted from this computer.")
		} else {
			fmt.Fprintln(w, "Disconnected Google Drive: the token was deleted from this computer, but Google did not confirm the revoke.")
		}
	})
	ev.Done(true)
	return exitOK
}

// openBrowser opens a web link with the desktop's opener, or on macOS a
// whatsapp://send link in the WhatsApp app. Its environment has every
// SCRIPTCAST_SECRET_* variable removed; the link itself holds no secret
// (client ID, state and PKCE challenge are public by design; a
// click-to-chat link holds the message and the folder link).
func openBrowser(_ context.Context, u string) error {
	web := strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
	if !web && !(runtime.GOOS == "darwin" && strings.HasPrefix(u, "whatsapp://send?")) {
		return errors.New("not a web link")
	}
	name := "/usr/bin/open"
	if runtime.GOOS != "darwin" {
		p, err := exec.LookPath("xdg-open")
		if err != nil {
			return errors.New("xdg-open is not installed (it comes with xdg-utils)")
		}
		name = p
	}
	cmd := exec.Command(name, u)
	cmd.Env = secrets.ChildEnv()
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s failed: %v", name, err)
		}
		return nil
	case <-time.After(3 * time.Second):
		return nil // some openers stay running while the browser starts
	}
}
