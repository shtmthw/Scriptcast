// Package eleven talks to ElevenLabs: it lists voices and models, reads the
// account's credits, and voices a script in chunked, stitched text-to-speech
// requests whose MP3 answers it joins into one file.
//
// The API key travels only in the xi-api-key header. It is never put in a
// URL, never follows a redirect, and is removed from any error text.
package eleven

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
)

const (
	// DefaultBaseURL is the ElevenLabs API.
	DefaultBaseURL = "https://api.elevenlabs.io"
	// BaseURLEnv overrides DefaultBaseURL, for tests and the regional
	// (data residency) API hosts.
	BaseURLEnv = "SCRIPTCAST_ELEVENLABS_BASE_URL"

	// DefaultModel is what ElevenLabs uses when no model_id is sent.
	DefaultModel = "eleven_multilingual_v2"
	// DefaultOutputFormat works on every plan; 192 kbps needs Creator or higher.
	DefaultOutputFormat = "mp3_44100_128"

	// MaxRetries is how often a 429 or 5xx answer is retried.
	MaxRetries = 3
	// MaxRetryWait caps one wait between attempts, whatever Retry-After asks.
	MaxRetryWait = 2 * time.Minute

	listTimeout   = time.Minute // per attempt, for the GET calls
	maxJSONBytes  = 16 << 20
	maxAudioBytes = 64 << 20 // one request's MP3; 5,000 characters is about 6 MB at 192 kbps
	maxErrorBytes = 64 << 10
	maxUpstream   = 300 // runes of ElevenLabs' own error text kept in messages
)

// ErrBadAPIKey means New was given an empty or malformed API key.
var ErrBadAPIKey = errors.New("unusable ElevenLabs API key")

// BaseURLFromEnv returns $SCRIPTCAST_ELEVENLABS_BASE_URL, else DefaultBaseURL.
func BaseURLFromEnv() string {
	if v := strings.TrimSpace(os.Getenv(BaseURLEnv)); v != "" {
		return v
	}
	return DefaultBaseURL
}

// Client calls the ElevenLabs API with one API key. Set the exported fields
// before use; a Client is safe for sequential use.
type Client struct {
	// HTTP has timeouts and never follows redirects.
	HTTP *http.Client
	// MaxRetries is how often a 429 or 5xx answer is retried.
	MaxRetries int
	// Sleep waits between attempts; it returns early with ctx's error.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now dates request IDs for stitching and reads Retry-After dates.
	Now func() time.Time
	// Log, when set, receives a line for every retry.
	Log func(msg string)

	base string
	key  string
}

// New returns a Client for baseURL (empty means DefaultBaseURL). The base
// URL must use https, or http to a loopback address for tests.
func New(baseURL, apiKey string) (*Client, error) {
	base, err := checkBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, fmt.Errorf("%w: it is empty", ErrBadAPIKey)
	}
	for _, r := range key {
		if r < 0x21 || r == 0x7f {
			// Do not repeat the key.
			return nil, fmt.Errorf("%w: it contains spaces or control characters; paste it again", ErrBadAPIKey)
		}
	}
	return &Client{
		HTTP:       newHTTPClient(),
		MaxRetries: MaxRetries,
		Sleep:      sleep,
		Now:        time.Now,
		base:       base,
		key:        key,
	}, nil
}

func checkBaseURL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultBaseURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%q is not an ElevenLabs API address such as %s", raw, DefaultBaseURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("the ElevenLabs API address %q must use https", raw)
		}
	default:
		return "", fmt.Errorf("the ElevenLabs API address %q must use https", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newHTTPClient() *http.Client {
	return &http.Client{
		// A 5,000-character request can take a minute or more to voice.
		Timeout: 5 * time.Minute,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 4 * time.Minute,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
			MaxIdleConns:          4,
			ForceAttemptHTTP2:     true,
		},
		// Go forwards custom headers such as xi-api-key on redirects, even
		// to other hosts, so no redirect is followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now()
}

func (c *Client) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(c.redact(fmt.Sprintf(format, args...)))
	}
}

// redact removes the API key from text that came from outside.
func (c *Client) redact(s string) string {
	if c.key == "" {
		return s
	}
	return strings.ReplaceAll(s, c.key, "[redacted]")
}

// request is one API call.
type request struct {
	method  string
	path    string // escaped path after the base URL, starting with "/"
	query   url.Values
	body    any // sent as JSON when not nil
	accept  string
	timeout time.Duration // per attempt; 0 leaves only the client's timeout
	op      string        // opTTS, or the path of a GET
}

const opTTS = "text-to-speech"

// do sends r, retrying 429 and 5xx answers up to MaxRetries times, and hands
// a 2xx response to handle. Any other answer becomes an *APIError. A
// cancelled ctx returns ctx's error.
func (c *Client) do(ctx context.Context, r request, handle func(*http.Response) error) error {
	var payload []byte
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return err
		}
		payload = b
	}
	target := c.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	retries := max(c.MaxRetries, 0)
	for attempt := 1; ; attempt++ {
		apiErr, retryAfter, err := c.attempt(ctx, r, target, payload, attempt, handle)
		if err != nil || apiErr == nil {
			return err
		}
		if !apiErr.retryable() || attempt > retries {
			return apiErr
		}
		wait := c.retryWait(retryAfter, attempt)
		c.logf("ElevenLabs answered HTTP %d; trying again in %s (attempt %d of %d)", apiErr.HTTPStatus, wait, attempt+1, retries+1)
		if err := c.sleepCtx(ctx, wait); err != nil {
			return err
		}
	}
}

func (c *Client) sleepCtx(ctx context.Context, d time.Duration) error {
	if c.Sleep == nil {
		return sleep(ctx, d)
	}
	return c.Sleep(ctx, d)
}

// attempt makes one HTTP request. It returns the API error for a non-2xx
// answer (with its Retry-After header), or the error of handle or the network.
func (c *Client) attempt(ctx context.Context, r request, target string, payload []byte, n int, handle func(*http.Response) error) (*APIError, string, error) {
	actx := ctx
	if r.timeout > 0 {
		var cancel context.CancelFunc
		actx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(actx, r.method, target, body)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("xi-api-key", c.key)
	req.Header.Set("Accept", r.accept)
	req.Header.Set("User-Agent", "scriptcast/"+buildinfo.Version)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = newHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("cannot reach ElevenLabs (%s); check the internet connection", c.redact(netReason(err)))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBytes))
		resp.Body.Close()
	}()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := handle(resp); err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", err
		}
		return nil, "", nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	status, msg := parseErrorBody(raw)
	return &APIError{
		HTTPStatus: resp.StatusCode,
		Status:     status,
		Upstream:   shorten(c.redact(msg)),
		Attempts:   n,
		op:         r.op,
	}, resp.Header.Get("Retry-After"), nil
}

// netReason is the network error without the "Get <url>:" prefix.
func netReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "no answer in time"
	}
	return err.Error()
}

// retryWait honours Retry-After (seconds or an HTTP date) when it asks for
// a positive wait, else backs off 1 s, 2 s, 4 s. It never exceeds MaxRetryWait.
func (c *Client) retryWait(retryAfter string, attempt int) time.Duration {
	wait := time.Second << (attempt - 1)
	ra := strings.TrimSpace(retryAfter)
	if secs, err := strconv.Atoi(ra); err == nil {
		if secs > 0 {
			wait = time.Duration(min(secs, int(MaxRetryWait/time.Second))) * time.Second
		}
	} else if t, err := http.ParseTime(ra); err == nil {
		if d := t.Sub(c.now()); d > 0 {
			wait = d
		}
	}
	return min(wait, MaxRetryWait)
}

// getJSON GETs path and decodes the JSON answer into v.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, v any) error {
	r := request{method: http.MethodGet, path: path, query: query, accept: "application/json", timeout: listTimeout, op: path}
	return c.do(ctx, r, func(resp *http.Response) error {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(v); err != nil {
			return fmt.Errorf("cannot read the ElevenLabs answer to %s: %v", path, err)
		}
		return nil
	})
}
