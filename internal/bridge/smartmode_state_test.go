package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSmartModeOffWithoutStateFile(t *testing.T) {
	e := &Engine{SmartModeFile: filepath.Join(t.TempDir(), "smart_mode")}
	e.LoadSmartMode()
	if e.SmartMode() {
		t.Fatal("smart mode must be off when no state file exists")
	}
}

func TestSmartModeStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smart_mode")
	e := &Engine{SmartModeFile: path}
	e.LoadSmartMode()
	e.setSmartMode(true)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != SmartModeOn+"\n" {
		t.Fatalf("state file = %q, %v", data, err)
	}
	restarted := &Engine{SmartModeFile: path}
	restarted.LoadSmartMode()
	if !restarted.SmartMode() {
		t.Fatal("smart mode must stay on after restart")
	}
	restarted.setSmartMode(false)
	again := &Engine{SmartModeFile: path}
	again.LoadSmartMode()
	if again.SmartMode() {
		t.Fatal("smart mode must stay off after restart")
	}
}
