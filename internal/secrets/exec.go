package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// opTimeout bounds one helper call. It is long because KWallet or the
// Keychain may show an unlock prompt that waits for the user.
const opTimeout = 2 * time.Minute

type toolResult struct {
	stdout []byte
	stderr []byte
	code   int
}

// runTool runs a keychain helper. stdin, the only channel that may carry a
// secret, is nil for calls that send none. The helper's environment is ours
// minus every SCRIPTCAST_SECRET_* variable. A non-zero exit is reported in
// code, not err; err means the helper could not run or did not finish.
func runTool(ctx context.Context, bin string, args []string, stdin []byte) (toolResult, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = childEnv(os.Environ())
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	res := toolResult{stdout: out.Bytes(), stderr: errb.Bytes()}
	if ctx.Err() != nil {
		return res, fmt.Errorf("%s did not finish: %w", filepath.Base(bin), ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.code = exitErr.ExitCode()
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("cannot run %s: %w", filepath.Base(bin), err)
	}
	return res, nil
}

// childEnv drops secret overrides, whatever their case.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), EnvPrefix) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// scrub turns helper stderr into a short message with the given secrets removed.
func scrub(stderr []byte, secrets ...string) string {
	s := strings.TrimSpace(string(stderr))
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	if s == "" {
		s = "no details"
	}
	return s
}

// ChildEnv returns this process's environment minus every
// SCRIPTCAST_SECRET_* variable, for any child process the core starts
// (such as the browser opener).
func ChildEnv() []string { return childEnv(os.Environ()) }
