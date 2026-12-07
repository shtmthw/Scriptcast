package eleven

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/events"
)

// APIError is an answer from ElevenLabs other than 2xx. Error gives a
// plain-language message; Code gives the error code the GUIs map to a button.
type APIError struct {
	HTTPStatus int
	// Status is ElevenLabs' own error name from the body ("detail.status",
	// or "detail.code" in the newer shape), such as "quota_exceeded".
	Status string
	// Upstream is ElevenLabs' message, shortened, with the API key removed.
	Upstream string
	// Attempts counts the tries, retries included.
	Attempts int

	op string
}

func (e *APIError) status() string { return strings.ToLower(e.Status) }

func (e *APIError) missingPermission() bool {
	return strings.Contains(e.status(), "permission") ||
		((e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden) && strings.Contains(strings.ToLower(e.Upstream), "missing the permission"))
}

func (e *APIError) retryable() bool {
	return e.HTTPStatus == http.StatusTooManyRequests || e.HTTPStatus >= 500
}

// Code returns the GUI error code (events.Code*), or "" when no button helps.
func (e *APIError) Code() string {
	s := e.status()
	switch {
	case e.missingPermission():
		return events.CodeElevenAuth
	case strings.Contains(s, "quota") || strings.Contains(s, "credit") || e.HTTPStatus == http.StatusPaymentRequired:
		return events.CodeElevenQuota
	case s == "voice_not_found" || (e.op == opTTS && e.HTTPStatus == http.StatusNotFound && s == ""):
		return events.CodeVoiceNotFound
	case e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden || strings.Contains(s, "api_key"):
		return events.CodeElevenAuth
	}
	return ""
}

func (e *APIError) Error() string {
	var msg string
	switch code := e.Code(); {
	case e.missingPermission():
		msg = "The ElevenLabs API key is missing a permission; in ElevenLabs, allow the key text-to-speech, voices read and user read"
	case code == events.CodeElevenQuota:
		msg = "Not enough ElevenLabs credits for this request"
	case code == events.CodeVoiceNotFound:
		msg = "This ElevenLabs account has no such voice; pick another voice"
	case code == events.CodeElevenAuth:
		msg = "ElevenLabs rejected the API key; paste a new key in Settings, Accounts"
	case e.HTTPStatus == http.StatusTooManyRequests:
		msg = "ElevenLabs is busy (HTTP 429); try again in a few minutes"
	case e.HTTPStatus >= 500:
		msg = fmt.Sprintf("ElevenLabs had a server problem (HTTP %d); try again later", e.HTTPStatus)
	case e.HTTPStatus >= 300 && e.HTTPStatus < 400:
		msg = fmt.Sprintf("ElevenLabs answered with a redirect (HTTP %d), which Scriptcast does not follow; check %s", e.HTTPStatus, BaseURLEnv)
	default:
		msg = fmt.Sprintf("ElevenLabs refused the request (HTTP %d)", e.HTTPStatus)
	}
	if e.Attempts > 1 {
		msg += fmt.Sprintf(", after %d attempts", e.Attempts)
	}
	if e.Upstream != "" {
		msg += ". ElevenLabs said: " + e.Upstream
	}
	return msg
}

// ErrorCode returns the GUI error code carried by err, or "".
func ErrorCode(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

// IsMissingPermission reports whether err says the API key lacks a
// permission, such as user_read for the credits line.
func IsMissingPermission(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.missingPermission()
}

// parseErrorBody reads ElevenLabs' error name and message. It accepts
// {"detail":{"status"|"code":..., "message":...}}, {"detail":"text"},
// FastAPI's {"detail":[{"loc":[...],"msg":...}]}, {"message":...} and
// plain text.
func parseErrorBody(b []byte) (status, msg string) {
	var env struct {
		Detail  json.RawMessage `json:"detail"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(b, &env) == nil {
		if len(env.Detail) > 0 && string(env.Detail) != "null" {
			var s string
			if json.Unmarshal(env.Detail, &s) == nil {
				return "", s
			}
			var obj map[string]any
			if json.Unmarshal(env.Detail, &obj) == nil {
				str := func(k string) string { v, _ := obj[k].(string); return v }
				status = str("status")
				if status == "" {
					status = str("code")
				}
				return status, str("message")
			}
			var list []struct {
				Loc []any  `json:"loc"`
				Msg string `json:"msg"`
			}
			if json.Unmarshal(env.Detail, &list) == nil {
				var parts []string
				for _, it := range list {
					var loc []string
					for _, l := range it.Loc {
						loc = append(loc, fmt.Sprint(l))
					}
					if len(loc) > 0 {
						parts = append(parts, strings.Join(loc, ".")+": "+it.Msg)
					} else {
						parts = append(parts, it.Msg)
					}
				}
				return "", strings.Join(parts, "; ")
			}
		}
		if env.Message != "" {
			return "", env.Message
		}
	}
	if !utf8.Valid(b) {
		return "", ""
	}
	return "", strings.Join(strings.Fields(string(b)), " ")
}

// shorten keeps the first maxUpstream runes of s.
func shorten(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxUpstream {
		return s
	}
	return string([]rune(s)[:maxUpstream]) + "…"
}
