package main

import (
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/florianibach/samba-admin-ui/internal/reconcile"
	"github.com/florianibach/samba-admin-ui/internal/samba"
	"github.com/florianibach/samba-admin-ui/internal/state"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static/*
var staticFS embed.FS

type View struct {
	Title string
	Data  any
}

type App struct {
	base      *template.Template
	smbConf   string
	shareRoot string
	store     *state.Store

	mu         sync.RWMutex // serialize mutations and keep reads clear of partial updates
	lastReload time.Time
}

func main() {
	addr := getenv("HTTP_ADDR", ":8080")
	smbConf := getenv("SMB_CONF", "/etc/samba/smb.conf")
	shareRoot := getenv("SHARE_ROOT", "/shares")
	passwordFile := os.Getenv("UI_ADMIN_PASSWORD_FILE")
	auth, err := adminAuth(getenv("UI_ADMIN_USER", "admin"), passwordFile)
	if err != nil {
		log.Fatal(err)
	}
	if passwordFile == "" {
		log.Print("admin UI authentication disabled; use a trusted network or authenticated proxy")
	}

	base := template.Must(template.New("").Funcs(template.FuncMap{
		"now": time.Now,
	}).ParseFS(templatesFS, "templates/layout.html"))

	app := &App{
		base:      base,
		smbConf:   smbConf,
		shareRoot: shareRoot,
	}

	dbPath := getenv("APP_DB", "/data/app.db")
	store, err := state.Open(dbPath)
	if err != nil {
		log.Fatal(err)
	}
	app.store = store

	if getenv("RECONCILE_ON_START", "true") == "true" {
		if _, err := reconcile.Apply(store); err != nil {
			log.Printf("reconcile failed: %v", err)
		}
	}

	assets, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("samba-admin-ui listening on %s", addr)
	server := &http.Server{Addr: addr, Handler: withHeaders(auth(app.routes(assets))), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func (a *App) routes(assets fs.FS) http.Handler {
	app := a
	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(assets))))

	mux.HandleFunc("GET /{$}", app.dashboard)
	mux.HandleFunc("/shares", app.shares)
	mux.HandleFunc("/shares/", app.shareDetail) // /shares/{name}
	mux.HandleFunc("/users", app.users)
	mux.HandleFunc("/groups", app.groups)
	mux.HandleFunc("/reload", app.reload)

	mux.HandleFunc("/users/create", app.userCreate)
	mux.HandleFunc("/users/password", app.userPassword)
	mux.HandleFunc("/users/enable", app.userEnable)
	mux.HandleFunc("/users/disable", app.userDisable)
	mux.HandleFunc("/users/delete", app.userDelete)

	mux.HandleFunc("/groups/create", app.groupsCreate)
	mux.HandleFunc("/groups/delete", app.groupsDelete)

	mux.HandleFunc("/users/groups", app.userGroups)          // GET (Form)
	mux.HandleFunc("/users/groups/save", app.userGroupsSave) // POST

	mux.HandleFunc("/shares/create", app.shareCreate)
	mux.HandleFunc("/shares/disable", app.shareDisable)
	mux.HandleFunc("/shares/enable", app.shareEnable)
	mux.HandleFunc("/shares/delete", app.shareDelete)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			if r.Method == http.MethodPost {
				a.mu.Lock()
				defer a.mu.Unlock()
			} else {
				a.mu.RLock()
				defer a.mu.RUnlock()
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func (a *App) dashboard(w http.ResponseWriter, r *http.Request) {
	type vm struct {
		Now        time.Time
		SmbConf    string
		ConfigOK   bool
		ConfigErr  string
		SmbdUp     bool
		SmbdErr    string
		LastReload *time.Time
	}

	ok, errStr := samba.TestparmOK(a.smbConf)
	smbdUp, smbdErr := samba.IsSmbdRunning()

	var lr *time.Time
	if !a.lastReload.IsZero() {
		t := a.lastReload
		lr = &t
	}

	a.render(w, "dashboard.html", "Dashboard", vm{
		Now:        time.Now(),
		SmbConf:    a.smbConf,
		ConfigOK:   ok,
		ConfigErr:  errStr,
		SmbdUp:     smbdUp,
		SmbdErr:    smbdErr,
		LastReload: lr,
	})
}

func (a *App) shares(w http.ResponseWriter, r *http.Request) {
	sections, raw, readErr := samba.ReadEffectiveConfig(a.smbConf)
	indexPath := getenv("UI_SHARES_INDEX", "/etc/samba/shares.d/ui/shares.conf")
	managed, managedErr := samba.ReadManagedSharesIndex(indexPath)
	if managedErr != nil {
		log.Printf("read managed share index: %v", managedErr)
		managed = map[string]samba.ManagedShareState{}
	}

	type shareRow struct {
		Name      string
		Path      string
		ReadOnly  string
		ManagedBy string
		PathOK    bool
		Perms     string

		Managed  bool
		Disabled bool
	}
	type vm struct {
		SmbConf string
		Error   string
		Raw     string
		Shares  []shareRow
	}

	if readErr != nil {
		a.render(w, "shares.html", "Shares", vm{SmbConf: a.smbConf, Error: readErr.Error()})
		return
	}

	var rows []shareRow
	for name, kv := range sections {
		if strings.EqualFold(name, "global") {
			continue
		}
		path := kv["path"]
		if path == "" {
			// Sometimes shares rely on defaults; still list them.
			path = "(not set)"
		}
		ro := kv["read only"]
		if ro == "" {
			ro = kv["readonly"]
		}
		if ro == "" {
			ro = "(unknown)"
		}

		pathOK, perms := samba.PathPerms(path)
		st, ok := managed[name]
		isManaged := ok
		isDisabled := ok && st.Disabled

		rows = append(rows, shareRow{
			Name:     name,
			Path:     path,
			ReadOnly: ro,
			PathOK:   pathOK,
			Perms:    perms,
			Managed:  isManaged,
			Disabled: isDisabled,
		})

	}

	sort.Slice(rows, func(i, j int) bool {
		// UI-managed shares first
		if rows[i].Managed != rows[j].Managed {
			return rows[i].Managed && !rows[j].Managed
		}
		// Within managed: enabled first, then disabled
		if rows[i].Disabled != rows[j].Disabled {
			return !rows[i].Disabled && rows[j].Disabled
		}
		// Finally: alphabetical by name (case-insensitive)
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})

	a.render(w, "shares.html", "Shares", vm{
		SmbConf: a.smbConf,
		Raw:     raw,
		Shares:  rows,
	})
}

func (a *App) shareDetail(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/shares/")
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}

	sections, _, err := samba.ReadEffectiveConfig(a.smbConf)
	type vm struct {
		Name     string
		SmbConf  string
		Error    string
		KV       map[string]string
		PathOK   bool
		Perms    string
		Resolved string
	}

	if err != nil {
		a.render(w, "share_detail.html", "Share "+name, vm{Name: name, SmbConf: a.smbConf, Error: err.Error()})
		return
	}

	kv, ok := sections[name]
	if !ok {
		a.render(w, "share_detail.html", "Share "+name, vm{Name: name, SmbConf: a.smbConf, Error: "share not found in effective config"})
		return
	}

	path := kv["path"]
	pathOK, perms := samba.PathPerms(path)

	resolved := path
	if strings.HasPrefix(path, a.shareRoot) {
		resolved = path
	} else if path != "" && filepath.IsAbs(path) {
		resolved = path
	}

	a.render(w, "share_detail.html", "Share "+name, vm{
		Name:     name,
		SmbConf:  a.smbConf,
		KV:       kv,
		PathOK:   pathOK,
		Perms:    perms,
		Resolved: resolved,
	})
}

func (a *App) users(w http.ResponseWriter, r *http.Request) {
	type userRow struct {
		Name        string
		LinuxExists bool
	}
	type vm struct {
		Error      string
		Users      []userRow
		LinuxUsers []samba.LinuxUserInfo
	}

	users, err := samba.ListSambaUsers()
	if err != nil {
		a.render(w, "users.html", "Users", vm{Error: err.Error()})
		return
	}

	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		rows = append(rows, userRow{
			Name:        u,
			LinuxExists: samba.LinuxUserExists(u),
		})
	}

	linuxUsers, err := samba.ListLinuxUsersHuman()
	if err != nil {
		linuxUsers = []samba.LinuxUserInfo{}
	}

	a.render(w, "users.html", "Users", vm{
		Users:      rows,
		LinuxUsers: linuxUsers,
	})
}

func (a *App) reload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if err := samba.ReloadConfig(); err != nil {
		http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	a.lastReload = time.Now()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) render(w http.ResponseWriter, pageFile string, title string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	// Clone base layout and parse exactly one page file which defines {{ define "content" }}
	tpl, err := a.base.Clone()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := tpl.ParseFS(templatesFS, "templates/"+pageFile); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if err := tpl.ExecuteTemplate(w, "layout.html", View{
		Title: title,
		Data:  data,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type CreateUserRequest struct {
	Name     string
	Password string
	UID      string
	GID      string
}

func (a *App) userCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if !samba.ValidAccountName(name) {
		http.Error(w, "invalid account name", 400)
		return
	}

	pass := r.FormValue("password")
	confirm := r.FormValue("confirm_password")
	if pass == "" || confirm == "" || strings.ContainsAny(pass, "\r\n\x00") {
		http.Error(w, "password required", 400)
		return
	}
	if pass != confirm {
		http.Error(w, "passwords do not match", 400)
		return
	}

	uid, err := parseOptionalInt(r.FormValue("uid"))
	if err != nil || (uid != nil && *uid < 1000) {
		http.Error(w, "invalid uid", 400)
		return
	}
	gid, err := parseOptionalInt(r.FormValue("gid"))
	if err != nil {
		http.Error(w, "invalid gid", 400)
		return
	}

	existing, err := samba.ListSambaUsers()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for _, account := range existing {
		if strings.EqualFold(name, account) {
			http.Error(w, "Samba user already exists", 409)
			return
		}
	}
	if err := a.createAccount(name, pass, uid, gid); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func parseOptionalInt(v string) (*int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return nil, errors.New("ID must be a positive integer")
	}
	return &n, nil
}

func (a *App) userPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	pw := r.FormValue("password")
	if name == "" || pw == "" || strings.ContainsAny(pw, "\r\n\x00") {
		http.Error(w, "name and password required", 400)
		return
	}

	if err := samba.SetSambaPassword(name, pw); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (a *App) userEnable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if err := samba.EnableSambaUser(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (a *App) userDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	name := (strings.TrimSpace(r.FormValue("name")))
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if err := samba.DisableSambaUser(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (a *App) userDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if err := samba.DeleteSambaUser(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

type ShareCreateForm struct {
	SmbConf     string
	SnippetDir  string
	Name        string
	Path        string
	ReadOnly    bool
	Browseable  bool
	ValidUsers  string
	Error       string
	IncludeGlob string
}

func (a *App) shareCreate(w http.ResponseWriter, r *http.Request) {
	sharesDir := getenv("UI_SHARES_DIR", "/etc/samba/shares.d/ui")
	indexPath := getenv("UI_SHARES_INDEX", "/etc/samba/shares.d/ui/shares.conf")

	if r.Method == http.MethodGet {
		a.render(w, "share_create.html", "Create Share", ShareCreateForm{
			SmbConf:    a.smbConf,
			SnippetDir: sharesDir,
			Browseable: true,
		})
		return
	}

	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/shares", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	form := ShareCreateForm{
		SmbConf:    a.smbConf,
		SnippetDir: sharesDir,
		Name:       strings.TrimSpace(r.FormValue("name")),
		Path:       strings.TrimSpace(r.FormValue("path")),
		ReadOnly:   r.FormValue("readOnly") == "on",
		Browseable: r.FormValue("browseable") == "on",
		ValidUsers: strings.TrimSpace(r.FormValue("validUsers")),
	}

	if err := samba.ApplyShareChange(a.smbConf, sharesDir, indexPath, form.Name, "create", samba.CreateShareOptions{
		Path:       form.Path,
		ReadOnly:   form.ReadOnly,
		Browseable: form.Browseable,
		ValidUsers: form.ValidUsers,
	}); err != nil {
		form.Error = err.Error()
		a.render(w, "share_create.html", "Create Share", form)
		return
	}

	a.lastReload = time.Now()

	http.Redirect(w, r, "/shares", http.StatusSeeOther)
}

func (a *App) shareDisable(w http.ResponseWriter, r *http.Request) {
	a.changeShare(w, r, "disable")
}

func (a *App) shareEnable(w http.ResponseWriter, r *http.Request) {
	a.changeShare(w, r, "enable")
}

func (a *App) shareDelete(w http.ResponseWriter, r *http.Request) {
	a.changeShare(w, r, "delete")
}

func (a *App) changeShare(w http.ResponseWriter, r *http.Request, action string) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/shares", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}

	sharesDir := getenv("UI_SHARES_DIR", "/etc/samba/shares.d/ui")
	indexPath := getenv("UI_SHARES_INDEX", "/etc/samba/shares.d/ui/shares.conf")

	if err := samba.ApplyShareChange(a.smbConf, sharesDir, indexPath, name, action, samba.CreateShareOptions{}); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.lastReload = time.Now()
	http.Redirect(w, r, "/shares", http.StatusSeeOther)
}

func (a *App) groups(w http.ResponseWriter, r *http.Request) {
	type groupRow struct {
		Name string

		ActualGID int

		Managed    bool
		DesiredGID *int
	}

	type vm struct {
		Error  string
		Groups []groupRow
	}

	linuxGroups, err := samba.ListLinuxGroups()
	if err != nil {
		a.render(w, "groups.html", "Groups", vm{Error: err.Error()})
		return
	}

	dbGroups, err := a.store.ListGroups()
	if err != nil {
		a.render(w, "groups.html", "Groups", vm{Error: err.Error()})
		return
	}

	// map for quick lookup
	dbByName := map[string]*int{}
	for _, g := range dbGroups {
		dbByName[g.Name] = g.GID
	}

	rows := make([]groupRow, 0, len(linuxGroups))
	for _, g := range linuxGroups {
		desired, managed := dbByName[g.Name]

		rows = append(rows, groupRow{
			Name:       g.Name,
			ActualGID:  g.GID,
			Managed:    managed,
			DesiredGID: desired,
		})
	}

	a.render(w, "groups.html", "Groups", vm{Groups: rows})
}

func (a *App) groupsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/groups", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if !samba.ValidAccountName(name) {
		http.Error(w, "invalid group name", 400)
		return
	}

	gid, err := parseOptionalInt(strings.TrimSpace(r.FormValue("gid")))
	if err != nil {
		http.Error(w, "invalid gid", 400)
		return
	}

	if _, exists, err := a.store.GetGroup(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	} else if exists {
		http.Error(w, "group already managed", 409)
		return
	}
	if err := a.createGroup(name, gid); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	http.Redirect(w, r, "/groups", http.StatusSeeOther)
}

func (a *App) groupsDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/groups", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, "/groups", http.StatusSeeOther)
		return
	}

	// 1) Nur managed groups löschen (optional, aber sinnvoll)
	grp, ok, err := a.store.GetGroup(name)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if !ok {
		// nichts zu tun
		http.Redirect(w, r, "/groups", http.StatusSeeOther)
		return
	}

	// 2) DB-Assignments blocken
	cnt, err := a.store.CountGroupAssignments(name)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if cnt > 0 {
		http.Error(w, "cannot delete group: users are still assigned in DB", 400)
		return
	}

	// 3) Linux-Delete nur versuchen, wenn Gruppe existiert
	if samba.LinuxGroupExists(name) {
		// Primärgruppe-Check (wenn wir die GID kennen)
		if grp.GID != nil {
			used, err := samba.IsPrimaryGroupGIDUsed(*grp.GID)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			if used {
				http.Error(w, "cannot delete group: it is the primary group of at least one Linux user", 400)
				return
			}
		}

		// groupdel
		if err := samba.DeleteLinuxGroup(name); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}

	// 4) Danach DB löschen
	if err := a.store.DeleteGroup(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	http.Redirect(w, r, "/groups", http.StatusSeeOther)
}

func (a *App) userGroups(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(r.URL.Query().Get("user"))
	if user == "" {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}

	type groupRow struct {
		Name     string
		Selected bool
	}

	type vm struct {
		Error  string
		User   string
		Groups []groupRow
	}

	// groups to show: DB groups (managed)
	groups, err := a.store.ListGroups()
	if err != nil {
		a.render(w, "user_groups.html", "User Groups", vm{Error: err.Error(), User: user})
		return
	}

	selected, err := a.store.ListUserGroups(user)
	if err != nil {
		a.render(w, "user_groups.html", "User Groups", vm{Error: err.Error(), User: user})
		return
	}
	selectedSet := map[string]bool{}
	for _, g := range selected {
		selectedSet[g] = true
	}

	rows := make([]groupRow, 0, len(groups))
	for _, g := range groups {
		rows = append(rows, groupRow{
			Name:     g.Name,
			Selected: selectedSet[g.Name],
		})
	}

	a.render(w, "user_groups.html", "User Groups", vm{
		User:   user,
		Groups: rows,
	})
}

func (a *App) userGroupsSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	user := strings.TrimSpace(r.FormValue("user"))
	if user == "" {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}

	// Selected managed groups from checkboxes
	selected := r.Form["groups"]

	// --- helpers ---
	uniqueSorted := func(set map[string]bool) []string {
		res := make([]string, 0, len(set))
		for k := range set {
			res = append(res, k)
		}
		sort.Slice(res, func(i, j int) bool {
			return strings.ToLower(res[i]) < strings.ToLower(res[j])
		})
		return res
	}

	// 1) Only a normal Linux user may be managed here.
	if !samba.ValidAccountName(user) || user == "nobody" {
		http.Error(w, "not a manageable Linux user", 400)
		return
	}
	if !samba.LinuxUserExists(user) {
		http.Error(w, "linux user does not exist", 400)
		return
	}

	// Capture Linux IDs for the transaction that registers this user if needed.
	uid, gid, err := samba.GetLinuxUserUIDGID(user)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if uid < 1000 {
		http.Error(w, "not a manageable Linux user", 400)
		return
	}

	// 2) Determine which groups are "managed" (all groups present in DB)
	dbGroups, err := a.store.ListGroups()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	managedSet := make(map[string]bool, len(dbGroups))
	for _, g := range dbGroups {
		managedSet[g.Name] = true
	}

	for _, g := range selected {
		if !managedSet[g] {
			http.Error(w, "invalid managed group selection: "+g, 400)
			return
		}
	}

	// 2b) Ensure selected groups exist on Linux (optionally with GID)
	// If you want to respect DB GID, do it here:
	dbByName := map[string]*int{}
	for _, g := range dbGroups {
		dbByName[g.Name] = g.GID
	}
	for _, g := range selected {
		if samba.LinuxGroupExists(g) {
			continue
		}
		// create with desired gid if known
		if err := samba.CreateLinuxGroup(g, dbByName[g]); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}

	// 2c) Read current linux groups for user (contains primary + supplementary in most distros)
	currentGroups, err := samba.GetUserGroups(user)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// 2d) Build new group set:
	// keep all NON-managed groups from current
	newSet := map[string]bool{}
	for _, g := range currentGroups {
		if !managedSet[g] {
			newSet[g] = true
		}
	}

	// add selected managed groups
	for _, g := range selected {
		newSet[g] = true
	}

	pg, err := samba.GetPrimaryGroupName(user)
	if err != nil || pg == "" {
		http.Error(w, "could not determine primary group", 500)
		return
	}
	delete(newSet, pg)
	previous := make([]string, 0, len(currentGroups))
	for _, group := range currentGroups {
		if group != pg {
			previous = append(previous, group)
		}
	}

	// 2e) Apply: set supplementary groups
	// NOTE: usermod -G sets supplementary groups. Primary group is not changed.
	newGroups := uniqueSorted(newSet)
	if err := persistAfter(
		func() error { return samba.SetUserSupplementaryGroups(user, newGroups) },
		func() error {
			return a.store.SaveUserGroups(state.User{Name: user, UID: &uid, GID: &gid}, newGroups, managedSet)
		},
		func() error { return samba.SetUserSupplementaryGroups(user, previous) },
	); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	http.Redirect(w, r, "/users", http.StatusSeeOther)
}
