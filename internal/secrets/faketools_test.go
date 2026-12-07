package secrets

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Fake "security" (macOS) and "secret-tool" (libsecret) binaries.
//
// fakeTools symlinks this test binary into a temp dir under both names.
// When the test binary starts under one of those names, TestMain runs the
// fake instead of the tests. The fake keeps its items in state.json and logs
// every call (argv, environment, stdin) to calls.jsonl in the same dir, so
// tests can check exactly what a child process could expose to `ps`.
//
// Marker files in the dir change behaviour:
//   no-service   secret-tool fails as if no Secret Service is running
//   drop-writes  security -i accepts writes but stores nothing
//   fail-echo    every call fails and echoes its argv and stdin to stderr

func TestMain(m *testing.M) {
	switch tool := filepath.Base(os.Args[0]); tool {
	case "security", "secret-tool":
		os.Exit(runFakeTool(tool, os.Args[1:]))
	}
	os.Exit(m.Run())
}

type call struct {
	Tool  string   `json:"tool"`
	Args  []string `json:"args"`
	Env   []string `json:"env"`
	Stdin string   `json:"stdin"`
}

func fakeTools(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Under -race every process sleeps 1 s on exit by default; the fakes need not.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	dir := t.TempDir()
	for _, name := range []string{"security", "secret-tool"} {
		if err := os.Symlink(exe, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func setMarker(t *testing.T, dir, marker string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, marker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readCalls(t *testing.T, dir string) []call {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []call
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func runFakeTool(tool string, args []string) int {
	dir := filepath.Dir(os.Args[0])
	stdin, _ := io.ReadAll(os.Stdin)
	logCall(dir, call{Tool: tool, Args: args, Env: os.Environ(), Stdin: string(stdin)})

	if marked(dir, "fail-echo") {
		fmt.Fprintf(os.Stderr, "%s failed: %s %s\n", tool, strings.Join(args, " "), stdin)
		return 1
	}
	if tool == "secret-tool" && marked(dir, "no-service") {
		fmt.Fprintln(os.Stderr, "secret-tool: The name org.freedesktop.secrets was not provided by any .service files")
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage")
		return 2
	}
	state := loadState(dir)
	defer saveState(dir, state)

	if tool == "security" {
		return fakeSecurity(dir, state, args, string(stdin))
	}
	return fakeSecretTool(state, args, string(stdin))
}

func fakeSecurity(dir string, state map[string]string, args []string, stdin string) int {
	switch args[0] {
	case "-i":
		for _, line := range strings.Split(stdin, "\n") {
			f := strings.Fields(line)
			if len(f) == 0 {
				continue
			}
			if f[0] != "add-generic-password" || !slices.Contains(f, "-U") {
				fmt.Fprintf(os.Stderr, "unexpected interactive command %q\n", f[0])
				continue
			}
			if !marked(dir, "drop-writes") {
				state[opt(f, "-s")+"/"+opt(f, "-a")] = opt(f, "-w")
			}
		}
		return 0
	case "find-generic-password":
		v, ok := state[opt(args, "-s")+"/"+opt(args, "-a")]
		if !ok {
			fmt.Fprintln(os.Stderr, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.")
			return 44
		}
		if slices.Contains(args, "-w") {
			fmt.Println(v)
		} else {
			fmt.Println(`keychain: "/Users/test/Library/Keychains/login.keychain-db"`)
			fmt.Println(`class: "genp"`)
		}
		return 0
	case "delete-generic-password":
		key := opt(args, "-s") + "/" + opt(args, "-a")
		if _, ok := state[key]; !ok {
			fmt.Fprintln(os.Stderr, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.")
			return 44
		}
		delete(state, key)
		fmt.Println("password has been deleted.")
		return 0
	}
	fmt.Fprintf(os.Stderr, "security: unknown command %q\n", args[0])
	return 2
}

func fakeSecretTool(state map[string]string, args []string, stdin string) int {
	attrs := args[1:]
	if args[0] == "store" {
		if len(attrs) == 0 || !strings.HasPrefix(attrs[0], "--label=") {
			fmt.Fprintln(os.Stderr, "secret-tool: must specify a label")
			return 2
		}
		attrs = attrs[1:]
	}
	if len(attrs)%2 != 0 {
		fmt.Fprintln(os.Stderr, "secret-tool: attributes must be pairs")
		return 2
	}
	pairs := map[string]string{}
	for i := 0; i < len(attrs); i += 2 {
		pairs[attrs[i]] = attrs[i+1]
	}
	key := pairs["service"] + "/" + pairs["account"]
	switch args[0] {
	case "store":
		state[key] = stdin
		return 0
	case "lookup":
		v, ok := state[key]
		if !ok {
			return 1
		}
		os.Stdout.WriteString(v) // no newline when stdout is not a terminal
		return 0
	case "clear":
		delete(state, key)
		return 0
	}
	fmt.Fprintf(os.Stderr, "secret-tool: unknown command %q\n", args[0])
	return 2
}

func opt(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func marked(dir, marker string) bool {
	_, err := os.Stat(filepath.Join(dir, marker))
	return err == nil
}

func loadState(dir string) map[string]string {
	m := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	return m
}

func saveState(dir string, m map[string]string) {
	data, _ := json.Marshal(m)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600)
}

func logCall(dir string, c call) {
	data, _ := json.Marshal(c)
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(data, '\n'))
}
