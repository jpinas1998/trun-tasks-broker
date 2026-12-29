package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// What goes through fvm or node, and the checks that only read the code (docs/specs/0008), with a
// made-up fvm that says so if it would have to download a version.

func (e *pc) homeDir() (h string) {
	for _, x := range e.env {
		if v, ok := strings.CutPrefix(x, "HOME="); ok {
			h = v
		}
	}
	return h
}

func (e *pc) fvm(versions ...string) {
	e.program("fvm", `d=$PWD; while [ ! -f "$d/.fvmrc" ] && [ "$d" != / ]; do d=$(dirname "$d"); done
v=$(sed -n 's/.*"flutter": *"\([^"]*\)".*/\1/p' "$d/.fvmrc" 2>/dev/null)
echo "$v $*" >> "$HOME/fvm-calls"
[ -d "$HOME/fvm/versions/$v" ] || { echo "downloading $v"; exit 1; }
PATH="$HOME/fvm/versions/$v/bin:$PATH"
[ "$1" != exec ] || shift
exec "$@"`)
	for _, v := range versions {
		e.flutter(v)
	}
}

func (e *pc) flutter(v string) {
	d := filepath.Join(e.homeDir(), "fvm/versions", v)
	e.write(filepath.Join(d, "bin/cache/dart-sdk/version"), v)
	e.write(filepath.Join(d, "bin/flutter"), `#!/bin/sh
case $1 in --version) echo "Flutter `+v+`"; exit;; pub) mkdir -p .dart_tool; echo ok > .dart_tool/made; exit;; esac
echo "$* with `+v+`"; exec sh ./flutter.sh "$@"
`)
}

func (e *pc) fvmCalls() string { return reads(filepath.Join(e.homeDir(), "fvm-calls")) }

// has waits until another machine is known to have something, once its environment is read again.
func (e *pc) has(other *pc, what string) {
	e.t.Helper()
	other.trun("config", "set", "cleanup.log_ttl_days", "15")
	e.until(other.name+" has "+what, 15*time.Second, func() bool { return slices.Contains(e.relaunched(other.name).Capabilities, what) })
}

// CA-1 and CA-7 of 0008: two tests of Flutter run at once with 4 cores each, but not in one folder; a
// check gets in nobody's way.
func TestAtOnceThrough(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.trun("config", "set", "admission.budget", "8")
	e.fvm("3.47.9")
	e.program("eslint", "exec sh ./eslint.sh")
	e.clones(map[string]string{".fvmrc": `{"flutter": "3.47.9"}`, "flutter.sh": "echo \"$TRUN_CORES cores\"; " + stays(q), "eslint.sh": stays(q), "vitest.sh": stays(q), "node.sh": stays(q)}, "one", "two")
	flutter := func(in string, more ...string) []string {
		return append([]string{in, "fvm", "flutter", "test"}, more...)
	}
	for _, c := range []together{
		{what: "two worktrees", jobs: [][]string{flutter("one"), flutter("two")}, in: 2},
		{what: "the same folder", jobs: [][]string{flutter("one"), flutter("one", "test/a_test.dart")}, in: 1, reason: "one of the two writes in their folder"},
		{what: "a check and a script", jobs: [][]string{{"one", "node", "x.js"}, {"one", "eslint", "src"}}, in: 1, reason: "one of the two writes in their folder"},
		{what: "a check, a script and a test", jobs: [][]string{{"one", "node", "x.js"}, {"two", "eslint", "src"}, {"two", "vitest", "run"}}, in: 3},
		{what: "a check that writes", jobs: [][]string{{"one", "node", "x.js"}, {"two", "eslint", "--fix", "src"}}, in: 1, reason: "both use what is common in shop"},
	} {
		c.check(e, q)
	}
	e.launches("one", "fvm", "flutter", "test").es(t, "its workers", 0, "test --concurrency=4 with 3.47.9", "4 cores")
	e.launches("one", "fvm", "flutter", "test", "--concurrency=1").es(t, "the ones written by hand", 0, "test --concurrency=1 with 3.47.9")
}

// CA-4 and CA-5 of 0008.
func TestRemoteThroughFvm(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	a.fvm("3.47.9", "3.48.0", "stable")
	a.trun("config", "set", "cleanup.log_ttl_days", "15") // it reads its environment again
	files := map[string]string{".gitignore": ".dart_tool\n", ".fvmrc": `{"flutter": "3.47.9"}`, "app/pubspec.yaml": "name: x\n", "app/pubspec.lock": "x",
		"app/flutter.sh": held + "echo \"runs on $MACHINE\"; cat .dart_tool/made 2>/dev/null || true\n"}
	d := a.project("mobile", files)
	test := []string{"fvm", "flutter", "test", "--no-pub"}
	dry := func(what string, parts ...string) {
		t.Helper()
		a.launches("mobile/app", append([]string{"--dry-run"}, test...)...).es(t, what, 0, parts...)
	}
	dry("it has no fvm", "b: it does not have fvm")
	b.fvm("3.40.0")
	a.has(b, "fvm")
	dry("it has another version", "b: it lacks Flutter 3.47.9 in fvm")
	b.write(filepath.Join(b.homeDir(), "fvm/versions/3.47.9/bin/flutter"), "") // halfway: it has no Dart
	b.trun("config", "set", "cleanup.log_ttl_days", "16")
	time.Sleep(time.Second)
	if slices.Contains(a.relaunched("b").Capabilities, "flutter3.47.9") {
		t.Error("a version that is not whole does not count")
	}
	b.flutter("3.47.9")
	a.has(b, "flutter3.47.9")
	a.launches("mobile/app", "recipe").es(t, "before the first one", 0, "Flutter 3.47.9 with fvm", "fvm flutter pub get", "flutter (fvm flutter test)", "b: not tried yet")
	a.tries("b", "mobile", "ready", a.en("mobile/app", test...)).es(t, "meanwhile", 0, "runs on a")
	contains(t, b.fvmCalls(), "3.47.9 flutter pub get\n")
	contains(t, b.fvmCalls(), "3.47.9 flutter --version\n")
	a.launches("mobile/app", test...).es(t, "ready there", 0, "runs on b", "with 3.47.9", "ok")
	a.launches("mobile", "fvm", "exec", "sh", "-c", "cd app && flutter test").es(t, "inside an exec", 0, "runs on b", "with 3.47.9")

	// The project moves to another version with the same lockfile.
	a.write(filepath.Join(d, ".fvmrc"), `{"flutter": "3.48.0"}`)
	a.launches("mobile/app", test...).es(t, "b does not have it", 0, "runs on a", "with 3.48.0")
	if r := a.launches("mobile/app", append([]string{"--host", "b", "--max-wait", "1"}, test...)...); r.code == 0 || strings.Contains(r.out, "runs on") {
		t.Errorf("not even with --host: %+v", r)
	}
	if strings.Contains(b.fvmCalls(), "3.48.0") {
		t.Errorf("fvm would have downloaded it:\n%s", b.fvmCalls())
	}
	b.flutter("3.48.0")
	a.has(b, "flutter3.48.0")
	a.tries("b", "mobile", "ready", a.en("mobile/app", test...)).es(t, "meanwhile", 0, "runs on a")
	a.launches("mobile/app", test...).es(t, "installed again", 0, "runs on b", "with 3.48.0")
	contains(t, b.fvmCalls(), "3.48.0 flutter pub get\n")

	// It is deleted there without this machine knowing yet.
	if err := os.RemoveAll(filepath.Join(b.homeDir(), "fvm/versions/3.48.0")); err != nil {
		t.Fatal(err)
	}
	before := b.fvmCalls()
	a.launches("mobile/app", test...).es(t, "it is not there any more", 0, "runs on a", "it lacks Flutter 3.48.0 in fvm")
	if b.fvmCalls() != before {
		t.Errorf("fvm was called there:\n%s", b.fvmCalls())
	}

	// What does not say which version it is stays, and says why.
	a.write(filepath.Join(d, ".fvmrc"), `{"flutter": "stable"}`)
	a.program("flutter", "exec sh ./flutter.sh")
	for _, x := range []string{"install = \"fvm flutter pub get\"\n", "steps = [{for = \"dart\", in = \"app\", install = \"fvm flutter pub get\"}]\n"} {
		a.write(filepath.Join(d, ".trun.toml"), "[dependencies]\n"+x)
		a.launches("mobile/app", "--dry-run", "flutter", "test").es(t, "what installs it goes through fvm", 0, `.fvmrc does not pin an exact version of Flutter: it says "stable"`)
	}
	for _, f := range []string{filepath.Join(d, ".trun.toml"), filepath.Join(a.ts, "bin/flutter")} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	a.launches("mobile/app", test...).es(t, "a channel", 0, "runs on a", `.fvmrc does not pin an exact version of Flutter: it says "stable"`)
	a.launches("mobile/app", append([]string{"--host", "b"}, test...)...).es(t, "a channel, with --host", 2, "it cannot go to another machine", "!runs on")
	if err := os.Remove(filepath.Join(d, ".fvmrc")); err != nil {
		t.Fatal(err)
	}
	dry("no file", "no .fvmrc of the project says which version of Flutter it uses")
	files[".gitignore"] += ".fvmrc\n"
	a.project("hidden", files)
	a.launches("hidden/app", append([]string{"--dry-run"}, test...)...).es(t, "git ignores it", 0, "git ignores .fvmrc, which says which version of Flutter it uses")
	a.launches("hidden/app", append([]string{"--host", "b"}, test...)...).es(t, "git ignores it, with --host", 2, "!runs on")

	// A test on a device is of the machine where it is launched, unless --host says otherwise.
	a.write(filepath.Join(d, ".fvmrc"), `{"flutter": "3.47.9"}`)
	a.launches("mobile/app", "fvm", "flutter", "test", "integration_test").es(t, "on a device", 0, "runs on a", "it uses a device of this machine")
	a.launches("mobile/app", "--host", "b", "fvm", "flutter", "test", "integration_test").es(t, "on a device of b", 0, "runs on b")
}

// CA-7 of 0008: a check leaves with a silent pipe as input, and one that fails there says nothing of
// the tests. What it leaves there does not matter.
func TestRemoteChecks(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	a.fvm("3.47.9")
	a.trun("config", "set", "cleanup.log_ttl_days", "15")
	b.fvm("3.47.9")
	a.has(b, "flutter3.47.9")
	d := a.project("app", map[string]string{".gitignore": ".dart_tool\n", ".fvmrc": `{"flutter": "3.47.9"}`, "pubspec.yaml": "", "pubspec.lock": "",
		"flutter.sh": held + "echo \"runs on $MACHINE with $TRUN_CORES cores\"; [ \"$1\" != analyze ] || echo x > left.txt\n[ \"$1 $MACHINE $2\" != 'analyze b ' ]\n"})
	a.tries("b", "app", "ready", a.en("app", "fvm", "flutter", "test"))
	quiet := func(args ...string) output {
		x := a.en("app", args...)
		r, w, err := os.Pipe() // nobody writes in it, as with an agent
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		x.Stdin = r
		return runCmd(x)
	}
	quiet("fvm", "flutter", "analyze", "--no-pub").es(t, "it passes there", 0, "runs on b with 2 cores", "!it is repeated")
	quiet("fvm", "flutter", "analyze", "--no-pub").es(t, "what it left there does not count", 0, "runs on b")
	if reads(filepath.Join(d, "left.txt")) != "" {
		t.Error("what a check leaves there does not come back")
	}
	quiet("fvm", "flutter", "analyze").es(t, "it fails there and passes here", 0, "runs on a", "it is repeated here", "stops taking this command")
	quiet("fvm", "flutter", "analyze").es(t, "that command stays", 0, "runs on a", "!it is repeated")
	quiet("fvm", "flutter", "test").es(t, "the tests still go", 0, "runs on b")
	for _, x := range []string{"analyze", "test"} {
		quiet("sh", "-c", "fvm flutter "+x+" > report.txt").es(t, x+" with its output in a file", 0, "what it writes to report.txt would not come back")
		contains(t, reads(filepath.Join(d, "report.txt")), "runs on a")
	}
	toml := filepath.Join(d, ".trun.toml")
	for _, x := range [][2]string{{`["coverage"]`, "runs on a"}, {"[]", "what there was"}, {`["*.txt"]`, "runs on b"}} { // what is not declared stays; with [], it leaves and the file here is the one there was
		a.write(toml, "[profile.test]\noutputs = "+x[0]+"\n")
		a.write(filepath.Join(d, "report.txt"), "what there was")
		o := quiet("sh", "-c", "fvm flutter test > report.txt")
		if o.es(t, x[0], 0); x[0] == `["coverage"]` {
			contains(t, o.err, `outputs = ["coverage", "report.txt"]`)
		}
		contains(t, reads(filepath.Join(d, "report.txt")), x[1])
	}
	if err := os.Remove(toml); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(a.dir, "out.txt")
	quiet("sh", "-c", "fvm flutter test > "+out).es(t, "with its output out of the project", 0)
	contains(t, reads(out), "runs on a")

	// The order says here first, and there is no room here.
	a.order("a", "b")
	quiet("fvm", "flutter", "analyze", "--no-pub").es(t, "here there is room", 0, "runs on a")
	free := a.holds("other", "--local", "--cores", "3")
	quiet("fvm", "flutter", "analyze", "--no-pub").es(t, "this machine is full", 0, "runs on b with 2 cores")
	free()
}
