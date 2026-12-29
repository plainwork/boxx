package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/plainwork/boxx/engine/devapp"
	"github.com/plainwork/boxx/engine/envfile"
	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/installer"
	"github.com/plainwork/boxx/engine/state"
	"github.com/plainwork/boxx/engine/util"
)

// wizardKind selects the install flow.
type wizardKind int

const (
	kindSingle wizardKind = iota
	kindGroup
	kindGroupAdd // add apps to an installed group
)

// installWizard drives both single and group install flows.
//
// Steps for single: 1=image, 2=host, 3=db, 4=env-file, 5=confirm, running.
// A folder typed at step 1 makes a dev app, which adds stepDev after it.
// Steps for group : 1=host, 2=db,   3=apps, 4=env-file, 5=confirm, running.
// Steps for add   : 1=group,         3=apps, 4=env-file, 5=confirm, running.
type installWizard struct {
	step int
	kind wizardKind

	// shared inputs
	image   textinput.Model // single only: an image, or a folder for a dev app
	host    textinput.Model
	envFile textinput.Model // step 4 for both flows

	// group-only "add app" inputs
	groupImage textinput.Model
	groupPath  textinput.Model
	groupApps  []installer.GroupApp

	dbIdx int

	// dev app (single): set when step 1 was a folder; edited at stepDev
	dev      *state.DevSpec
	devCmd   textinput.Model
	devPort  textinput.Model
	devImage textinput.Model
	devErr   string // folder or dev-settings error, also used by group app rows

	// folders matching a tab completion, listed under the input
	completions []string

	// kindGroupAdd: the installed groups to pick from, and the chosen one
	addGroups   []state.Group
	addIdx      int
	addGroup    string
	addExisting []state.GroupApp // apps already in the chosen group, by path

	// parsed from the host input: first is primary, the rest serve too
	primary string
	aliases []state.Host
	hostErr string

	// loaded env (from envFile path)
	envVars map[string]string
	envErr  string

	// run state
	running bool
	logLine string
	err     error
	done    bool
}

var dbChoices = []string{"none", "mysql", "postgres"}

// stepDev is the single flow's dev-settings step, between image and host.
const stepDev = 10

func newInstallWizard(kind wizardKind) installWizard {
	mk := func(placeholder string) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.CharLimit = 200
		ti.Width = 50
		return ti
	}
	w := installWizard{
		kind:       kind,
		image:      mk("ghcr.io/acme/myapp:latest"),
		host:       mk("myapp.example.com, www.myapp.example.com"),
		groupImage: mk("ghcr.io/acme/myapp:latest"),
		groupPath:  mk("/admin"),
		envFile:    mk("/tmp/myapp.env  (leave blank to skip)"),
		devCmd:     mk("bun install && exec bun run dev"),
		devPort:    mk("3000"),
		devImage:   mk("oven/bun:1"),
	}
	w.image.Placeholder = "ghcr.io/acme/myapp:latest  or  ~/Development/myapp"
	w.groupImage.Placeholder = "ghcr.io/acme/myapp:latest  or  ~/Development/myapp"
	w.step = 1
	switch kind {
	case kindSingle:
		w.image.Focus()
	case kindGroup:
		w.host.Focus()
	}
	return w
}

// newGroupAddWizard starts the "app in a group" flow on the group named sel,
// or on the first group when sel is empty.
func newGroupAddWizard(sel string) installWizard {
	w := newInstallWizard(kindGroupAdd)
	s, err := state.Load()
	if err != nil {
		w.hostErr = err.Error()
		return w
	}
	for _, k := range sortedKeys(s.Groups) {
		if k == sel {
			w.addIdx = len(w.addGroups)
		}
		w.addGroups = append(w.addGroups, s.Groups[k])
	}
	return w
}

func sortedKeys[V any](m map[string]V) []string {
	ks := keys(m)
	sort.Strings(ks)
	return ks
}

func (w installWizard) Update(msg tea.Msg) (installWizard, tea.Cmd) {
	if w.running {
		switch m := msg.(type) {
		case installLogMsg:
			w.logLine = string(m)
		}
		return w, nil
	}

	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "esc":
			w.done = true
			return w, nil
		case "enter":
			return w.advance()
		}
	}

	// Forward keys to the focused input depending on step.
	if w.kind == kindSingle {
		switch w.step {
		case 1:
			if k, ok := msg.(tea.KeyMsg); ok && k.String() == "tab" {
				w.image, w.completions, _ = completeFolder(w.image)
				return w, nil
			}
			w.completions = nil
			var cmd tea.Cmd
			w.image, cmd = w.image.Update(msg)
			return w, cmd
		case stepDev:
			return w.devKey(msg)
		case 2:
			var cmd tea.Cmd
			w.host, cmd = w.host.Update(msg)
			return w, cmd
		case 3:
			return w.dbKey(msg), nil
		case 4:
			var cmd tea.Cmd
			w.envFile, cmd = w.envFile.Update(msg)
			return w, cmd
		}
	} else {
		switch w.step {
		case 1:
			if w.kind == kindGroupAdd {
				if k, ok := msg.(tea.KeyMsg); ok {
					switch k.String() {
					case "j", "down", "right", "l":
						if w.addIdx < len(w.addGroups)-1 {
							w.addIdx++
						}
					case "k", "up", "left", "h":
						if w.addIdx > 0 {
							w.addIdx--
						}
					}
				}
				return w, nil
			}
			var cmd tea.Cmd
			w.host, cmd = w.host.Update(msg)
			return w, cmd
		case 2:
			return w.dbKey(msg), nil
		case 3:
			// editing image OR path; tab cycles focus
			if k, ok := msg.(tea.KeyMsg); ok {
				if k.String() == "tab" && w.groupImage.Focused() {
					// A path still being typed completes; a finished one
					// (or an image) moves on to the path field.
					v := w.groupImage.Value()
					if devapp.LooksLikePath(v) && !strings.HasSuffix(v, "/") {
						var done bool
						if w.groupImage, w.completions, done = completeFolder(w.groupImage); done {
							return w, nil
						}
					}
				}
				w.completions = nil
				switch k.String() {
				case "tab", "shift+tab":
					if w.groupImage.Focused() {
						w.groupImage.Blur()
						w.groupPath.Focus()
					} else {
						w.groupPath.Blur()
						w.groupImage.Focus()
					}
					return w, nil
				case "ctrl+a":
					return w.commitGroupApp(), nil
				case "ctrl+d":
					if len(w.groupApps) > 0 {
						w.groupApps = w.groupApps[:len(w.groupApps)-1]
					}
					return w, nil
				}
			}
			var cmd tea.Cmd
			if w.groupImage.Focused() {
				w.groupImage, cmd = w.groupImage.Update(msg)
			} else {
				w.groupPath, cmd = w.groupPath.Update(msg)
			}
			return w, cmd
		case 4:
			var cmd tea.Cmd
			w.envFile, cmd = w.envFile.Update(msg)
			return w, cmd
		}
	}
	return w, nil
}

// devKey edits the dev-settings fields; tab cycles command → port → image.
func (w installWizard) devKey(msg tea.Msg) (installWizard, tea.Cmd) {
	fields := []*textinput.Model{&w.devCmd, &w.devPort, &w.devImage}
	cur := 0
	for i, f := range fields {
		if f.Focused() {
			cur = i
		}
	}
	if k, ok := msg.(tea.KeyMsg); ok && (k.String() == "tab" || k.String() == "shift+tab") {
		next := (cur + 1) % len(fields)
		if k.String() == "shift+tab" {
			next = (cur + len(fields) - 1) % len(fields)
		}
		fields[cur].Blur()
		fields[next].Focus()
		return w, textinput.Blink
	}
	var cmd tea.Cmd
	*fields[cur], cmd = fields[cur].Update(msg)
	return w, cmd
}

// startDev turns the folder typed at step 1 into a dev app and fills the
// dev-settings step with what boxx detected.
func (w installWizard) startDev(folder string) (installWizard, bool) {
	w.devErr = ""
	d := &state.DevSpec{Dir: folder}
	if err := installer.PrepareDev(d); err != nil {
		w.devErr = err.Error()
		return w, false
	}
	w.dev = d
	w.devCmd.SetValue(d.Cmd)
	w.devPort.SetValue(strconv.Itoa(d.Port))
	w.devImage.SetValue(d.Image)
	if strings.TrimSpace(w.host.Value()) == "" {
		w.host.SetValue(installer.DevHostname(installer.DevSlug(d.Dir)))
	}
	return w, true
}

// applyDev reads the dev-settings fields back into the dev spec.
func (w installWizard) applyDev() (installWizard, bool) {
	w.devErr = ""
	port, err := strconv.Atoi(strings.TrimSpace(w.devPort.Value()))
	if err != nil || port < 1 || port > 65535 {
		w.devErr = "port must be a number from 1 to 65535"
		return w, false
	}
	cmd, img := strings.TrimSpace(w.devCmd.Value()), strings.TrimSpace(w.devImage.Value())
	if cmd == "" || img == "" {
		w.devErr = "command and runtime image are required"
		return w, false
	}
	d := *w.dev
	d.Cmd, d.Port, d.Image = cmd, port, img
	w.dev = &d
	return w, true
}

// completeFolder tab-completes a folder path in ti, like a shell: as far as
// the matching folders agree. It returns the updated input, the folders to
// list when several match, and whether it did anything.
func completeFolder(ti textinput.Model) (textinput.Model, []string, bool) {
	v := ti.Value()
	if !devapp.LooksLikePath(v) {
		return ti, nil, false
	}
	out, names := devapp.CompletePath(v)
	if out != v {
		ti.SetValue(out)
		ti.CursorEnd()
	}
	return ti, names, out != v || len(names) > 0
}

// completionList renders the folders a tab completion matched.
func (w installWizard) completionList() string {
	if len(w.completions) == 0 {
		return ""
	}
	const max = 12
	names := w.completions
	more := ""
	if len(names) > max {
		more = fmt.Sprintf("  +%d more", len(names)-max)
		names = names[:max]
	}
	return "\n" + mutedStyle.Render(strings.Join(names, "  ")+more)
}

func (w installWizard) dbKey(msg tea.Msg) installWizard {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "left", "h":
			if w.dbIdx > 0 {
				w.dbIdx--
			}
		case "right", "l":
			if w.dbIdx < len(dbChoices)-1 {
				w.dbIdx++
			}
		}
	}
	return w
}

func (w installWizard) commitGroupApp() installWizard {
	img := strings.TrimSpace(w.groupImage.Value())
	p := strings.TrimSpace(w.groupPath.Value())
	if img == "" || p == "" {
		return w
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	w.devErr = ""
	app := installer.GroupApp{Image: img, Path: p}
	if devapp.LooksLikePath(img) {
		// A folder makes a dev app with the detected runtime and command.
		d := &state.DevSpec{Dir: img}
		if err := installer.PrepareDev(d); err != nil {
			w.devErr = err.Error()
			return w
		}
		app = installer.GroupApp{Dev: d, Path: p}
	}
	w.groupApps = append(w.groupApps, app)
	w.groupImage.SetValue("")
	w.groupPath.SetValue("")
	w.groupImage.Focus()
	w.groupPath.Blur()
	return w
}

func (w installWizard) advance() (installWizard, tea.Cmd) {
	if w.kind == kindSingle {
		switch w.step {
		case 1:
			v := strings.TrimSpace(w.image.Value())
			if v == "" {
				return w, nil
			}
			w.dev = nil
			if devapp.LooksLikePath(v) {
				nw, ok := w.startDev(v)
				if !ok {
					return nw, nil
				}
				nw.step = stepDev
				nw.image.Blur()
				nw.devCmd.Focus()
				return nw, textinput.Blink
			}
			w.step = 2
			w.image.Blur()
			w.host.Focus()
			return w, textinput.Blink
		case stepDev:
			nw, ok := w.applyDev()
			if !ok {
				return nw, nil
			}
			nw.step = 2
			nw.devCmd.Blur()
			nw.devPort.Blur()
			nw.devImage.Blur()
			nw.host.Focus()
			return nw, textinput.Blink
		case 2:
			nw, ok := w.checkHosts()
			if !ok {
				return nw, nil
			}
			nw.step = 3
			nw.host.Blur()
			return nw, nil
		case 3:
			w.step = 4
			w.envFile.Focus()
			return w, textinput.Blink
		case 4:
			nw, ok := w.loadEnvFile()
			if !ok {
				return nw, nil
			}
			nw.step = 5
			nw.envFile.Blur()
			return nw, nil
		case 5:
			w.running = true
			db := dbChoices[w.dbIdx]
			if db == "none" {
				db = ""
			}
			image := w.image.Value()
			if w.dev != nil {
				image = ""
			}
			return w, runInstallSingle(image, w.dev, w.primary, w.aliases, db, w.envVars)
		}
	} else {
		switch w.step {
		case 1:
			if w.kind == kindGroupAdd {
				if len(w.addGroups) == 0 {
					return w, nil
				}
				g := w.addGroups[w.addIdx]
				w.addGroup, w.primary, w.aliases = g.Slug, g.Hostname, g.Aliases
				w.addExisting = w.addExisting[:0]
				for _, k := range sortedKeys(g.Apps) {
					w.addExisting = append(w.addExisting, g.Apps[k])
				}
				sort.SliceStable(w.addExisting, func(i, j int) bool { return w.addExisting[i].Path < w.addExisting[j].Path })
				w.step = 3
				w.groupImage.Focus()
				return w, textinput.Blink
			}
			nw, ok := w.checkHosts()
			if !ok {
				return nw, nil
			}
			nw.step = 2
			nw.host.Blur()
			return nw, nil
		case 2:
			w.step = 3
			w.groupImage.Focus()
			return w, textinput.Blink
		case 3:
			// enter on apps step commits a row if both fields filled,
			// or advances if there's at least one app and both fields empty.
			img := strings.TrimSpace(w.groupImage.Value())
			p := strings.TrimSpace(w.groupPath.Value())
			if img != "" && p != "" {
				return w.commitGroupApp(), nil
			}
			if len(w.groupApps) > 0 {
				w.step = 4
				w.groupImage.Blur()
				w.groupPath.Blur()
				w.envFile.Focus()
				return w, textinput.Blink
			}
			return w, nil
		case 4:
			nw, ok := w.loadEnvFile()
			if !ok {
				return nw, nil
			}
			nw.step = 5
			nw.envFile.Blur()
			return nw, nil
		case 5:
			w.running = true
			db := dbChoices[w.dbIdx]
			if db == "none" {
				db = ""
			}
			apps := make([]installer.GroupApp, len(w.groupApps))
			for i, a := range w.groupApps {
				apps[i] = installer.GroupApp{Image: a.Image, Dev: a.Dev, Path: a.Path, Env: w.envVars}
			}
			if w.kind == kindGroupAdd {
				return w, runAddGroupApps(w.addGroup, apps)
			}
			return w, runInstallGroup(w.primary, w.aliases, db, apps)
		}
	}
	return w, nil
}

// checkHosts parses the host input ("example.com, *.example.com") into a
// primary hostname and extra hostnames, validating them and checking no
// other app already uses them. Returns whether to proceed.
func (w installWizard) checkHosts() (installWizard, bool) {
	w.hostErr = ""
	fields := strings.FieldsFunc(w.host.Value(), func(r rune) bool { return r == ',' || r == ' ' })
	if len(fields) == 0 {
		return w, false
	}
	aliases := []state.Host{}
	for _, f := range fields[1:] {
		aliases = append(aliases, state.Host{Name: f})
	}
	s, err := state.Load()
	if err != nil {
		w.hostErr = err.Error()
		return w, false
	}
	self := hostnames.Owner{Slug: util.Slugify(w.image.Value())}
	if w.dev != nil {
		self = hostnames.Owner{Slug: installer.DevSlug(w.dev.Dir)}
	}
	if w.kind == kindGroup {
		self = hostnames.Owner{Group: true, Slug: util.Slugify(fields[0])}
	}
	w.primary, w.aliases, err = installer.PrepareHosts(s, fields[0], aliases, self)
	if err != nil {
		w.hostErr = err.Error()
		return w, false
	}
	return w, true
}

// loadEnvFile parses the env file path input. Returns updated wizard and whether
// to proceed (true = advance, false = stay on step showing error).
func (w installWizard) loadEnvFile() (installWizard, bool) {
	path := strings.TrimSpace(w.envFile.Value())
	w.envErr = ""
	if path == "" {
		w.envVars = nil
		return w, true
	}
	vars, err := envfile.ParseFile(path)
	if err != nil {
		w.envErr = err.Error()
		return w, false
	}
	// strip boxx-managed keys
	for _, k := range []string{"PORT", "DATABASE_URL", "BASE_PATH"} {
		delete(vars, k)
	}
	w.envVars = vars
	return w, true
}

func (w installWizard) View(width int) string {
	if width < 50 {
		width = 50
	}
	header := titleStyle.Render(" INSTALL WIZARD ") + " " +
		mutedStyle.Render(map[wizardKind]string{kindSingle: "single app", kindGroup: "group", kindGroupAdd: "app in a group"}[w.kind])

	var body string
	switch {
	case w.running:
		body = okStyle.Render("● installing…") + "\n\n" +
			mutedStyle.Render(w.logLine) + "\n\n" +
			footerStyle.Render("(this can take a minute on first run)")
	case w.done && w.err != nil:
		body = badStyle.Render("✗ failed") + "\n\n" +
			bodyStyle.Render(w.err.Error()) + "\n\n" +
			footerStyle.Render("press esc to close")
	case w.done && w.kind == kindGroupAdd:
		body = okStyle.Render("✓ added to "+w.addGroup) + "\n\n" +
			footerStyle.Render("press esc to close")
	case w.done:
		body = okStyle.Render("✓ installed") + "\n\n" +
			footerStyle.Render("press esc to close")
	default:
		body = w.viewStep()
	}

	return header + "\n\n" + body
}

func (w installWizard) viewStep() string {
	if w.kind == kindSingle {
		switch w.step {
		case 1:
			return labelStyle.Render("Container image or project folder") + "\n" +
				mutedStyle.Render("A folder (/…, ~/…, ./…) makes a dev app: its dev command runs with hot reload.") + "\n\n" +
				inputBox(w.image, true) + w.completionList() + errLine(w.devErr) + "\n\n" +
				hint("[tab] complete folder   [enter] next   [esc] cancel")
		case stepDev:
			return labelStyle.Render("Dev app") + "  " + mutedStyle.Render(w.dev.Dir) + "\n" +
				mutedStyle.Render("Detected from the folder; the server gets $PORT and runs in /app.") + "\n\n" +
				labelStyle.Render("Command") + "\n" + inputBox(w.devCmd, w.devCmd.Focused()) + "\n" +
				labelStyle.Render("Port") + "\n" + inputBox(w.devPort, w.devPort.Focused()) + "\n" +
				labelStyle.Render("Runtime image") + "\n" + inputBox(w.devImage, w.devImage.Focused()) +
				errLine(w.devErr) + "\n\n" +
				hint("[tab] switch field   [enter] next   [esc] cancel")
		case 2:
			if w.dev != nil {
				return w.viewHostStep("Hostnames (.localhost works without DNS)")
			}
			return w.viewHostStep("Public hostnames")
		case 3:
			return labelStyle.Render("Database") + "\n\n" +
				dbPicker(w.dbIdx) + "\n\n" +
				hint("[← →] choose   [enter] next   [esc] cancel")
		case 4:
			return w.viewEnvFileStep()
		case 5:
			db := dbChoices[w.dbIdx]
			envLine := ""
			if w.envVars != nil {
				envLine = kv("env", fmt.Sprintf("%d var(s) from %s", len(w.envVars), w.envFile.Value()))
			}
			source := kv("image", w.image.Value())
			if w.dev != nil {
				source = kv("folder", w.dev.Dir) +
					kv("run", w.dev.Cmd) +
					kv("port", strconv.Itoa(w.dev.Port)) +
					kv("in", w.dev.Image)
			}
			return labelStyle.Render("Confirm") + "\n\n" +
				source +
				w.hostKV() +
				kv("db", db) +
				envLine + "\n" +
				btnStyle.Render(" Install ") + "\n\n" +
				hint("[enter] install   [esc] cancel")
		}
	} else if w.kind == kindGroupAdd {
		switch w.step {
		case 1:
			return w.viewGroupPick()
		case 3:
			return w.viewGroupApps("Apps in "+w.addGroup, "[enter] next")
		case 4:
			return w.viewEnvFileStep()
		case 5:
			envLine := ""
			if w.envVars != nil {
				envLine = kv("env", fmt.Sprintf("%d var(s) from %s", len(w.envVars), w.envFile.Value()))
			}
			return labelStyle.Render("Confirm") + "\n\n" +
				kv("group", w.addGroup) +
				w.hostKV() +
				envLine +
				labelStyle.Render("add") + "\n" + w.groupAppRows(w.groupApps) + "\n" +
				btnStyle.Render(" Add to group ") + "\n\n" +
				hint("[enter] add   [esc] cancel")
		}
	} else {
		switch w.step {
		case 1:
			return w.viewHostStep("Public hostnames (shared)")
		case 2:
			return labelStyle.Render("Shared database") + "\n\n" +
				dbPicker(w.dbIdx) + "\n\n" +
				hint("[← →] choose   [enter] next   [esc] cancel")
		case 3:
			return w.viewGroupApps("Apps in this group", "[enter] next")
		case 4:
			return w.viewEnvFileStep()
		case 5:
			db := dbChoices[w.dbIdx]
			rows := ""
			for i, a := range w.groupApps {
				rows += fmt.Sprintf("  %d. %s  %s\n", i+1, bodyStyle.Render(a.Path), mutedStyle.Render(appSource(a.Image, a.Dev)))
			}
			envLine := ""
			if w.envVars != nil {
				envLine = kv("env", fmt.Sprintf("%d var(s) from %s (shared)", len(w.envVars), w.envFile.Value()))
			}
			return labelStyle.Render("Confirm") + "\n\n" +
				w.hostKV() +
				kv("db", db) +
				envLine +
				labelStyle.Render("apps") + "\n" + rows + "\n" +
				btnStyle.Render(" Install group ") + "\n\n" +
				hint("[enter] install   [esc] cancel")
		}
	}
	return ""
}

// viewGroupApps is the apps step of both group flows: the apps already in the
// group (when adding), the ones queued so far, and the image + path inputs.
func (w installWizard) viewGroupApps(label, next string) string {
	existing := ""
	for _, a := range w.addExisting {
		existing += fmt.Sprintf("  · %s  %s\n", mutedStyle.Render(a.Path), mutedStyle.Render(appSource(a.Image, a.Dev)))
	}
	rows := w.groupAppRows(w.groupApps)
	if len(w.groupApps) == 0 {
		rows = mutedStyle.Render("  (no apps yet — fill image + path and press [ctrl+a])\n")
	}
	return labelStyle.Render(label) + "\n" + existing + rows + "\n" +
		labelStyle.Render("Image or project folder") + "\n" +
		inputBox(w.groupImage, w.groupImage.Focused()) + w.completionList() + "\n" +
		labelStyle.Render("Path") + "\n" +
		inputBox(w.groupPath, w.groupPath.Focused()) + errLine(w.devErr) + "\n\n" +
		hint("[tab] complete folder / switch field   [ctrl+a] add app   [ctrl+d] remove last   "+next+"   [esc] cancel")
}

func (w installWizard) groupAppRows(apps []installer.GroupApp) string {
	rows := ""
	for i, a := range apps {
		rows += fmt.Sprintf("  %d. %s  %s\n", i+1, bodyStyle.Render(a.Path), mutedStyle.Render(appSource(a.Image, a.Dev)))
	}
	return rows
}

// appSource is what an app runs, for wizard lists: its image, or "dev <folder>".
func appSource(image string, dev *state.DevSpec) string {
	if dev != nil {
		return "dev " + dev.Dir
	}
	return image
}

// errLine renders an error under an input, or nothing.
func errLine(err string) string {
	if err == "" {
		return ""
	}
	return "\n" + badStyle.Render("✗ "+err)
}

// viewGroupPick lists the installed groups for the "app in a group" flow.
func (w installWizard) viewGroupPick() string {
	if w.hostErr != "" {
		return badStyle.Render("✗ "+w.hostErr) + "\n\n" + hint("[esc] close")
	}
	if len(w.addGroups) == 0 {
		return mutedStyle.Render("No groups installed yet. Install one with \"group\" first.") + "\n\n" +
			hint("[esc] close")
	}
	rows := ""
	for i, g := range w.addGroups {
		circle, name := "○", bodyStyle.Render(g.Slug)
		if i == w.addIdx {
			circle, name = "●", lipgloss.NewStyle().Bold(true).Foreground(colFg).Render(g.Slug)
		}
		rows += "  " + lipgloss.NewStyle().Foreground(colAccent).Render(circle) + " " + name + "  " +
			mutedStyle.Render(fmt.Sprintf("%s · %d app(s)", g.Hostname, len(g.Apps))) + "\n"
	}
	return labelStyle.Render("Group") + "\n\n" + rows + "\n" +
		hint("[↑ ↓] choose   [enter] next   [esc] cancel")
}

func (w installWizard) viewHostStep(label string) string {
	errLine := ""
	if w.hostErr != "" {
		errLine = "\n" + badStyle.Render("✗ "+w.hostErr)
	}
	return labelStyle.Render(label) + "\n" +
		mutedStyle.Render("First is primary; separate with commas. *.example.com = every subdomain.") + "\n\n" +
		inputBox(w.host, true) + errLine + "\n\n" +
		hint("[enter] next   [esc] cancel")
}

// hostKV renders the confirm-screen hostname lines.
func (w installWizard) hostKV() string {
	out := kv("host", w.primary)
	if len(w.aliases) > 0 {
		out += kv("also", strings.Join(state.HostNames("", w.aliases), ", "))
	}
	return out
}

func (w installWizard) viewEnvFileStep() string {
	errLine := ""
	if w.envErr != "" {
		errLine = "\n" + badStyle.Render("✗ "+w.envErr)
	}
	return labelStyle.Render("Env file") + "\n" +
		mutedStyle.Render("Path to a .env file on this machine (leave blank to skip)") + "\n\n" +
		inputBox(w.envFile, true) + errLine + "\n\n" +
		hint("[enter] next   [esc] cancel")
}

func kv(k, v string) string {
	return labelStyle.Render(fmt.Sprintf("%-6s", k)) + " " + bodyStyle.Render(v) + "\n"
}

func hint(s string) string { return footerStyle.Render(s) }

func inputBox(ti textinput.Model, focused bool) string {
	style := inputBoxStyle
	if focused {
		style = inputBoxFocused
	}
	return style.Width(ti.Width + 2).Render(ti.View())
}

func dbPicker(idx int) string {
	parts := make([]string, len(dbChoices))
	for i, c := range dbChoices {
		if i == idx {
			parts[i] = btnStyle.Render(" " + c + " ")
		} else {
			parts[i] = lipgloss.NewStyle().
				Border(lipgloss.NormalBorder()).
				BorderForeground(colBorder).
				Padding(0, 1).
				Render(c)
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, parts...)
}

// ---- async install commands ----

type installLogMsg string

func runInstallSingle(image string, dev *state.DevSpec, host string, aliases []state.Host, dbEngine string, env map[string]string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, err := installer.InstallSingle(ctx, installer.SingleSpec{
			Image:    image,
			Dev:      dev,
			Hostname: host,
			Aliases:  aliases,
			DBEngine: dbEngine,
			Env:      env,
		}, progressSend())
		return opResultMsg{slug: host, op: "install", err: err}
	}
}

func runAddGroupApps(group string, apps []installer.GroupApp) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_, err := installer.AddGroupApps(ctx, group, apps, progressSend())
		return opResultMsg{slug: group, op: "install", err: err}
	}
}

func runInstallGroup(host string, aliases []state.Host, dbEngine string, apps []installer.GroupApp) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_, err := installer.InstallGroup(ctx, installer.GroupSpec{
			Hostname: host,
			Aliases:  aliases,
			DBEngine: dbEngine,
			Apps:     apps,
		}, progressSend())
		return opResultMsg{slug: host, op: "install", err: err}
	}
}
