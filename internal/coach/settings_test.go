package coach

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func allowProposal(rule string) Proposal {
	return Proposal{ID: proposalID(RuleDenied, TargetSettingsAllow, rule), Rule: RuleDenied, Title: "Allow a read-only command",
		Target: TargetSettingsAllow, Change: rule, Evidence: Evidence{Count: 3}}
}

const settingsFixture = `{
  "model": "opus",
  "env": {
    "A": "1",
    "Z": "é<x>"
  },
  "permissions": {
    "deny": [],
    "allow": [
      "Bash(git status)"
    ],
    "nested": {
      "unknown": [
        1.50,
        true,
        null,
        {}
      ]
    }
  },
  "hooks": {}
}
`

func TestInvalidSettingsRefusedUntouched(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	path := filepath.Join(claude, "settings.json")
	for _, bad := range []string{`{"permissions": {"allow": [}`, `[1]`, `{"permissions": 1}`, `{"permissions": {"allow": "x"}}`, `{} {}`} {
		put(t, path, bad, 0o600)
		if _, err := Apply([]Proposal{allowProposal("Bash(ls:*)")}, opt); err == nil {
			t.Fatalf("%s was accepted", bad)
		}
		if get(t, path) != bad {
			t.Fatalf("%s was rewritten", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(reports, "coach")); !os.IsNotExist(err) {
		t.Fatal("a refused apply wrote to the reports dir")
	}
}

func TestSettingsRoundTripByteIdentical(t *testing.T) {
	fixtures := []string{
		settingsFixture,
		"{\n\t\"a\": [\n\t\t1,\n\t\t\"x\\/y\"\n\t],\n\t\"b\": {}\n}\n",
		`{"z":1,"a":{"k":[true,false]},"z":2}`,
		"{}",
		"[\n    \"top\"\n]",
	}
	for _, f := range fixtures {
		n, err := parseSettings([]byte(f))
		if err != nil {
			t.Fatal(err)
		}
		got := string(renderSettings(n, detectIndent([]byte(f))))
		// The one normalization: exactly one trailing newline.
		if want := strings.TrimRight(f, "\n") + "\n"; got != want {
			t.Fatalf("round trip\n%q\nwant\n%q", got, want)
		}
	}
}

func TestAddAllowExactlyOneEntry(t *testing.T) {
	got, note, err := addAllow([]byte(settingsFixture), "Bash(ls:*)")
	if err != nil || note != "" {
		t.Fatal(err, note)
	}
	want := strings.Replace(settingsFixture, `"Bash(git status)"`, `"Bash(git status)",`+"\n      \"Bash(ls:*)\"", 1)
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if _, note, _ := addAllow(got, "Bash(ls:*)"); note == "" {
		t.Fatal("duplicate was added")
	}
	cases := map[string]string{
		"":                   "{\n  \"permissions\": {\n    \"allow\": [\n      \"R\"\n    ]\n  }\n}\n",
		"{\n\t\"x\": 1\n}":   "{\n\t\"x\": 1,\n\t\"permissions\": {\n\t\t\"allow\": [\n\t\t\t\"R\"\n\t\t]\n\t}\n}\n",
		`{"permissions":{}}`: `{"permissions":{"allow":["R"]}}` + "\n",
	}
	for in, want := range cases {
		got, _, err := addAllow([]byte(in), "R")
		if err != nil || string(got) != want {
			t.Fatalf("%q: got %q, want %q (%v)", in, got, want, err)
		}
	}
}

func TestSettingsDryRunWriteRevert(t *testing.T) {
	opt, claude, reports := dirs(t)
	path := filepath.Join(claude, "settings.json")
	put(t, path, settingsFixture, 0o640)
	p := allowProposal("Bash(ls:*)")
	before := []map[string]string{tree(t, claude), tree(t, reports)}
	out, err := Apply([]Proposal{p}, opt)
	if err != nil || !strings.Contains(out[0].Diff, `+      "Bash(ls:*)"`) {
		t.Fatalf("dry run: %+v %v", out, err)
	}
	if after := []map[string]string{tree(t, claude), tree(t, reports)}; !reflect.DeepEqual(before, after) {
		t.Fatal("dry run changed the trees")
	}
	opt.Write = true
	if out, err = Apply([]Proposal{p}, opt); err != nil {
		t.Fatal(err)
	}
	if get(t, out[0].Backup) != settingsFixture || out[0].SHA256 != hashHex([]byte(get(t, path))) {
		t.Fatalf("backup or hash: %+v", out[0])
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v, want 0640", fi.Mode().Perm())
	}
	recs, _ := Records(reports)
	if len(recs) != 1 || recs[0].Rule != RuleDenied || recs[0].Baseline.Count != 3 {
		t.Fatalf("records %+v", recs)
	}
	if _, err := Revert(p.ID, opt); err != nil || get(t, path) != settingsFixture {
		t.Fatalf("revert: %v", err)
	}
	// A settings.json apply created is removed again by revert.
	os.Remove(path)
	if _, err := Apply([]Proposal{allowProposal("Bash(cat:*)")}, opt); err != nil {
		t.Fatal(err)
	}
	if _, err := Revert(allowProposal("Bash(cat:*)").ID, opt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created settings.json not removed")
	}
}
