package app

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/infrastructure/transfer"
)

func TestFilterAndSortRemoteEntries(t *testing.T) {
	now := time.Now()
	entries := []remoteEntry{
		{Name: "b.txt", Size: 10, ModTime: now.Add(-time.Hour)},
		{Name: "a.txt", Size: 20, ModTime: now},
		{Name: ".secret", Size: 30, ModTime: now.Add(-2 * time.Hour)},
		{Name: "dir", Dir: true, Size: 1},
	}
	hidden := filterAndSortRemoteEntries(append([]remoteEntry(nil), entries...), false, "name")
	if len(hidden) != 3 || hidden[0].Name != "dir" || hidden[1].Name != "a.txt" || hidden[2].Name != "b.txt" {
		t.Fatalf("hidden/name order = %#v", hidden)
	}
	bySize := filterAndSortRemoteEntries(append([]remoteEntry(nil), entries...), true, "size")
	if len(bySize) != 4 || bySize[1].Name != ".secret" || bySize[2].Name != "a.txt" || bySize[3].Name != "b.txt" {
		t.Fatalf("size order = %#v", bySize)
	}
	byTime := filterAndSortRemoteEntries(append([]remoteEntry(nil), entries...), true, "time")
	if byTime[1].Name != "a.txt" || byTime[2].Name != "b.txt" || byTime[3].Name != ".secret" {
		t.Fatalf("time order = %#v", byTime)
	}

	reverseRemoteGroups(byTime)
	if !byTime[0].Dir || byTime[1].Name != ".secret" || byTime[2].Name != "b.txt" || byTime[3].Name != "a.txt" {
		t.Fatalf("reverse order = %#v", byTime)
	}
}

func TestRemoteBreadcrumbs(t *testing.T) {
	cases := []struct {
		in   string
		want []remoteCrumb
	}{
		{"/", []remoteCrumb{{Name: "/", Path: "/"}}},
		{"/home//deploy/./app", []remoteCrumb{{Name: "/", Path: "/"}, {Name: "home", Path: "/home"}, {Name: "deploy", Path: "/home/deploy"}, {Name: "app", Path: "/home/deploy/app"}}},
		{".", []remoteCrumb{{Name: ".", Path: "."}}},
		{"logs/../app//current", []remoteCrumb{{Name: "app", Path: "app"}, {Name: "current", Path: "app/current"}}},
		{"../shared", []remoteCrumb{{Name: "..", Path: ".."}, {Name: "shared", Path: "../shared"}}},
	}
	for _, tc := range cases {
		if got := remoteBreadcrumbs(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("remoteBreadcrumbs(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
}

func TestCompactRemoteBreadcrumbs(t *testing.T) {
	crumbs := remoteBreadcrumbs("/srv/app/releases/current/bin")
	hidden, visible := compactRemoteBreadcrumbs(crumbs, filePanelBreadcrumbTail)
	if len(hidden) != 2 || hidden[0].Path != "/" || hidden[1].Path != "/srv" {
		t.Fatalf("hidden crumbs = %#v, want root and /srv", hidden)
	}
	wantVisible := []string{"/srv/app", "/srv/app/releases", "/srv/app/releases/current", "/srv/app/releases/current/bin"}
	if len(visible) != len(wantVisible) {
		t.Fatalf("visible crumbs = %#v", visible)
	}
	for i, want := range wantVisible {
		if visible[i].Path != want {
			t.Fatalf("visible[%d] = %#v, want %q", i, visible[i], want)
		}
	}
	hidden, visible = compactRemoteBreadcrumbs(remoteBreadcrumbs("/srv/app"), filePanelBreadcrumbTail)
	if len(hidden) != 0 || len(visible) != 3 {
		t.Fatalf("short path compacted: hidden=%#v visible=%#v", hidden, visible)
	}
}

func TestFormatSFTPProgressAndPermissions(t *testing.T) {
	got := formatSFTPProgress(transfer.Progress{Direction: transfer.Download, Bytes: 512, Total: 1024})
	if got != "download：50%（512 B / 1.0 KiB）" {
		t.Fatalf("progress = %q", got)
	}
	if got := permissionText(0o755); got != "-rwxr-xr-x" {
		t.Fatalf("permissionText(0755) = %q", got)
	}
	if got := permissionText(fs.ModeDir | 0o750); got != "drwxr-x---" {
		t.Fatalf("permissionText(dir 0750) = %q", got)
	}
	if got := permissionText(fs.ModeSymlink | 0o777); got != "lrwxrwxrwx" {
		t.Fatalf("permissionText(symlink) = %q", got)
	}
}

func TestNormalizeTerminalDirectory(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{raw: "/srv/app", want: "/srv/app", ok: true},
		{raw: " /srv/../srv/app/ ", want: "/srv/app", ok: true},
		{raw: "/", want: "/", ok: true},
		{raw: "", ok: false},
		{raw: "app", ok: false},
		{raw: "../app", ok: false},
		{raw: "/srv/\x00app", ok: false},
	} {
		got, ok := normalizeTerminalDirectory(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("normalizeTerminalDirectory(%q) = %q, %v; want %q, %v", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTransferMetrics(t *testing.T) {
	start := time.Unix(100, 0)
	if speed, eta := transferMetrics(1000, 6000, start, start.Add(10*time.Second)); speed != 100 || eta != 50 {
		t.Fatalf("transferMetrics = %d B/s, %d s; want 100 B/s, 50 s", speed, eta)
	}
	if speed, eta := transferMetrics(1000, 6000, start, start.Add(99*time.Millisecond)); speed != 0 || eta != 0 {
		t.Fatalf("short transferMetrics = %d B/s, %d s; want zero", speed, eta)
	}
	if speed, eta := transferMetrics(6000, 6000, start, start.Add(10*time.Second)); speed != 600 || eta != 0 {
		t.Fatalf("finished transferMetrics = %d B/s, %d s; want 600 B/s, 0 s", speed, eta)
	}
	if speed, eta := transferMetrics(1000, 6000, time.Time{}, start); speed != 0 || eta != 0 {
		t.Fatalf("unstarted transferMetrics = %d B/s, %d s; want zero", speed, eta)
	}
}

func TestFilePanelRendersDockedControlsAndRows(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv/app"
	p.pathEdit.Set(p.path)
	now := time.Now()
	p.entries = []remoteEntry{
		{Name: "logs", Dir: true, Mode: fs.ModeDir | 0o755, ModTime: now},
		{Name: "notes.txt", Size: 1280, Mode: 0o644, ModTime: now},
	}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	for _, label := range []string{uiT030, uiT035, uiT229, uiT508, uiT384, uiT088, uiT233, uiT509, "logs", "notes.txt"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("docked file panel does not show %q", label)
		}
	}
	if _, ok := tt.Find(uiT353 + "/srv"); !ok {
		t.Fatal("docked file panel does not show breadcrumb")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("opening the docked file panel rendered a dialog: %+v", info)
		}
	}
	if err := tt.Click("notes.txt"); err != nil {
		t.Fatal(err)
	}
	if got := p.selected.Peek(); got != "notes.txt" {
		t.Fatalf("selected entry = %q, want notes.txt", got)
	}
}

func TestFilePanelRemainsInteractiveDuringTransferProgress(t *testing.T) {
	previous := runTransferOnMain
	runTransferOnMain = func(fn func()) { fn() }
	t.Cleanup(func() { runTransferOnMain = previous })

	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.entries = []remoteEntry{{Name: "notes.txt", Mode: 0o644, Size: 1024}}
	task := &progressTransferTask{}
	active := &fileTransfer{
		id: "active-upload", panel: p, panelKey: "h1", name: "upload.bin",
		direction: transfer.Upload, state: transfer.StateRunning, total: 100, bytes: 10, task: task,
	}
	a.fileTransfers = append(a.fileTransfers, active)

	tt := ui.NewTester(func() { a.sftpPanel() }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	progress := func(bytes int64) {
		(&transferProgressWrap{a: a, tr: active}).report(transfer.Progress{
			Direction: transfer.Upload, Bytes: bytes, Total: 100,
		})
		tt.Frame()
	}

	row, ok := tt.AccessNamed("notes.txt")
	if !ok {
		t.Fatal("file row is missing")
	}
	rowPoint := row.Bounds.Center()
	tt.PressButton(rowPoint, 0, 1)
	panelRev := a.filePanelRev.Peek()
	progress(40)
	tt.ReleaseButton(rowPoint, 0)
	if got := a.filePanelRev.Peek(); got != panelRev {
		t.Fatal("upload progress rebuilt the whole file panel")
	}
	if !tt.HasText("40%") {
		t.Fatal("active transfer progress did not update while the file panel stayed mounted")
	}
	if got := p.selected.Peek(); got != "notes.txt" {
		t.Fatalf("selecting a file during upload left selection %q", got)
	}

	tab, ok := tt.AccessNamed(uiT532)
	if !ok {
		t.Fatal("transfer tab is missing")
	}
	tabPoint := tab.Bounds.Center()
	tt.PressButton(tabPoint, 0, 1)
	progress(60)
	tt.ReleaseButton(tabPoint, 0)
	tt.Frame()
	if !tt.HasText("60%") {
		t.Fatal("transfer progress was not visible after opening the transfer tab")
	}
	if p.view != "transfers" {
		t.Fatalf("transfer tab did not open while upload progress was updating: view=%q", p.view)
	}

	cancel, ok := tt.AccessNamed(uiT588)
	if !ok {
		t.Fatal("active transfer cancel button is missing")
	}
	cancelPoint := cancel.Bounds.Center()
	tt.PressButton(cancelPoint, 0, 1)
	progress(80)
	tt.ReleaseButton(cancelPoint, 0)
	if !tt.HasText("80%") {
		t.Fatal("transfer progress did not update in the transfer list")
	}
	if !task.canceled {
		t.Fatal("cancel transfer button did not respond during upload progress")
	}
}

type progressTransferTask struct {
	canceled bool
}

func (t *progressTransferTask) Start(context.Context) error { return nil }
func (t *progressTransferTask) Retry(context.Context) error { return nil }
func (t *progressTransferTask) Cancel()                     { t.canceled = true }
func (t *progressTransferTask) Wait(context.Context) (transfer.Snapshot, error) {
	return transfer.Snapshot{}, nil
}
func (t *progressTransferTask) Snapshot() transfer.Snapshot { return transfer.Snapshot{} }
func (t *progressTransferTask) Error() error                { return nil }

func TestFilePanelBreadcrumbUsesCompactEllipsisAndCurrentStyle(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv/app/releases/current/bin"
	p.pathEdit.Set(p.path)
	tt := ui.NewTester(func() { a.sftpPanel() }, 360, 600)
	tt.Frame()
	defer tt.Close()

	ellipsis := accessInfo(t, tt, uiT836)
	if ellipsis.Bounds.X > 7 {
		t.Fatalf("breadcrumb ellipsis starts at %.1f, want compact outer padding", ellipsis.Bounds.X)
	}
	if ellipsis.Bounds.H < 19 || ellipsis.Bounds.H > 21 {
		t.Fatalf("ellipsis height = %.1f, want 20", ellipsis.Bounds.H)
	}
	separator := textAccessInfo(t, tt, ">")
	if separator.Bounds.W > 8.1 {
		t.Fatalf("separator width = %.1f, want at most 8", separator.Bounds.W)
	}
	separatorCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleText && info.Name == ">" {
			separatorCount++
		}
	}
	if separatorCount != 4 {
		t.Fatalf("breadcrumb separator count = %d, want 4", separatorCount)
	}
	if _, ok := tt.AccessNamed(uiT353 + "/srv"); ok {
		t.Fatal("collapsed ancestor breadcrumb is still rendered")
	}
	for _, path := range []string{
		"/srv/app", "/srv/app/releases", "/srv/app/releases/current", "/srv/app/releases/current/bin",
	} {
		if _, ok := tt.AccessNamed(uiT353 + path); !ok {
			t.Fatalf("visible breadcrumb %q is missing", path)
		}
	}
	current := accessInfo(t, tt, uiT353+"/srv/app/releases/current/bin")
	if current.Bounds.H < 19 || current.Bounds.H > 21 {
		t.Fatalf("current breadcrumb height = %.1f, want 20", current.Bounds.H)
	}
	if current.Bounds.X+current.Bounds.W > 361 {
		t.Fatalf("current breadcrumb escapes the compact file panel: %+v", current.Bounds)
	}

	if err := tt.Click(uiT836); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("/srv"); err != nil {
		t.Fatalf("hidden ancestor menu is missing /srv: %v", err)
	}
	tt.Frame()
	if p.path != "/srv" {
		t.Fatalf("breadcrumb menu navigation left path %q, want /srv", p.path)
	}
}

func TestFilePanelPropertiesActionEnabledOnlyForSingleSelection(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv"
	p.pathEdit.Set(p.path)
	p.entries = []remoteEntry{
		{Name: "one.txt", Mode: 0o644},
		{Name: "two.txt", Mode: 0o644},
	}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	props, ok := tt.AccessByRole(ui.RoleButton, uiT547)
	if !ok {
		t.Fatal("properties action not found")
	}
	if !props.Disabled {
		t.Fatal("properties action should be disabled without a selected target")
	}
	if err := tt.Click(uiT547); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fileDialogOpen.Peek() {
		t.Fatal("disabled properties action opened a dialog")
	}

	a.selectFileEntry(p, "one.txt", 0)
	tt.Frame()
	props, _ = tt.AccessByRole(ui.RoleButton, uiT547)
	if props.Disabled {
		t.Fatal("properties action stayed disabled for a single selected target")
	}
	if err := tt.Click(uiT547); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fileDialogOpen.Peek() || a.fileDialogMode != "properties" {
		t.Fatalf("properties action = open:%v mode:%q, want properties dialog", a.fileDialogOpen.Peek(), a.fileDialogMode)
	}
	a.closeFileDialog()

	a.selectFileEntry(p, "two.txt", ui.Cmd)
	tt.Frame()
	props, _ = tt.AccessByRole(ui.RoleButton, uiT547)
	if !props.Disabled {
		t.Fatal("properties action should be disabled for multiple selected targets")
	}
}

func TestFilePanelOperationsUseInAppDialogsAndValidation(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/remote"
	p.pathEdit.Set(p.path)
	fake := newFakeRemoteFS()
	p.fs = fake
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if err := tt.Click(uiT229); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fileDialogOpen.Peek() || a.fileDialogMode != "mkdir" {
		t.Fatal("new directory button did not open the in-app dialog")
	}
	foundDialog := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			foundDialog = true
			break
		}
	}
	if !foundDialog {
		t.Fatal("mkdir operation did not render a RoleDialog")
	}
	if err := tt.Click(uiT098); err != nil {
		t.Fatal(err)
	}

	a.openFileDialog("mkdir", "")
	a.fileDialogName.Set("bad/name")
	a.submitFileDialog()
	if !a.fileDialogOpen.Peek() || a.fileDialogErr.Peek() != uiT223 {
		t.Fatalf("invalid name did not stay in dialog: open=%v err=%q", a.fileDialogOpen.Peek(), a.fileDialogErr.Peek())
	}
	a.fileDialogName.Set("logs")
	a.submitFileDialog()
	if a.fileDialogOpen.Peek() || !reflect.DeepEqual(fake.mkdirs, []string{"/remote/logs"}) {
		t.Fatalf("mkdir result = open:%v paths:%v", a.fileDialogOpen.Peek(), fake.mkdirs)
	}

	a.openFileDialog("create", "")
	a.fileDialogName.Set("notes.txt")
	a.submitFileDialog()
	if !reflect.DeepEqual(fake.created, []string{"/remote/notes.txt"}) {
		t.Fatalf("created paths = %v", fake.created)
	}

	fake.infos["/remote/notes.txt"] = fakeFileInfo{name: "notes.txt", mode: 0o644}
	a.openFileDialog("create", "")
	a.fileDialogName.Set("notes.txt")
	a.submitFileDialog()
	if a.fileDialogErr.Peek() != uiT530 || len(fake.created) != 1 {
		t.Fatalf("existing file was not rejected: err=%q created=%v", a.fileDialogErr.Peek(), fake.created)
	}
	a.closeFileDialog()

	fake.infos["/remote/old.txt"] = fakeFileInfo{name: "old.txt", mode: 0o644}
	p.selected.Set("old.txt")
	a.openFileDialog("rename", "old.txt")
	a.fileDialogName.Set("new.txt")
	a.submitFileDialog()
	if len(fake.renames) != 1 || fake.renames[0] != [2]string{"/remote/old.txt", "/remote/new.txt"} {
		t.Fatalf("rename calls = %v", fake.renames)
	}

	a.requestSftpDelete("new.txt")
	if !a.fileDialogOpen.Peek() || a.fileDialogMode != "delete" {
		t.Fatal("delete request did not open the confirmation dialog")
	}
	a.confirmSftpDelete()
	if !reflect.DeepEqual(fake.removes, []string{"/remote/new.txt"}) {
		t.Fatalf("delete calls = %v", fake.removes)
	}
}

func TestFilePanelFollowsActiveTabAndPane(t *testing.T) {
	a := uiAppFixture(t)
	first := a.ensureFilePanel("h1")
	first.open = true
	first.path = "/one"
	first.entries = []remoteEntry{{Name: "only-one.txt", Mode: 0o644}}

	second := a.ensureFilePanel("h2")
	second.open = true
	second.path = "/two"
	second.entries = []remoteEntry{{Name: "only-two.txt", Mode: 0o644}}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if _, ok := tt.Find("only-one.txt"); !ok {
		t.Fatal("first tab does not show its docked file panel")
	}
	if _, ok := tt.Find("only-two.txt"); ok {
		t.Fatal("first tab leaked the second tab's file panel")
	}
	a.tabIdx.Set(1)
	tt.Frame()
	if _, ok := tt.Find("only-two.txt"); !ok {
		t.Fatal("second tab does not show its own docked file panel")
	}
	if _, ok := tt.Find("only-one.txt"); ok {
		t.Fatal("second tab leaked the first tab's file panel")
	}

	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", panes: []string{"h1", "h1#pane.1"}, paneIdx: 0}})
	a.tabIdx.Set(0)
	first.path = "/left"
	first.entries = []remoteEntry{{Name: "left-pane.txt", Mode: 0o644}}
	a.touchFilePanel()
	right := a.ensureFilePanel("h1#pane.1")
	right.open = true
	right.path = "/right"
	right.entries = []remoteEntry{{Name: "right-pane.txt", Mode: 0o644}}
	a.touchFilePanel()
	tt.Frame()
	if _, ok := tt.Find("left-pane.txt"); !ok {
		t.Fatalf("left split pane does not show its file panel; texts=%v panels=%v", tt.Texts(), a.filePanels)
	}
	a.setActivePane("h1#pane.1")
	tt.Frame()
	if _, ok := tt.Find("right-pane.txt"); !ok {
		t.Fatal("right split pane does not show its own file panel")
	}
	if _, ok := tt.Find("left-pane.txt"); ok {
		t.Fatal("right split pane leaked the left pane's file panel")
	}
}

func TestFilePanelFollowsTerminalDirectory(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.follow = true
	p.path = "/"
	p.pathEdit.Set(p.path)
	fake := newFakeRemoteFS()
	fake.entries["/srv/app"] = []fs.DirEntry{fakeDirEntry{name: "deploy.log", mode: 0o644}}
	p.fs = fake

	a.applyTerminalDirectory("h1", "/srv/../srv/app")
	if p.path != "/srv/app" || p.followLast != "/srv/app" {
		t.Fatalf("followed panel path = %q, last = %q", p.path, p.followLast)
	}
	if len(p.entries) != 1 || p.entries[0].Name != "deploy.log" {
		t.Fatalf("followed panel entries = %+v", p.entries)
	}

	a.applyTerminalDirectory("h1", "relative/path")
	if p.path != "/srv/app" {
		t.Fatalf("invalid terminal directory changed panel path to %q", p.path)
	}
}

func TestFilePanelDoubleClickEntersDirectory(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv"
	p.pathEdit.Set(p.path)
	p.entries = []remoteEntry{{Name: "logs", Dir: true, Mode: fs.ModeDir | 0o755}}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	rect, ok := tt.Find("logs")
	if !ok {
		t.Fatal("directory row not found")
	}
	madeBeforeClick := tt.Stats().Made
	tt.ClickAt(rect.Center())
	if p.selected.Peek() != "logs" {
		t.Fatalf("selected entry = %q, want logs", p.selected.Peek())
	}
	if got := tt.Stats().Made; got != madeBeforeClick {
		t.Fatalf("single click rebuilt UI: made %d nodes, want %d", got-madeBeforeClick, 0)
	}
	rect, ok = tt.Find("logs")
	if !ok {
		t.Fatal("directory row disappeared after single click")
	}
	tt.ClickCount(rect.Center(), 2)
	if got := p.path; got != "/srv/logs" {
		t.Fatalf("path after double click = %q, want /srv/logs", got)
	}
}

func TestFilePanelParentDirectoryRow(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv/app"
	p.pathEdit.Set(p.path)
	p.entries = []remoteEntry{{Name: "logs", Dir: true, Mode: fs.ModeDir | 0o755}}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	parent, ok := tt.Find("..")
	if !ok {
		t.Fatal("non-root directory is missing the parent directory row")
	}
	child, ok := tt.Find("logs")
	if !ok {
		t.Fatal("directory row missing")
	}
	if parent.Y >= child.Y {
		t.Fatalf("parent row is not first: parent=%+v child=%+v", parent, child)
	}

	madeBeforeClick := tt.Stats().Made
	tt.ClickAt(parent.Center())
	if got := tt.Stats().Made; got != madeBeforeClick {
		t.Fatalf("single click on parent rebuilt UI: made %d nodes", got-madeBeforeClick)
	}
	parent, _ = tt.Find("..")
	tt.ClickCount(parent.Center(), 2)
	if p.path != "/srv" {
		t.Fatalf("path after double click on parent = %q, want /srv", p.path)
	}
	if p.selected.Peek() != "" {
		t.Fatalf("parent row should not become a selectable file: selected=%q", p.selected.Peek())
	}

	p.path = "/"
	p.pathEdit.Set(p.path)
	p.entries = nil
	a.touchFilePanel()
	tt.Frame()
	if _, ok := tt.Find(".."); ok {
		t.Fatal("root directory should not show a parent directory row")
	}
}

func TestFilePanelDisplayEntriesForRootAndEmptyDirectory(t *testing.T) {
	if !remoteHasParent("/srv/app") || !remoteHasParent("logs") {
		t.Fatal("non-root paths should have a parent")
	}
	if remoteHasParent("/") || remoteHasParent(".") {
		t.Fatal("root and current-directory paths should not have a parent")
	}
	empty := &filePanel{path: "/srv/app"}
	entries := filePanelDisplayEntries(empty)
	if len(entries) != 1 || entries[0].Name != ".." || !entries[0].Dir {
		t.Fatalf("empty non-root entries = %+v", entries)
	}
	root := &filePanel{path: "/"}
	if len(filePanelDisplayEntries(root)) != 0 {
		t.Fatal("root directory should not synthesize a parent entry")
	}
}

func TestFileButtonTogglesDockWithoutOpeningDialog(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.entries = []remoteEntry{{Name: "dock.txt", Mode: 0o644}}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	button, ok := tt.AccessByRole(ui.RoleButton, uiT221)
	if !ok {
		t.Fatal("session toolbar is missing the file management button")
	}
	tt.ClickAt(button.Bounds.Center())
	tt.Frame()
	if p.open {
		t.Fatal("file management toolbar button did not close the docked panel")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("file management toggle opened a dialog: %+v", info)
		}
	}
}

func TestFilePanelsAreReleasedWithTabsAndWindow(t *testing.T) {
	a := uiAppFixture(t)
	fake := newFakeRemoteFS()
	p := a.ensureFilePanel("h1")
	p.open = true
	p.fs = fake
	a.closeFilePanelCurrent()
	if p.open || a.filePanels["h1"] != p {
		t.Fatal("closing the dock should preserve the panel's per-pane state")
	}
	a.closeTabByKey("h1")
	if _, ok := a.filePanels["h1"]; ok {
		t.Fatal("closing a tab did not release its file panel")
	}
	if !fake.closed {
		t.Fatal("closing a tab did not close the SFTP subsystem")
	}
	a.ensureFilePanel("h2").open = true
	a.closeAllFilePanels()
	if len(a.filePanels) != 0 {
		t.Fatalf("file panels remain after window shutdown: %d", len(a.filePanels))
	}
}

func TestSavingSettingsPreservesDockWidths(t *testing.T) {
	a := uiAppFixture(t)
	a.sideW.Set(275)
	a.filePanelW.Set(480)
	a.openSettings()
	saved := false
	ui.NewTester(func() {
		if !saved {
			saved = true
			a.saveSettingsForm()
		}
	}, 300, 200)
	got := appSettings(a)
	if got.SideWidth != 275 || got.FilePanelWidth != 480 {
		t.Fatalf("saved dock widths = sidebar:%.0f file:%.0f", got.SideWidth, got.FilePanelWidth)
	}
	if a.sideW.Peek() != 275 || a.filePanelW.Peek() != 480 {
		t.Fatalf("live dock widths changed after settings save: sidebar:%.0f file:%.0f", a.sideW.Peek(), a.filePanelW.Peek())
	}
}

func TestFilePanelNarrowHeaderHidesLabelsWithoutOverflow(t *testing.T) {
	a := uiAppFixture(t)
	a.filePanelW.Set(280)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.follow = true
	p.entries = []remoteEntry{{Name: "a-long-remote-file-name.txt", Mode: 0o644, Size: 1024}}
	a.fileTransfers = append(a.fileTransfers, &fileTransfer{panel: p, panelKey: "h1", state: transfer.StateRunning})
	tt := ui.NewTester(func() { a.sftpPanel() }, 280, 600)

	if _, ok := tt.Find(uiT221); ok {
		t.Fatal("narrow file panel still renders the title text")
	}
	narrowTabWidths := map[string]float32{}
	for _, label := range []string{uiT531, uiT532} {
		info, ok := tt.AccessNamed(label)
		if !ok {
			t.Fatalf("narrow file panel is missing %q tab control", label)
		}
		narrowTabWidths[label] = info.Bounds.W
		if info.Bounds.W >= 32 {
			t.Fatalf("narrow file panel still renders the %q tab label: width=%.1f", label, info.Bounds.W)
		}
	}
	for _, info := range tt.AccessAll() {
		b := info.Bounds
		if b.W == 0 || b.H == 0 {
			continue
		}
		if b.X < -1 || b.X+b.W > 281 {
			t.Fatalf("control %q overflows narrow file panel: bounds=%+v", info.Name, b)
		}
	}

	a.filePanelW.Set(430)
	tt.Resize(430, 600)
	if _, ok := tt.Find(uiT221); !ok {
		t.Fatal("wide file panel did not restore the title")
	}
	for _, label := range []string{uiT531, uiT532} {
		info, ok := tt.AccessNamed(label)
		if !ok || info.Bounds.W <= narrowTabWidths[label] {
			t.Fatalf("wide file panel did not restore the %q tab label: %+v", label, info)
		}
	}
}

func TestFilePanelEffectiveWidthBounds(t *testing.T) {
	a := uiAppFixture(t)
	for _, tc := range []struct{ in, want float32 }{{100, 280}, {280, 280}, {500, 500}, {900, 720}} {
		a.filePanelW.Set(tc.in)
		if got := a.effectiveFilePanelWidth(); got != tc.want {
			t.Fatalf("effective width for %.0f = %.0f, want %.0f", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		panelWidth float32
		hasEntries bool
		want       float32
	}{
		{280, false, 279},
		{280, true, 559},
		{559, true, 559},
		{560, true, 559},
		{720, true, 719},
	} {
		if got := filePanelListContentWidth(tc.panelWidth, tc.hasEntries); got != tc.want {
			t.Fatalf("content width for panel %.0f entries=%v = %.0f, want %.0f", tc.panelWidth, tc.hasEntries, got, tc.want)
		}
	}
}

func TestFilePanelListScrollsHorizontallyWithoutOverlap(t *testing.T) {
	a := uiAppFixture(t)
	a.filePanelW.Set(280)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/srv/app"
	p.pathEdit.Set(p.path)
	longName := "a-very-long-remote-file-name-that-would-overflow-the-compact-sidebar.txt"
	const owner = "deployment-owner"
	modTime := time.Date(2026, 12, 18, 10, 20, 0, 0, time.Local)
	p.entries = []remoteEntry{{Name: longName, Size: 1024, Mode: 0o644, Owner: owner, ModTime: modTime}}

	tt := ui.NewTester(func() { a.sftpPanel() }, 280, 600)
	tt.Frame()
	defer tt.Close()

	name := textAccessInfo(t, tt, longName)
	if name.Bounds.W <= 0 {
		t.Fatalf("long file name is not visible at narrow width: %+v", name.Bounds)
	}
	if name.Bounds.X+name.Bounds.W > 281 {
		t.Fatalf("long file name escapes the file panel viewport: %+v", name.Bounds)
	}
	size := textAccessInfo(t, tt, "1.0 KiB")
	assertColumnsOrdered(t, "name", name.Bounds, "size", size.Bounds)

	scroll, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok {
		t.Fatal("file panel list has no scroll container")
	}
	tt.Scroll(scroll.Bounds.Center(), filePanelListMinWidth, 0)

	name = textAccessInfo(t, tt, longName)
	if name.Bounds.W != 0 {
		t.Fatalf("long file name did not scroll out of the viewport: %+v", name.Bounds)
	}
	permissions := textAccessInfo(t, tt, "-rw-r--r--")
	ownerCell := textAccessInfo(t, tt, owner)
	timeCell := textAccessInfo(t, tt, "12-18 10:20")
	assertColumnsOrdered(t, "permissions", permissions.Bounds, "owner", ownerCell.Bounds)
	assertColumnsOrdered(t, "owner", ownerCell.Bounds, "time", timeCell.Bounds)
	if timeCell.Bounds.X+timeCell.Bounds.W > 281 {
		t.Fatalf("time column escapes the file panel viewport after horizontal scroll: %+v", timeCell.Bounds)
	}
	if ownerCell.Bounds.W > filePanelOwnerWidth+0.01 {
		t.Fatalf("owner cell width = %.1f, want at most %.1f", ownerCell.Bounds.W, filePanelOwnerWidth)
	}

	tt.Resize(560, 600)
	tt.Frame()
	headers := []ui.AccessInfo{
		accessInfo(t, tt, uiT103),
		accessInfo(t, tt, uiT522),
		accessInfo(t, tt, uiT523),
		accessInfo(t, tt, uiT559),
		accessInfo(t, tt, uiT524),
	}
	cells := []ui.AccessInfo{
		textAccessInfo(t, tt, longName),
		textAccessInfo(t, tt, "1.0 KiB"),
		textAccessInfo(t, tt, "-rw-r--r--"),
		textAccessInfo(t, tt, owner),
		textAccessInfo(t, tt, "12-18 10:20"),
	}
	for i := 1; i < len(headers); i++ {
		assertColumnsOrdered(t, headers[i-1].Name, headers[i-1].Bounds, headers[i].Name, headers[i].Bounds)
		assertColumnsOrdered(t, cells[i-1].Name, cells[i-1].Bounds, cells[i].Name, cells[i].Bounds)
		if headers[i].Bounds.X+headers[i].Bounds.W > 560.01 || cells[i].Bounds.X+cells[i].Bounds.W > 560.01 {
			t.Fatalf("column %q escapes the 560px panel: header=%+v cell=%+v", headers[i].Name, headers[i].Bounds, cells[i].Bounds)
		}
	}
	for i := range headers {
		if headers[i].Bounds.X != cells[i].Bounds.X || headers[i].Bounds.W != cells[i].Bounds.W {
			t.Fatalf("header and cell for %q are misaligned: header=%+v cell=%+v", headers[i].Name, headers[i].Bounds, cells[i].Bounds)
		}
	}
}

func TestFilePanelSelectionModifiersAndPruning(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.entries = []remoteEntry{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}}

	a.selectFileEntry(p, "a", 0)
	a.selectFileEntry(p, "c", ui.Cmd)
	if got := p.selectedNames(); !reflect.DeepEqual(got, []string{"a", "c"}) || p.selectionCount() != 2 {
		t.Fatalf("cmd selection = %v count=%d", got, p.selectionCount())
	}
	a.selectFileEntry(p, "c", ui.Cmd)
	if got := p.selectedNames(); !reflect.DeepEqual(got, []string{"a"}) || p.selectionCount() != 1 {
		t.Fatalf("cmd toggle-off selection = %v count=%d", got, p.selectionCount())
	}

	a.selectFileEntry(p, "b", 0)
	a.selectFileEntry(p, "d", ui.Shift)
	if got := p.selectedNames(); !reflect.DeepEqual(got, []string{"b", "c", "d"}) || p.anchor != "b" {
		t.Fatalf("shift range selection = %v anchor=%q", got, p.anchor)
	}
	p.entries = []remoteEntry{{Name: "b"}, {Name: "d"}}
	p.pruneSelection()
	if p.selection["c"] || !p.selection["b"] || !p.selection["d"] || p.selected.Peek() != "d" {
		t.Fatalf("pruned selection = %v selected=%q", p.selection, p.selected.Peek())
	}
	p.clearSelection(a)
	if p.selectionCount() != 0 || p.anchor != "" || p.selected.Peek() != "" {
		t.Fatalf("clear selection left selection=%v anchor=%q selected=%q", p.selection, p.anchor, p.selected.Peek())
	}
}

func TestFileTransferQueueStateAndOverwriteConfirmation(t *testing.T) {
	a := uiAppFixture(t)
	settings := appSettings(a)
	settings.Transfer.MaxConcurrentFiles = 1
	if err := a.services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	p := a.ensureFilePanel("h1")
	fake := newFakeRemoteFS()
	root := t.TempDir()
	local := filepath.Join(root, "local.txt")
	if err := os.WriteFile(local, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.sftpLocalDir = root
	p.open = true
	p.path = "/remote"
	p.pathEdit.Set(p.path)
	p.fs = fake

	spec, _, _, err := a.newUploadSpec(p, local, "/remote/local.txt", int64(len("payload")))
	if err != nil {
		t.Fatal(err)
	}
	spec.overwrite = true
	tr := a.newFileTransfer(p, spec)
	if tr == nil || tr.id == "" || spec.request.ID != tr.id || !spec.request.Overwrite {
		t.Fatalf("new transfer = %+v request=%+v", tr, spec.request)
	}
	a.fileTransfers = append(a.fileTransfers, &fileTransfer{panel: p, panelKey: "h1", state: transfer.StateRunning})
	a.enqueueFileTransfer(tr)
	if tr.task == nil || tr.state != transfer.StatePending {
		t.Fatalf("queued transfer = task:%v state:%s err:%q", tr.task, tr.state, tr.err)
	}

	a2 := uiAppFixture(t)
	p2 := a2.ensureFilePanel("h1")
	fake2 := newFakeRemoteFS()
	fake2.infos["/remote/local.txt"] = fakeFileInfo{name: "local.txt", mode: 0o644}
	a2.sftpLocalDir = root
	p2.open = true
	p2.path = "/remote"
	p2.pathEdit.Set(p2.path)
	p2.fs = fake2
	a2.uploadPathsToPanel(p2, []string{local})
	if !a2.fileDialogOpen.Peek() || a2.fileDialogMode != "overwrite" {
		t.Fatalf("missing overwrite dialog: open=%v mode=%q", a2.fileDialogOpen.Peek(), a2.fileDialogMode)
	}
	before := len(a2.fileTransfers)
	a2.closeFileDialog()
	if len(a2.fileTransfers) != before {
		t.Fatalf("canceling overwrite started %d transfers", len(a2.fileTransfers)-before)
	}
	a2.fileTransfers = append(a2.fileTransfers, &fileTransfer{panel: p2, panelKey: "h1", state: transfer.StateRunning})
	a2.uploadPathsToPanel(p2, []string{local})
	a2.confirmSFTPOverwrite()
	if len(a2.fileTransfers) != before+2 || !a2.fileTransfers[len(a2.fileTransfers)-1].spec.request.Overwrite {
		t.Fatalf("confirming overwrite did not queue an overwrite transfer: %+v", a2.fileTransfers)
	}
}

func TestFilePanelRecursiveUploadAndDownloadPlans(t *testing.T) {
	a := uiAppFixture(t)
	root := t.TempDir()
	localRoot := filepath.Join(root, "tree")
	if err := os.MkdirAll(filepath.Join(localRoot, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "one.txt"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "sub", "two.txt"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.sftpLocalDir = root
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/remote"
	fake := newFakeRemoteFS()
	fake.infos["/remote/tree"] = fakeFileInfo{name: "tree", mode: fs.ModeDir | 0o755}
	p.fs = fake

	plan, err := a.planSFTPUpload(p, []string{localRoot})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.tasks) != 2 || len(plan.remoteDirs) != 1 || plan.remoteDirs[0] != "/remote/tree/sub" || len(plan.conflicts) != 0 {
		t.Fatalf("recursive upload plan = %+v", plan)
	}
	var names []string
	for _, task := range plan.tasks {
		names = append(names, task.remotePath)
	}
	if !reflect.DeepEqual(names, []string{"/remote/tree/one.txt", "/remote/tree/sub/two.txt"}) {
		t.Fatalf("upload task paths = %v", names)
	}

	dlPanel := a.ensureFilePanel("h2")
	dlPanel.open = true
	dlPanel.path = "/remote"
	dlFake := newFakeRemoteFS()
	dlFake.infos["/remote/tree"] = fakeFileInfo{name: "tree", mode: fs.ModeDir | 0o755}
	dlFake.infos["/remote/tree/one.txt"] = fakeFileInfo{name: "one.txt", mode: 0o644}
	dlFake.infos["/remote/tree/sub"] = fakeFileInfo{name: "sub", mode: fs.ModeDir | 0o755}
	dlFake.infos["/remote/tree/sub/two.txt"] = fakeFileInfo{name: "two.txt", mode: 0o644}
	dlFake.entries["/remote/tree"] = []fs.DirEntry{
		fakeDirEntry{name: "one.txt", mode: 0o644},
		fakeDirEntry{name: "sub", mode: fs.ModeDir | 0o755},
	}
	dlFake.entries["/remote/tree/sub"] = []fs.DirEntry{fakeDirEntry{name: "two.txt", mode: 0o644}}
	dlPanel.fs = dlFake
	dlPlan, err := a.planSFTPDownload(dlPanel, []string{"tree"})
	if err != nil {
		t.Fatal(err)
	}
	if len(dlPlan.tasks) != 2 || len(dlPlan.localDirs) != 2 {
		t.Fatalf("recursive download plan = %+v", dlPlan)
	}
	target := t.TempDir()
	chosenPlan, err := a.planSFTPDownloadTo(dlPanel, []string{"tree"}, target)
	if err != nil {
		t.Fatal(err)
	}
	if chosenPlan.localRoot != target || len(chosenPlan.tasks) != 2 {
		t.Fatalf("chosen-directory download plan = %+v", chosenPlan)
	}
	if got := chosenPlan.tasks[0].localPath; got != filepath.Join(target, "tree", "one.txt") {
		t.Fatalf("chosen-directory task local path = %q", got)
	}

	symlinkPanel := a.ensureFilePanel("h3")
	symlinkPanel.open = true
	symlinkPanel.path = "/remote"
	symlinkFake := newFakeRemoteFS()
	symlinkFake.infos["/remote/link"] = fakeFileInfo{name: "link", mode: fs.ModeSymlink | 0o777}
	symlinkPanel.fs = symlinkFake
	badPlan, err := a.planSFTPDownload(symlinkPanel, []string{"link"})
	if err == nil || len(badPlan.tasks) != 0 || len(badPlan.rejections) != 1 {
		t.Fatalf("remote symlink was not rejected: plan=%+v err=%v", badPlan, err)
	}
}

func TestFilePanelCloseAndHideLifecycle(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	fake := newFakeRemoteFS()
	p.fs = fake
	local := writeTempFileForSFTP(t, "payload")
	eng, err := transfer.New(filepath.Dir(local), fake)
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.NewTask(transfer.Request{
		ID: "queued", Direction: transfer.Upload,
		LocalPath: filepath.Base(local), RemotePath: "/remote/file",
	})
	if err != nil {
		t.Fatal(err)
	}
	queued := &fileTransfer{id: "queued", panelKey: "h1", panel: p, task: task, state: transfer.StatePending}
	a.fileTransfers = append(a.fileTransfers, queued)

	a.closeFilePanelCurrent()
	if p.open || a.filePanels["h1"] != p || p.fs == nil {
		t.Fatal("hiding the dock did not preserve panel state and SFTP connection")
	}
	a.closeFilePanel("h1")
	if !fake.closed || p.fs != nil || a.filePanels["h1"] != nil {
		t.Fatalf("closing panel did not release SFTP: closed=%v fs=%v", fake.closed, p.fs)
	}
	for _, item := range a.fileTransfers {
		if item.panelKey == "h1" {
			t.Fatalf("transfer remained attached after closing panel: %+v", item)
		}
	}
	if got := task.Snapshot().State; got != transfer.StateCanceled {
		t.Fatalf("queued transfer state after close = %s, want canceled", got)
	}
}

func TestFilePanelChmodAndDragDropIsolation(t *testing.T) {
	a := uiAppFixture(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/remote"
	p.pathEdit.Set(p.path)
	fake := newFakeRemoteFS()
	fake.infos["/remote/old.txt"] = fakeFileInfo{name: "old.txt", mode: 0o644}
	fake.chmod = func(path string, mode fs.FileMode) error {
		fake.chmods = append(fake.chmods, chmodCall{path: path, mode: mode})
		return nil
	}
	p.entries = []remoteEntry{{Name: "old.txt", Mode: 0o644}}
	p.fs = fake
	a.openFileDialog("properties", "old.txt")
	a.fileDialogName.Set("0755")
	a.submitFileDialog()
	if len(fake.chmods) != 1 || fake.chmods[0].path != "/remote/old.txt" || fake.chmods[0].mode != 0o755 {
		t.Fatalf("chmod calls = %+v", fake.chmods)
	}

	localFile := writeTempFileForSFTP(t, "drop")
	a.sftpLocalDir = filepath.Dir(localFile)
	a.dropFilePanelPaths("h1", []string{localFile})
	if len(a.fileTransfers) != 1 || a.fileTransfers[0].panel != p {
		t.Fatalf("drop did not upload to original panel: %+v", a.fileTransfers)
	}
	a.closeFilePanel("h1")
	a.dropFilePanelPaths("h1", []string{localFile})
	if len(a.fileTransfers) != 0 {
		t.Fatalf("drop after close created %d transfers", len(a.fileTransfers))
	}
}

func writeTempFileForSFTP(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type fakeRemoteFS struct {
	entries map[string][]fs.DirEntry
	infos   map[string]fs.FileInfo
	mkdirs  []string
	created []string
	renames [][2]string
	removes []string
	closed  bool
	chmod   func(string, fs.FileMode) error
	chmods  []chmodCall
}

type chmodCall struct {
	path string
	mode fs.FileMode
}

type fakeDirEntry struct {
	name string
	mode fs.FileMode
}

func (e fakeDirEntry) Name() string      { return e.name }
func (e fakeDirEntry) IsDir() bool       { return e.mode.IsDir() }
func (e fakeDirEntry) Type() fs.FileMode { return e.mode.Type() }
func (e fakeDirEntry) Info() (fs.FileInfo, error) {
	return fakeFileInfo{name: e.name, mode: e.mode}, nil
}

func newFakeRemoteFS() *fakeRemoteFS {
	return &fakeRemoteFS{entries: map[string][]fs.DirEntry{}, infos: map[string]fs.FileInfo{}}
}

func (f *fakeRemoteFS) Lstat(p string) (fs.FileInfo, error) {
	info, ok := f.infos[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return info, nil
}

func (f *fakeRemoteFS) Open(string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (f *fakeRemoteFS) Create(p string) (io.WriteCloser, error) {
	f.created = append(f.created, p)
	return fakeWriteCloser{}, nil
}

func (f *fakeRemoteFS) Rename(oldPath, newPath string) error {
	f.renames = append(f.renames, [2]string{oldPath, newPath})
	if info, ok := f.infos[oldPath]; ok {
		delete(f.infos, oldPath)
		if named, ok := info.(fakeFileInfo); ok {
			named.name = path.Base(newPath)
			f.infos[newPath] = named
		} else {
			f.infos[newPath] = info
		}
	}
	return nil
}

func (f *fakeRemoteFS) Remove(p string) error {
	f.removes = append(f.removes, p)
	delete(f.infos, p)
	return nil
}

func (f *fakeRemoteFS) Mkdir(p string, _ fs.FileMode) error {
	f.mkdirs = append(f.mkdirs, p)
	return nil
}

func (f *fakeRemoteFS) ReadDir(p string) ([]fs.DirEntry, error) {
	return append([]fs.DirEntry(nil), f.entries[p]...), nil
}

func (f *fakeRemoteFS) Close() error {
	f.closed = true
	return nil
}

func (f *fakeRemoteFS) Chmod(p string, mode fs.FileMode) error {
	if f.chmod != nil {
		return f.chmod(p, mode)
	}
	return nil
}

type fakeWriteCloser struct{}

func (fakeWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (fakeWriteCloser) Close() error                { return nil }

type fakeFileInfo struct {
	name string
	size int64
	mode fs.FileMode
	mod  time.Time
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return f.mod }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }
