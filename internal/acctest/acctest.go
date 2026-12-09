// Package acctest runs a real Orbit server for acceptance tests.
//
// Start builds orbit from the application checkout ($ORBIT_APP_DIR, default
// ../orbit next to this repository) or uses a prebuilt binary
// ($ORBIT_APP_BIN). It creates the first administrator and a root API token
// with the orbit CLI (`orbit admin bootstrap`, `orbit admin token create`),
// then starts `orbit serve` on a free loopback port with a temporary data
// directory. Pulse and Telegram stay off and nothing contacts the network.
// The provider reads the URL and token from ORBIT_URL and ORBIT_TOKEN.
package acctest

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// Server is a running orbit process.
type Server struct {
	URL   string
	Token string
	// Client acts like a person using the app or API outside Terraform.
	Client *client.Client

	cmd     *exec.Cmd
	dir     string
	bin     string
	env     []string
	logFile *os.File
}

// adminPassword is a test-only credential for the throwaway server.
const adminPassword = "acceptance-test-password" //nolint:gosec // throwaway test server

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// Start launches the server. Call Stop when done.
func Start(ctx context.Context) (*Server, error) {
	dir, err := os.MkdirTemp("", "orbit-acc-")
	if err != nil {
		return nil, err
	}
	s := &Server{dir: dir}
	if err := s.start(ctx); err != nil {
		s.Stop()
		return nil, err
	}
	return s, nil
}

func (s *Server) start(ctx context.Context) error {
	s.bin = os.Getenv("ORBIT_APP_BIN")
	if s.bin == "" {
		app := os.Getenv("ORBIT_APP_DIR")
		if app == "" {
			app = filepath.Join(repoRoot(), "..", "orbit")
		}
		s.bin = filepath.Join(s.dir, "orbit")
		build := exec.CommandContext(ctx, "go", "build", "-o", s.bin, "./cmd/orbit")
		build.Dir = app
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			return fmt.Errorf("build orbit in %s: %w\n%s", app, err, out)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := l.Addr().String()
	_ = l.Close()
	s.URL = "http://" + addr
	data := filepath.Join(s.dir, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	s.env = append(cleanEnv(),
		"ORBIT_ENV_FILE="+filepath.Join(s.dir, "none.env"),
		"ORBIT_HTTP_LISTEN="+addr,
		"ORBIT_HTTP_PUBLIC_URL="+s.URL,
		"ORBIT_HTTP_MANAGEMENT_LISTEN=",
		"ORBIT_DATABASE_PATH="+filepath.Join(data, "orbit.db"),
		"ORBIT_STORAGE_PATH="+filepath.Join(data, "blobs"),
		"ORBIT_EVENTS_PULSE_ENABLED=false",
		"ORBIT_TELEGRAM_ENABLED=false",
		"ORBIT_LOG_LEVEL=warn",
	)
	if err := os.WriteFile(filepath.Join(s.dir, "none.env"), nil, 0o600); err != nil {
		return err
	}
	if _, err := s.orbit(ctx, []string{"ORBIT_ADMIN_PASSWORD=" + adminPassword}, "admin", "bootstrap", "--username", "admin", "--display-name", "Admin"); err != nil {
		return err
	}
	tok, err := s.orbit(ctx, nil, "admin", "token", "create", "--username", "admin", "--name", "terraform-acc", "--root")
	if err != nil {
		return err
	}
	s.Token = strings.TrimSpace(tok)
	if !strings.HasPrefix(s.Token, "orb_") {
		return fmt.Errorf("orbit admin token create printed no orb_ token")
	}
	if s.logFile, err = os.Create(filepath.Join(s.dir, "server.log")); err != nil {
		return err
	}
	s.cmd = exec.Command(s.bin, "serve") //nolint:gosec // test binary
	s.cmd.Dir, s.cmd.Env, s.cmd.Stdout, s.cmd.Stderr = s.dir, s.env, s.logFile, s.logFile
	if err := s.cmd.Start(); err != nil {
		return err
	}
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	s.Client, err = client.New(client.Options{URL: s.URL, Token: s.Token, UserAgent: "acctest"})
	return err
}

// TokenFor creates an API token with items.read and items.write for an
// existing user, so a test can act as
// that user.
func (s *Server) TokenFor(ctx context.Context, username string) (string, error) {
	out, err := s.orbit(ctx, nil, "admin", "token", "create", "--username", username, "--name", "terraform-acc-"+username, "--grants", "items.read,items.write")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// cleanEnv drops ORBIT_* variables from the caller's environment so a
// developer's own settings cannot leak into the test server.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ORBIT_") {
			out = append(out, kv)
		}
	}
	return out
}

func (s *Server) orbit(ctx context.Context, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, s.bin, args...) //nolint:gosec // test binary
	cmd.Dir = s.dir
	cmd.Env = append(append([]string{}, s.env...), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("orbit %s: %w\n%s", strings.Join(args[:2], " "), err, stderr.String())
	}
	return stdout.String(), nil
}

func (s *Server) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(s.URL + "/readyz") //nolint:noctx // loopback poll
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("server not ready; log:\n%s", s.Log())
}

// Log returns the server log tail (for failure messages).
func (s *Server) Log() string {
	if s.logFile == nil {
		return ""
	}
	b, _ := os.ReadFile(s.logFile.Name())
	var keep []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		keep = append(keep, sc.Text())
	}
	if len(keep) > 50 {
		keep = keep[len(keep)-50:]
	}
	return strings.Join(keep, "\n")
}

// Stop terminates the server and removes its data.
func (s *Server) Stop() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = s.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = s.cmd.Process.Kill()
		}
	}
	if s.logFile != nil {
		_ = s.logFile.Close()
	}
	if os.Getenv("ORBIT_ACC_KEEP") == "" {
		_ = os.RemoveAll(s.dir)
	}
}
