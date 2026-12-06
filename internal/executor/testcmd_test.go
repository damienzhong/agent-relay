package executor

import "testing"

func TestRecognizeTest(t *testing.T) {
	const code = 3 // the command line's exit code as the executor reports it
	for _, c := range []struct {
		cmd   string
		label string
		known bool // ExitCode is code, not ExitUnknown
	}{
		{"go test ./...", "go test", true},
		{"cd pkg && CGO_ENABLED=0 go test -run TestX ./... 2>&1", "go test", true},
		{"go build ./... && go test ./...", "go test", true},
		{"go -C sub test ./...", "go test", true},
		{"/usr/local/go/bin/go test -count=1 ./internal/...", "go test", true},
		{"npm test", "npm test", true},
		{"npm t", "npm test", true},
		{"npm --prefix web run test -- --watch=false", "npm run test", true},
		{"npm run test:unit", "npm run test", true},
		{"pnpm --filter web test", "pnpm test", true},
		{"pnpm run test", "pnpm run test", true},
		{"yarn test", "yarn test", true},
		{"yarn run test", "yarn run test", true},
		{"bun test", "bun test", true},
		{"pytest -q tests/", "pytest", true},
		{"python -m pytest -x", "python -m pytest", true},
		{"python3.12 -X dev -m pytest", "python -m pytest", true},
		{"python3 -m unittest discover", "python -m unittest", true},
		{"uv run --with pytest-cov pytest", "pytest", true},
		{"poetry run pytest", "pytest", true},
		{"make test", "make test", true},
		{"make -C backend -j 4 GOFLAGS=-v test", "make test", true},
		{"cargo test --workspace", "cargo test", true},
		{"cargo +nightly test", "cargo test", true},
		{"npx --yes jest --ci", "jest", true},
		{"npx vitest run", "vitest", true},
		{"env -u GOFLAGS GOWORK=off go test ./...", "go test", true},
		{"timeout -s KILL 600 go test ./...", "go test", true},
		{"time go test ./...", "go test", true},
		{"exec go test ./...", "go test", true},
		{"(cd a && go test ./...)", "go test", true},
		{"{ go vet ./...; go test ./...; }", "go test", true},
		{`bash -lc "cd x && cargo test"`, "cargo test", true},
		{`/bin/zsh -c 'go test ./... | tail -5'`, "go test", false},
		{"cat input | go test ./...", "go test", true},
		// Compound lines: the last test command counts.
		{"npm test && pytest", "pytest", true},
		{"go test ./a; make test", "make test", true},
		{"pytest; go build ./...", "pytest", false},
		// The exit code belongs to another command.
		{"go test ./... | tail -n 20", "go test", false},
		{"go test ./... 2>&1 | tee test.log", "go test", false},
		{"go test ./...; echo done", "go test", false},
		{"go test ./... || true", "go test", false},
		{"go test ./... && echo ok", "go test", false},
		{"! go test ./...", "go test", false},
		{"go test ./... &", "go test", false},
		{"if go test ./...; then echo ok; fi", "go test", false},
		{"for p in a b; do go test ./$p; done", "go test", false},
		// Not test commands.
		{"go build ./...", "", false},
		{"go vet ./... && golangci-lint run", "", false},
		{"go tool cover -html=c.out", "", false},
		{"npm install", "", false},
		{"npm run build", "", false},
		{"npm run testing", "", false},
		{"yarn workspace web build", "", false},
		{"make", "", false},
		{"make build test-unit", "", false},
		{"cargo build --tests", "", false},
		{"echo go test", "", false},
		{"git commit -m 'go test'", "", false},
		{`grep -rn "npm test" .`, "", false},
		{"cat test.txt", "", false},
		{"ls test", "", false},
		{"python script.py -m pytest", "", false},
		{"python -c 'import pytest'", "", false},
		{"python -m pip install pytest", "", false},
		{`"$GO" test ./...`, "", false},
		{"$(which go) test ./...", "", false},
		{"bash script.sh test", "", false},
		{"command -v go", "", false},
		{"", "", false},
		{"go test 'unclosed", "", false},
	} {
		got := RecognizeTest(c.cmd, code)
		switch {
		case c.label == "" && got != nil:
			t.Errorf("%q recognized as %+v", c.cmd, *got)
		case c.label == "":
		case got == nil:
			t.Errorf("%q not recognized, want %s", c.cmd, c.label)
		case got.Command != c.label:
			t.Errorf("%q label = %q, want %q", c.cmd, got.Command, c.label)
		case c.known && got.ExitCode != code, !c.known && got.ExitCode != ExitUnknown:
			t.Errorf("%q exit code = %d, want known = %v", c.cmd, got.ExitCode, c.known)
		}
	}
}

// Nested shells beyond maxTestDepth are not parsed.
func TestRecognizeTestDepthLimit(t *testing.T) {
	cmd := "go test ./..."
	for i := 0; i <= maxTestDepth; i++ {
		cmd = "bash -c " + shellQuote(cmd)
	}
	if got := RecognizeTest(cmd, 0); got != nil {
		t.Fatalf("recognized %+v beyond the depth limit", *got)
	}
	if got := RecognizeTest("bash -c "+shellQuote("go test ./..."), 0); got == nil || got.ExitCode != 0 {
		t.Fatalf("one level: %+v", got)
	}
}

func shellQuote(s string) string {
	out := "'"
	for _, r := range s {
		if r == '\'' {
			out += `'\''`
		} else {
			out += string(r)
		}
	}
	return out + "'"
}
