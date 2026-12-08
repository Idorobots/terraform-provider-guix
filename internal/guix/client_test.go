// SPDX-License-Identifier: MPL-2.0

package guix

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type recordingRunner struct {
	t          *testing.T
	calls      int
	definition string
}

func (r *recordingRunner) Run(_ context.Context, dir, binary string, args ...string) (string, string, error) {
	r.calls++
	if binary != "guix" || args[0] != "time-machine" || args[1] != "-C" {
		r.t.Fatalf("not a pinned invocation: %s %v", binary, args)
	}
	if contents, err := os.ReadFile(filepath.Join(dir, "modules", "example.scm")); err != nil || string(contents) != "module" {
		r.t.Fatalf("missing source bundle: %q %v", contents, err)
	}
	if args[4] == "deploy" {
		contents, err := os.ReadFile(filepath.Join(dir, "machines.scm"))
		if err != nil {
			r.t.Fatal(err)
		}
		r.definition = string(contents)
		info, err := os.Stat(filepath.Join(dir, "identity"))
		if err != nil || info.Mode().Perm() != 0600 {
			r.t.Fatalf("private identity permissions: %v %v", info, err)
		}
	}
	return "/gnu/store/00000000000000000000000000000000-system\n", "diagnostics stay off stdout", nil
}

type runnerFunc func(context.Context, string, string, ...string) (string, string, error)

func (f runnerFunc) Run(ctx context.Context, dir, binary string, args ...string) (string, string, error) {
	return f(ctx, dir, binary, args...)
}

func TestGuixSubcommandLoadPath(t *testing.T) {
	source := Source{Configuration: "(operating-system)", Channels: "pinned", System: "x86_64-linux"}
	stopped := errors.New("stop before executing Guix")
	tests := []struct {
		name    string
		command string
		action  string
		invoke  func(Client) error
	}{
		{"image", "system", "image", func(c Client) error {
			_, _, err := c.BuildImage(t.Context(), source, "mbr-raw", "", filepath.Join(t.TempDir(), "image"))
			return err
		}},
		{"build", "system", "build", func(c Client) error {
			_, err := c.BuildSystem(t.Context(), source, filepath.Join(t.TempDir(), "system"))
			return err
		}},
		{"deploy", "deploy", "", func(c Client) error {
			return c.Deploy(t.Context(), source, Destination{IdentityFile: "/tmp/identity"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			runner := runnerFunc(func(_ context.Context, dir, binary string, args ...string) (string, string, error) {
				called = true
				want := []string{"time-machine", "-C", filepath.Join(dir, "channels.scm"), "--", tt.command, "-L", dir}
				if tt.action != "" {
					want = append(want, tt.action)
				}
				if binary != "guix" || len(args) < len(want) || !slices.Equal(args[:len(want)], want) {
					t.Fatalf("invalid Guix command: %s %v; want guix %v ...", binary, args, want)
				}
				if tt.action == "image" && !slices.Contains(args, "--verbosity=3") {
					t.Fatal("image build does not enable live builder output")
				}
				return "", "", stopped
			})
			if err := tt.invoke(Client{Runner: runner}); !called || !errors.Is(err, stopped) {
				t.Fatalf("command was not checked or runner error was lost: called=%t err=%v", called, err)
			}
		})
	}
}

func TestImageArchitectureArguments(t *testing.T) {
	for _, tc := range []struct {
		name, target, want, absent string
	}{
		{"native", "", "--system=aarch64-linux", "--target="},
		{"cross", "aarch64-linux-gnu", "--target=aarch64-linux-gnu", "--system="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stopped := errors.New("stop")
			called := false
			runner := runnerFunc(func(_ context.Context, _ string, _ string, args ...string) (string, string, error) {
				called = true
				if !slices.Contains(args, tc.want) {
					t.Fatalf("missing %s in %v", tc.want, args)
				}
				for _, arg := range args {
					if strings.HasPrefix(arg, tc.absent) {
						t.Fatalf("unexpected %s in %v", arg, args)
					}
				}
				return "", "", stopped
			})
			_, _, err := (Client{Runner: runner}).BuildImage(t.Context(), Source{System: "aarch64-linux"}, "rpi-raw", tc.target, filepath.Join(t.TempDir(), "image"))
			if !called || !errors.Is(err, stopped) {
				t.Fatalf("runner not called or error lost: %v", err)
			}
		})
	}
}

func TestOptionalImageType(t *testing.T) {
	for _, configuration := range []string{"(operating-system ...)", "(image ...)"} {
		for _, imageType := range []string{"", "efi-raw"} {
			t.Run(configuration+"/"+imageType, func(t *testing.T) {
				stopped := errors.New("stop before building")
				runner := runnerFunc(func(_ context.Context, dir, _ string, args ...string) (string, string, error) {
					contents, err := os.ReadFile(filepath.Join(dir, "specification.scm"))
					if err != nil || string(contents) != configuration {
						t.Fatalf("configuration was not preserved: %v", err)
					}
					var options []string
					for _, arg := range args {
						if strings.HasPrefix(arg, "--image-type") {
							options = append(options, arg)
						}
					}
					if imageType == "" && len(options) != 0 || imageType != "" && !slices.Equal(options, []string{"--image-type=" + imageType}) {
						t.Fatalf("unexpected image type options: %v", options)
					}
					return "", "", stopped
				})
				_, _, err := (Client{Runner: runner}).BuildImage(t.Context(), Source{Configuration: configuration}, imageType, "", filepath.Join(t.TempDir(), "image"))
				if !errors.Is(err, stopped) {
					t.Fatalf("runner error lost: %v", err)
				}
			})
		}
	}
}

func TestPinnedDeploymentAndWorkspaceCleanup(t *testing.T) {
	runner := &recordingRunner{t: t}
	client := Client{Runner: runner}
	source := Source{Configuration: "(operating-system)", Channels: "pinned", System: "x86_64-linux", Files: map[string]string{"modules/example.scm": "module"}}
	_, err := client.BuildSystem(t.Context(), source, filepath.Join(t.TempDir(), "system"))
	if err != nil {
		t.Fatal(err)
	}
	err = client.Deploy(t.Context(), source, Destination{Address: "192.0.2.1", User: "root", Port: 22, PrivateKey: "private", HostKey: "ssh-ed25519 public"})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"managed-host-environment-type", `(host-name "192.0.2.1")`, `(host-key "ssh-ed25519 public")`, `(port 22)`} {
		if !strings.Contains(runner.definition, expected) {
			t.Fatalf("missing %s in %s", expected, runner.definition)
		}
	}
	// The definition embeds its isolated workspace; that directory must be gone.
	for _, line := range strings.Split(runner.definition, "\n") {
		if strings.Contains(line, "(identity ") {
			path := strings.Split(line, `"`)[1]
			if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("temporary identity retained: %v", err)
			}
		}
	}
}

func TestSourceIsolationAndDigest(t *testing.T) {
	for _, path := range []string{"../escape", "/absolute", "a/../../escape", "a/../b", "specification.scm", "configuration.scm", "channels.scm/nested", "machines.scm", "identity"} {
		t.Run(path, func(t *testing.T) {
			_, err := workspace(Source{Files: map[string]string{path: "bad"}})
			if err == nil {
				t.Fatal("accepted unsafe source path")
			}
		})
	}
	a := Source{Files: map[string]string{"b": "2", "a": "1"}}
	b := Source{Files: map[string]string{"a": "1", "b": "2"}}
	if a.Digest() != b.Digest() {
		t.Fatal("digest depends on map iteration")
	}
	b.Files["a"] = "changed"
	if a.Digest() == b.Digest() {
		t.Fatal("supporting file change ignored")
	}
	if a.ImageDigest("") != a.Digest() || a.ImageDigest("aarch64-linux-gnu") == a.ImageDigest("") || a.ImageDigest("aarch64-linux-gnu") == a.ImageDigest("arm-linux-gnueabihf") {
		t.Fatal("image digest does not track cross target while preserving native digest")
	}
	if SchemeString("\"\\\n") != `"\"\\\n"` {
		t.Fatal("invalid Scheme quoting")
	}
}

func TestCommandCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := (ExecRunner{}).Run(ctx, "", "sh", "-c", "sleep 30 & wait")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("process group did not cancel: %v", err)
	}
}
