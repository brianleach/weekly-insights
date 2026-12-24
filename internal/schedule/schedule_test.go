package schedule

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func fixed() Spec {
	return Spec{
		Binary:  "/opt/tools/bin/weekly-insights",
		Out:     "/home/someone/claude-weekly-insights",
		Weekday: "mon",
		Time:    "07:30",
		Path:    "/home/someone/.local/bin:/usr/local/bin:/usr/bin:/bin",
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden file:\n--- got\n%s--- want\n%s", name, got, want)
	}
}

func TestGoldenPlist(t *testing.T) {
	p, err := Plist(fixed())
	if err != nil {
		t.Fatal(err)
	}
	golden(t, Label+".plist", p)
	if !Recognize(p) {
		t.Error("the rendered plist is not recognized as ours")
	}
	if got := Binary(p); got != fixed().Binary {
		t.Errorf("Binary(plist) = %q", got)
	}
}

func TestGoldenServiceAndTimer(t *testing.T) {
	svc, err := Service(fixed())
	if err != nil {
		t.Fatal(err)
	}
	tmr, err := Timer(fixed())
	if err != nil {
		t.Fatal(err)
	}
	golden(t, Unit+".service", svc)
	golden(t, Unit+".timer", tmr)
	for name, c := range map[string]string{"service": svc, "timer": tmr} {
		if !Recognize(c) {
			t.Errorf("the rendered %s is not recognized as ours", name)
		}
	}
	if got := Binary(svc); got != fixed().Binary {
		t.Errorf("Binary(service) = %q", got)
	}
	if got := Binary(tmr); got != "" {
		t.Errorf("Binary(timer) = %q, want none", got)
	}
}

func TestNeverAppliesFixes(t *testing.T) {
	args := fixed().Args()
	want := []string{fixed().Binary, "week", "--days", "7", "--out", fixed().Out}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("Args = %q", args)
	}
	for _, render := range []func(Spec) (string, error){Plist, Service, Timer} {
		c, err := render(fixed())
		if err != nil {
			t.Fatal(err)
		}
		// The marker comment names uninstall --write as the way out; the
		// rest of the file must not mention a write at all.
		c = strings.ReplaceAll(c, marker, "")
		for _, banned := range []string{"apply", "--write", "--progress"} {
			if strings.Contains(c, banned) {
				t.Errorf("unit file contains %q:\n%s", banned, c)
			}
		}
	}
}

func TestEscaping(t *testing.T) {
	s := fixed()
	s.Binary = `/opt/a "b" & <c>/100%/$HOME/weekly-insights`
	p, err := Plist(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p, `& <c>`) || Binary(p) != s.Binary {
		t.Errorf("plist did not escape the binary path round trip: %q", Binary(p))
	}
	svc, err := Service(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(svc, `100%%/$$HOME`) || Binary(svc) != s.Binary {
		t.Errorf("service did not escape the binary path round trip: %q\n%s", Binary(svc), svc)
	}
}

func TestOutRoundTrip(t *testing.T) {
	outs := map[string][]string{
		"linux": {fixed().Out, `/r/a"b`, `/r/100%h`, `/r/$HOME`, `/r/a\b`, `/r/a&b`, `/r/a'b`, `/r/$$%%\\"&amp;<c>`},
	}
	outs["darwin"] = append([]string{"/r/My Reports", `/r/x --out y`, `/r/a" "--out" "b`}, outs["linux"]...)
	for goos, list := range outs {
		for _, out := range list {
			s := fixed()
			s.Out = out
			// Text that looks like the flag inside the binary path is not the flag.
			s.Binary = `/opt/x" "--out" "/decoy/weekly-insights"--out`
			files, err := Files(goos, "/home/someone", s)
			if err != nil {
				t.Fatalf("%s %q: %v", goos, out, err)
			}
			if got := Out(files[0].Content); got != out {
				t.Errorf("%s: Out = %q, want %q", goos, got, out)
			}
			if got := Binary(files[0].Content); got != s.Binary {
				t.Errorf("%s: Binary = %q, want %q", goos, got, s.Binary)
			}
			if goos == "linux" {
				if got := Out(files[1].Content); got != "" {
					t.Errorf("Out(timer) = %q, want none", got)
				}
			}
		}
	}
	if got := Out("--out /somewhere"); got != "" {
		t.Errorf("Out of a foreign file = %q, want none", got)
	}
}

func TestWeekdayAndTimeValidation(t *testing.T) {
	for in, want := range map[string]int{"sun": 0, "Mon": 1, "TUE": 2, "wednesday": 3, "Thursday": 4, "fri": 5, "sat": 6} {
		if got, err := ParseWeekday(in); err != nil || got != want {
			t.Errorf("ParseWeekday(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "mo", "monday ", "1", "mond", "funday", "sundays"} {
		if _, err := ParseWeekday(bad); err == nil {
			t.Errorf("ParseWeekday(%q) accepted", bad)
		}
	}
	for _, good := range []string{"00:00", "07:30", "23:59"} {
		if _, _, err := ParseTime(good); err != nil {
			t.Errorf("ParseTime(%q): %v", good, err)
		}
	}
	for _, bad := range []string{"", "7:30", "24:00", "07:60", "0730", "07:30:00", "ab:cd", " 07:30"} {
		if _, _, err := ParseTime(bad); err == nil {
			t.Errorf("ParseTime(%q) accepted", bad)
		}
	}
	for name, mutate := range map[string]func(*Spec){
		"weekday":      func(s *Spec) { s.Weekday = "someday" },
		"time":         func(s *Spec) { s.Time = "25:00" },
		"relative bin": func(s *Spec) { s.Binary = "weekly-insights" },
		"relative out": func(s *Spec) { s.Out = "reports" },
		"newline":      func(s *Spec) { s.Out = "/tmp/a\nb" },
		"PATH newline": func(s *Spec) { s.Path = "/bin\nExecStart=/bin/false" },
		"space in out": func(s *Spec) { s.Out = "/tmp/my reports" },
	} {
		s := fixed()
		mutate(&s)
		if _, err := Files("linux", "/home/someone", s); err == nil {
			t.Errorf("%s: Files accepted %+v", name, s)
		}
	}
	// A space is fine in a plist, which quotes every string.
	s := fixed()
	s.Out = "/Users/someone/my reports"
	if _, err := Files("darwin", "/Users/someone", s); err != nil {
		t.Errorf("darwin rejected a space in --out: %v", err)
	}
	if _, err := Files("windows", `C:\Users\someone`, fixed()); err == nil {
		t.Error("windows was accepted")
	}
}

func TestPathsAndCommands(t *testing.T) {
	if got := UnitPaths("darwin", "/Users/u"); !reflect.DeepEqual(got, []string{"/Users/u/Library/LaunchAgents/" + Label + ".plist"}) {
		t.Errorf("darwin paths %q", got)
	}
	if got := UnitPaths("linux", "/home/u"); !reflect.DeepEqual(got, []string{
		"/home/u/.config/systemd/user/weekly-insights.service", "/home/u/.config/systemd/user/weekly-insights.timer"}) {
		t.Errorf("linux paths %q", got)
	}
	if got := InstallCommands("darwin", 501, "/Users/u"); !reflect.DeepEqual(got, [][]string{
		{"launchctl", "bootstrap", "gui/501", "/Users/u/Library/LaunchAgents/" + Label + ".plist"}}) {
		t.Errorf("darwin install %q", got)
	}
	if got := InstallCommands("linux", 1000, "/home/u"); !reflect.DeepEqual(got, [][]string{
		{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", "weekly-insights.timer"}}) {
		t.Errorf("linux install %q", got)
	}
	if got := UnloadCommands("darwin", 501); !reflect.DeepEqual(got, [][]string{{"launchctl", "bootout", "gui/501/" + Label}}) {
		t.Errorf("darwin unload %q", got)
	}
	if Recognize("[Unit]\nDescription=someone else's\n") || Recognize("") {
		t.Error("recognized a foreign unit")
	}
}

func TestReadUnit(t *testing.T) {
	dir := t.TempDir()
	if c, ok, err := ReadUnit(filepath.Join(dir, "missing")); c != "" || ok || err != nil {
		t.Errorf("missing: %q %v %v", c, ok, err)
	}
	p := filepath.Join(dir, "u")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := ReadUnit(p); c != "x" || !ok || err != nil {
		t.Errorf("present: %q %v %v", c, ok, err)
	}
}
