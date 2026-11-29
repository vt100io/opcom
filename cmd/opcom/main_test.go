package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFleet(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fleet.json")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadFleet(t *testing.T) {
	f, err := readFleet(writeFleet(t, `{"machines":[{"host":"vt100"},{"tag":"web"}],"punchcard":"vt100:8081"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Machines) != 2 || f.Machines[0].Host != "vt100" || f.Machines[1].Tag != "web" || f.Punchcard != "vt100:8081" {
		t.Errorf("fleet %+v", f)
	}
}

func TestReadFleetRefusesWhatWouldDeclareNothing(t *testing.T) {
	for name, s := range map[string]string{
		"misspelled key": `{"machine":[{"host":"vt100"}]}`,
		"neither":        `{"machines":[{}]}`,
		"both":           `{"machines":[{"host":"a","tag":"b"}]}`,
	} {
		if _, err := readFleet(writeFleet(t, s)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestNoFleetIsTheTailnetAsItIs(t *testing.T) {
	f, err := readFleet("")
	if err != nil || len(f.Machines) != 0 {
		t.Errorf("fleet %+v, err %v", f, err)
	}
	if _, err := readFleet(filepath.Join(t.TempDir(), "missing.json")); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("missing file: %v", err)
	}
}
