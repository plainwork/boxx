package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func devProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cover-calc")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"package.json": `{"scripts":{"dev":"bun --hot server.ts"}}`,
		"bun.lock":     "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestWizardSingleFolderMakesDevApp(t *testing.T) {
	t.Setenv("BOXX_HOME", t.TempDir())
	dir := devProject(t)

	w := newInstallWizard(kindSingle)
	w, _ = w.Update(key(dir))
	w, _ = w.Update(key("enter"))
	if w.step != stepDev || w.dev == nil {
		t.Fatalf("step = %d, dev = %v, err = %q", w.step, w.dev, w.devErr)
	}
	if w.devCmd.Value() != "bun install && exec bun run dev" || w.devPort.Value() != "3000" || w.devImage.Value() != "oven/bun:1" {
		t.Fatalf("detected = %q %q %q", w.devCmd.Value(), w.devPort.Value(), w.devImage.Value())
	}
	if !strings.Contains(w.View(100), "Dev app") {
		t.Error("dev step not shown")
	}

	// Change the port: tab to the port field, clear it, type 4000.
	w, _ = w.Update(key("tab"))
	for range 4 {
		w, _ = w.Update(key("backspace"))
	}
	w, _ = w.Update(key("4000"))
	w, _ = w.Update(key("enter"))
	if w.step != 2 || w.dev.Port != 4000 {
		t.Fatalf("step = %d, port = %d, err = %q", w.step, w.dev.Port, w.devErr)
	}
	if w.host.Value() != "cover-calc.localhost" {
		t.Errorf("host prefilled with %q", w.host.Value())
	}

	w, _ = w.Update(key("enter")) // host → db
	w, _ = w.Update(key("enter")) // db → env
	w, _ = w.Update(key("enter")) // env → confirm
	if w.step != 5 {
		t.Fatalf("step = %d, hostErr = %q", w.step, w.hostErr)
	}
	view := w.View(100)
	for _, want := range []string{dir, "bun install && exec bun run dev", "4000", "cover-calc.localhost"} {
		if !strings.Contains(view, want) {
			t.Errorf("confirm view missing %q:\n%s", want, view)
		}
	}
}

func TestWizardSingleBadFolder(t *testing.T) {
	w := newInstallWizard(kindSingle)
	w, _ = w.Update(key("/no/such/folder"))
	w, _ = w.Update(key("enter"))
	if w.step != 1 || w.devErr == "" {
		t.Fatalf("step = %d, err = %q", w.step, w.devErr)
	}
}

func TestWizardSingleImageSkipsDevStep(t *testing.T) {
	w := newInstallWizard(kindSingle)
	w, _ = w.Update(key("ghcr.io/acme/app:latest"))
	w, _ = w.Update(key("enter"))
	if w.step != 2 || w.dev != nil {
		t.Fatalf("step = %d, dev = %v", w.step, w.dev)
	}
}

func TestWizardGroupFolderApp(t *testing.T) {
	dir := devProject(t)
	w := newInstallWizard(kindGroup)
	w.step = 3
	w.groupImage.Focus()
	w, _ = w.Update(key(dir))
	w, _ = w.Update(key("tab")) // finishes the folder with a /
	w, _ = w.Update(key("tab")) // then moves to the path field
	w, _ = w.Update(key("/admin"))
	w, _ = w.Update(key("enter"))
	if len(w.groupApps) != 1 || w.groupApps[0].Dev == nil || w.groupApps[0].Dev.Dir != dir || w.groupApps[0].Path != "/admin" {
		t.Fatalf("apps = %+v, err = %q", w.groupApps, w.devErr)
	}
	if !strings.Contains(w.View(100), "dev "+dir) {
		t.Error("group app list doesn't show the dev folder")
	}
}

func TestWizardTabCompletesFolder(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"nurun", "nurun-admin", "stored"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	w := newInstallWizard(kindSingle)
	w, _ = w.Update(key(root + "/st"))
	w, _ = w.Update(key("tab"))
	if got := w.image.Value(); got != root+"/stored/" {
		t.Fatalf("tab → %q", got)
	}

	// Several matches: complete the shared part and list them.
	w.image.SetValue(root + "/n")
	w.image.CursorEnd()
	w, _ = w.Update(key("tab"))
	if got := w.image.Value(); got != root+"/nurun" {
		t.Fatalf("tab → %q", got)
	}
	if view := w.View(100); !strings.Contains(view, "nurun  nurun-admin") {
		t.Errorf("matches not listed:\n%s", view)
	}
	// Typing clears the list.
	w, _ = w.Update(key("-"))
	if len(w.completions) != 0 || w.image.Value() != root+"/nurun-" {
		t.Errorf("after typing: %q %v", w.image.Value(), w.completions)
	}
}

func TestWizardGroupTabCompletesThenSwitches(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nurun-admin"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newInstallWizard(kindGroup)
	w.step = 3
	w.groupImage.Focus()
	w, _ = w.Update(key(root + "/nurun-a"))
	w, _ = w.Update(key("tab"))
	if got := w.groupImage.Value(); got != root+"/nurun-admin/" || !w.groupImage.Focused() {
		t.Fatalf("tab → %q (focused %v)", got, w.groupImage.Focused())
	}
	// The folder is finished, so tab moves to the path field.
	w, _ = w.Update(key("tab"))
	if !w.groupPath.Focused() {
		t.Fatal("tab on a finished folder should switch to the path field")
	}
	// An image never completes: tab switches straight back and forth.
	w, _ = w.Update(key("tab"))
	w.groupImage.SetValue("ghcr.io/acme/app")
	w, _ = w.Update(key("tab"))
	if !w.groupPath.Focused() {
		t.Fatal("tab on an image should switch fields")
	}
}
