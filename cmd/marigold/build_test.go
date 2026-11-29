package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// AC-00-8: the binary builds with CGO_ENABLED=0, and its main hands the
// arguments, the standard streams and the result of run to the process:
// "version" exits 0 with the version line on stdout, no arguments exit 2 with
// the usage text on stderr.
func TestBinaryBuildsWithoutCgoAndRunsTheDispatcher(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go tool is needed to build the binary: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()

	bin := filepath.Join(t.TempDir(), "marigold")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.CommandContext(ctx, goTool, "build", "-buildvcs=false", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build failed: %v\n%s", err, out)
	}

	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatalf("read the build information of the binary: %v", err)
	}
	if info.Path != "marigold/cmd/marigold" {
		t.Errorf("the binary was built from the package %q, want %q", info.Path, "marigold/cmd/marigold")
	}
	cgo, found := "", false
	for _, s := range info.Settings {
		if s.Key == "CGO_ENABLED" {
			cgo, found = s.Value, true
		}
	}
	if !found || cgo != "0" {
		t.Errorf("build setting CGO_ENABLED = %q (present: %v), want \"0\"", cgo, found)
	}
	version := info.Main.Version
	if version == "" {
		version = "(devel)"
	}

	t.Run("version exits 0", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, bin, "version")
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("marigold version: %v\nstderr: %s", err, stderr.String())
		}
		if want := "marigold " + version + " " + info.GoVersion + "\n"; stdout.String() != want {
			t.Errorf("marigold version wrote %q to stdout, want %q", stdout.String(), want)
		}
		if stderr.Len() != 0 {
			t.Errorf("marigold version wrote %q to stderr, want nothing", stderr.String())
		}
	})

	t.Run("no arguments exit 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("marigold without arguments: error %v, want an exit status of 2", err)
		}
		if exit.ExitCode() != 2 {
			t.Errorf("marigold without arguments exited with %d, want 2\nstderr: %s", exit.ExitCode(), stderr.String())
		}
		if !strings.HasPrefix(stderr.String(), "usage: marigold") {
			t.Errorf("marigold without arguments wrote %q to stderr, want it to begin with %q", stderr.String(), "usage: marigold")
		}
		if stdout.Len() != 0 {
			t.Errorf("marigold without arguments wrote %q to stdout, want nothing", stdout.String())
		}
		if usage := testUsage(t); stderr.String() != usage {
			t.Errorf("marigold without arguments wrote %q to stderr, want the usage text of run: %q", stderr.String(), usage)
		}
	})
}

// testRepoLines reads a file of the repository root, two directories above
// this package, and returns its lines without trailing spaces, tabs and
// carriage returns.
func testRepoLines(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t\r")
	}
	return lines
}

// testCheckLinesInOrder asserts that every line of want occurs in lines, each
// one after the one before it.
func testCheckLinesInOrder(t *testing.T, file string, lines, want []string) {
	t.Helper()
	next := 0
	for _, w := range want {
		found := false
		for i := next; i < len(lines); i++ {
			if lines[i] == w {
				next, found = i+1, true
				break
			}
		}
		if !found {
			t.Errorf("%s: the line %q is missing or out of order (searched from line %d)", file, w, next+1)
		}
	}
}

// AC-00-22: Dockerfile builds ./cmd/marigold in a golang:1.27 stage with
// CGO_ENABLED=0 and ships the binary in the distroless final stage with the
// exec-form entry point ["/marigold"].
func TestDockerfileBuildsAStaticBinaryIntoADistrolessImage(t *testing.T) {
	lines := testRepoLines(t, "Dockerfile")
	testCheckLinesInOrder(t, "Dockerfile", lines, []string{
		"FROM golang:1.27 AS build",
		"ENV CGO_ENABLED=0",
		"RUN go build -trimpath -o /out/marigold ./cmd/marigold",
		"FROM gcr.io/distroless/static-debian12:nonroot",
		"COPY --from=build /out/marigold /marigold",
		`ENTRYPOINT ["/marigold"]`,
	})

	lastFrom := ""
	for _, line := range lines {
		if strings.HasPrefix(line, "FROM ") {
			lastFrom = line
		}
	}
	if want := "FROM gcr.io/distroless/static-debian12:nonroot"; lastFrom != want {
		t.Errorf("Dockerfile: the last FROM line is %q, want the final stage %q", lastFrom, want)
	}
}

// AC-00-22: .dockerignore keeps version control data, local data, environment
// files and the harness out of the build context.
func TestDockerignoreKeepsLocalStateOutOfTheBuildContext(t *testing.T) {
	lines := testRepoLines(t, ".dockerignore")
	for _, want := range []string{".git", ".data", ".env", ".env.*", "harness"} {
		if !slices.Contains(lines, want) {
			t.Errorf(".dockerignore: the pattern line %q is missing", want)
		}
	}
}

// AC-00-22: the CI workflow runs on every push and executes go vet, the race
// tests and the static verifier, in that order.
func TestCIWorkflowRunsVetTestAndVerifyOnEveryPush(t *testing.T) {
	lines := testRepoLines(t, ".github/workflows/ci.yml")

	if !slices.Contains(lines, "on: push") {
		t.Errorf("ci.yml: the line %q is missing", "on: push")
	}

	steps := make([]string, len(lines))
	for i, line := range lines {
		steps[i] = strings.TrimLeft(line, " ")
	}
	testCheckLinesInOrder(t, "ci.yml", steps, []string{
		"- run: go vet ./...",
		"- run: go test -race ./...",
		"- run: go run ./harness/scripts verify -checks static",
	})
}
