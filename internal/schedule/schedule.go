// Package schedule renders the user-level timer that runs `weekly-insights
// week` once a week: a launchd agent on macOS, a systemd user service and
// timer on Linux. It only renders text, names paths and lists commands; the
// caller decides whether anything is written or run.
//
// A scheduled run proposes and checks, nothing more. The command is always
// `week --days 7 --out <dir>`, which never applies a coach fix and, without
// --progress, never sends the global CLAUDE.md to the model.
package schedule

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"unicode"
)

// Label is the launchd label, and the marker written into every unit file so
// that uninstall removes only files this tool made.
const Label = "io.github.brianleach.weekly-insights"

// Unit is the systemd unit name, without the .service or .timer suffix.
const Unit = "weekly-insights"

// Days is the window every scheduled run covers.
const Days = 7

// LogName is the log file under <out>/logs/.
const LogName = "week.log"

// marker is the comment line that heads each systemd unit file.
const marker = "# Managed by weekly-insights schedule (" + Label + "). Remove with: weekly-insights schedule uninstall --write"

// Spec is one schedule: what runs, when, and where it writes.
type Spec struct {
	Binary  string // absolute path of the weekly-insights binary
	Out     string // absolute reports directory, passed as --out
	Weekday string // mon .. sun
	Time    string // HH:MM, 24 hour, local time
	Path    string // PATH for the job, so it finds claude the way the shell did
}

// File is one unit file to write.
type File struct {
	Path    string
	Content string
}

var weekdayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

var fullNames = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// ParseWeekday accepts a three-letter or full English day name in any case
// and returns 0 for Sunday through 6 for Saturday, launchd's numbering.
func ParseWeekday(s string) (int, error) {
	l := strings.ToLower(s)
	for i, full := range fullNames {
		if l == full || l == full[:3] {
			return i, nil
		}
	}
	return 0, fmt.Errorf("weekday %q: want mon, tue, wed, thu, fri, sat or sun", s)
}

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)

// ParseTime accepts HH:MM on a 24 hour clock, two digits each.
func ParseTime(s string) (hour, minute int, err error) {
	m := hhmm.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, fmt.Errorf("time %q: want HH:MM on a 24 hour clock, such as 07:30", s)
	}
	hour, _ = strconv.Atoi(m[1])
	minute, _ = strconv.Atoi(m[2])
	return hour, minute, nil
}

// Validate checks every field before anything is rendered.
func (s Spec) Validate(goos string) error {
	if _, err := ParseWeekday(s.Weekday); err != nil {
		return err
	}
	if _, _, err := ParseTime(s.Time); err != nil {
		return err
	}
	for name, p := range map[string]string{"binary": s.Binary, "--out": s.Out} {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("%s path %q is not absolute", name, p)
		}
		if strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return fmt.Errorf("%s path %q holds a control character", name, p)
		}
	}
	if strings.IndexFunc(s.Path, unicode.IsControl) >= 0 {
		return fmt.Errorf("PATH holds a control character")
	}
	// systemd's append: takes the rest of the line as the path, with no
	// quoting, so a log path with a space cannot be expressed there.
	if goos == "linux" && strings.IndexFunc(s.Out, unicode.IsSpace) >= 0 {
		return fmt.Errorf("--out %q holds whitespace, which a systemd log path cannot; pick a directory without spaces", s.Out)
	}
	return nil
}

// Supported reports whether goos has a scheduler this package renders for.
func Supported(goos string) bool { return goos == "darwin" || goos == "linux" }

// LogDir is where the scheduled run's output goes.
func (s Spec) LogDir() string { return filepath.Join(s.Out, "logs") }

// Args is the scheduled command line, binary first.
func (s Spec) Args() []string {
	return []string{s.Binary, "week", "--days", strconv.Itoa(Days), "--out", s.Out}
}

// UnitPaths are the files an install writes on goos, under home.
func UnitPaths(goos, home string) []string {
	switch goos {
	case "darwin":
		return []string{filepath.Join(home, "Library", "LaunchAgents", Label+".plist")}
	case "linux":
		d := filepath.Join(home, ".config", "systemd", "user")
		return []string{filepath.Join(d, Unit+".service"), filepath.Join(d, Unit+".timer")}
	}
	return nil
}

// Files renders the unit files for goos at their paths under home.
func Files(goos, home string, s Spec) ([]File, error) {
	if !Supported(goos) {
		return nil, fmt.Errorf("scheduling is not supported on %s", goos)
	}
	if err := s.Validate(goos); err != nil {
		return nil, err
	}
	paths := UnitPaths(goos, home)
	if goos == "darwin" {
		p, err := Plist(s)
		return []File{{paths[0], p}}, err
	}
	svc, err := Service(s)
	if err != nil {
		return nil, err
	}
	tmr, err := Timer(s)
	return []File{{paths[0], svc}, {paths[1], tmr}}, err
}

// InstallCommands are run, in order, after the files are written.
func InstallCommands(goos string, uid int, home string) [][]string {
	if goos == "darwin" {
		return [][]string{{"launchctl", "bootstrap", fmt.Sprintf("gui/%d", uid), UnitPaths(goos, home)[0]}}
	}
	return [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "--now", Unit + ".timer"},
	}
}

// UnloadCommands stop the schedule before its files are removed or replaced.
func UnloadCommands(goos string, uid int) [][]string {
	if goos == "darwin" {
		return [][]string{{"launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, Label)}}
	}
	return [][]string{{"systemctl", "--user", "disable", "--now", Unit + ".timer"}}
}

// AfterRemoveCommands run once the files are gone.
func AfterRemoveCommands(goos string) [][]string {
	if goos == "linux" {
		return [][]string{{"systemctl", "--user", "daemon-reload"}}
	}
	return nil
}

// StatusCommand asks the platform about the schedule: on Linux the timer's
// next-run line, on macOS whether the agent is loaded (launchd reports no
// next run for a calendar interval).
func StatusCommand(goos string, uid int) []string {
	if goos == "darwin" {
		return []string{"launchctl", "print", fmt.Sprintf("gui/%d/%s", uid, Label)}
	}
	return []string{"systemctl", "--user", "list-timers", Unit + ".timer", "--all", "--no-pager"}
}

// Recognize reports whether content is a unit file this package wrote.
func Recognize(content string) bool {
	if strings.HasPrefix(content, marker+"\n") {
		return true
	}
	return strings.Contains(content, "<key>Label</key>\n\t<string>"+Label+"</string>\n")
}

// An argument in each unit file, still escaped. The --out patterns step over
// whole arguments, so text inside a path is never taken for the flag.
var (
	plistBinary   = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)
	plistOut      = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>(?:\s*<string>[^<]*</string>)*?\s*<string>--out</string>\s*<string>([^<]*)</string>`)
	serviceBinary = regexp.MustCompile(`(?m)^ExecStart="((?:[^"\\]|\\.)*)"`)
	serviceOut    = regexp.MustCompile(`(?m)^ExecStart=(?:"(?:[^"\\]|\\.)*" )*?"--out" "((?:[^"\\]|\\.)*)"`)
)

// Binary returns the binary path a unit file runs, or "" when it names none
// (a timer file, or something this package did not write).
func Binary(content string) string { return argument(content, plistBinary, serviceBinary) }

// Out returns the reports directory a unit file passes as --out, exactly as
// Files was given it, or "" when it names none.
func Out(content string) string { return argument(content, plistOut, serviceOut) }

// argument is the first match of either pattern with its escaping undone.
func argument(content string, plist, service *regexp.Regexp) string {
	if m := plist.FindStringSubmatch(content); m != nil {
		var b strings.Builder
		d := xml.NewDecoder(strings.NewReader("<s>" + m[1] + "</s>"))
		for {
			t, err := d.Token()
			if err != nil {
				break
			}
			if c, ok := t.(xml.CharData); ok {
				b.Write(c)
			}
		}
		return b.String()
	}
	if m := service.FindStringSubmatch(content); m != nil {
		r := strings.NewReplacer(`\\`, `\`, `\"`, `"`, "%%", "%", "$$", "$")
		return r.Replace(m[1])
	}
	return ""
}

func xmlText(s string) (string, error) {
	var b bytes.Buffer
	err := xml.EscapeText(&b, []byte(s))
	return b.String(), err
}

// sdQuote is a double-quoted systemd value: backslash and quote escaped,
// and % and $ doubled so neither is read as a specifier or a variable.
func sdQuote(s string) string {
	return `"` + sdEscape(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)) + `"`
}

func sdEscape(s string) string { return strings.NewReplacer("%", "%%", "$", "$$").Replace(s) }

var funcs = template.FuncMap{"xml": xmlText, "sdq": sdQuote, "sd": sdEscape}

var plistTmpl = template.Must(template.New("plist").Funcs(funcs).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{{.Label}}</string>
	<key>ProgramArguments</key>
	<array>
{{- range .Args}}
		<string>{{xml .}}</string>
{{- end}}
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>{{xml .Path}}</string>
	</dict>
	<key>StartCalendarInterval</key>
	<dict>
		<key>Weekday</key>
		<integer>{{.Weekday}}</integer>
		<key>Hour</key>
		<integer>{{.Hour}}</integer>
		<key>Minute</key>
		<integer>{{.Minute}}</integer>
	</dict>
	<key>StandardOutPath</key>
	<string>{{xml .Log}}</string>
	<key>StandardErrorPath</key>
	<string>{{xml .Log}}</string>
	<key>ProcessType</key>
	<string>Background</string>
</dict>
</plist>
`))

var serviceTmpl = template.Must(template.New("service").Funcs(funcs).Parse(`{{.Marker}}
[Unit]
Description=weekly-insights: the week's bundle (week --days {{.Days}})

[Service]
Type=oneshot
Environment={{sdq (printf "PATH=%s" .Path)}}
ExecStart={{range $i, $a := .Args}}{{if $i}} {{end}}{{sdq $a}}{{end}}
StandardOutput=append:{{sd .Log}}
StandardError=append:{{sd .Log}}
`))

var timerTmpl = template.Must(template.New("timer").Parse(`{{.Marker}}
[Unit]
Description=weekly-insights: run the week's bundle every {{.Day}} at {{.Time}}

[Timer]
OnCalendar={{.Day}} *-*-* {{.Time}}:00
Persistent=true
Unit={{.Unit}}.service

[Install]
WantedBy=timers.target
`))

type view struct {
	Label, Marker, Path, Log, Day, Time, Unit string
	Args                                      []string
	Days, Weekday, Hour, Minute               int
}

func (s Spec) view(goos string) (view, error) {
	if err := s.Validate(goos); err != nil {
		return view{}, err
	}
	wd, _ := ParseWeekday(s.Weekday)
	h, m, _ := ParseTime(s.Time)
	return view{Label: Label, Marker: marker, Path: s.Path, Log: filepath.Join(s.LogDir(), LogName),
		Day: weekdayNames[wd], Time: s.Time, Unit: Unit, Args: s.Args(), Days: Days,
		Weekday: wd, Hour: h, Minute: m}, nil
}

func render(t *template.Template, goos string, s Spec) (string, error) {
	v, err := s.view(goos)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = t.Execute(&b, v)
	return b.String(), err
}

// Plist is the launchd user agent.
func Plist(s Spec) (string, error) { return render(plistTmpl, "darwin", s) }

// Service is the systemd user service the timer starts.
func Service(s Spec) (string, error) { return render(serviceTmpl, "linux", s) }

// Timer is the systemd user timer. Persistent=true runs a missed week on the
// next boot or wake.
func Timer(s Spec) (string, error) { return render(timerTmpl, "linux", s) }

// ReadUnit reads a unit file. A missing file is not an error: it returns
// "", false, nil.
func ReadUnit(path string) (string, bool, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	return string(b), err == nil, err
}
