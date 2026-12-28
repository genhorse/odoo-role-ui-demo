package main

import (
    "bytes"
    "crypto/rand"
    "embed"
    "encoding/hex"
    "encoding/json"
    "fmt"
    "html/template"
    "io"
    "log"
    "net/http"
    "os"
    "strconv"
    "strings"
    "sync"
    "time"

    "github.com/dop251/goja"
    "github.com/xuri/excelize/v2"
)

//go:embed templates/*.html locales/*.json
var embedFS embed.FS

var (
    odooURL    = getEnv("ODOO_URL", "http://web:8069")
    odooDB     = getEnv("ODOO_DB", "odoo")
    rulesFile  = getEnv("RULES_FILE", "/custom/rules.js")
    rolesFile  = getEnv("ROLES_FILE", "/custom/roles.json")
    listenPort = getEnv("PORT", "8098")

    locales    = make(map[string]map[string]string)
    tmpl       *template.Template
    sessionsMu sync.RWMutex
    sessions   = make(map[string]*UserSession)
)

type UserSession struct {
    OdooSessionID string
    UID           int
    Name          string
    Login         string
    Role          string
}

type RoleConfig struct {
    Label   string   `json:"label"`
    Tabs    []string `json:"tabs"`
    Columns []string `json:"columns"`
    Actions []string `json:"actions"`
}

type RolesFileConfig struct {
    DefaultRole string                `json:"default_role"`
    Users       map[string]string     `json:"users"`
    Roles       map[string]RoleConfig `json:"roles"`
}

type Invoice struct {
    ID        int     `json:"id"`
    Name      string  `json:"name"`
    Partner   string  `json:"partner"`
    Date      string  `json:"date"`
    DueDate   string  `json:"due_date"`
    AmountTot float64 `json:"amount_total"`
    AmountDue float64 `json:"amount_due"`
    State     string  `json:"state"`
    DaysLate  int     `json:"days_late"`
    Penalty   float64 `json:"penalty"`
    Payable   float64 `json:"payable"`
    RuleLabel string  `json:"rule_label"`
}

type ReconcileRow struct {
    InvoiceNo string  `json:"invoice_no"`
    Partner   string  `json:"partner"`
    LineAmt   float64 `json:"line_amt"`
    OdooDue   float64 `json:"odoo_due"`
    Diff      float64 `json:"diff"`
    Status    string  `json:"status"`
}

func getEnv(k, fallback string) string {
    if v := os.Getenv(k); v != "" {
	return v
    }
    return fallback
}

func loadLocales() {
    for _, lang := range []string{"en", "uk", "es"} {
	data, err := embedFS.ReadFile("locales/" + lang + ".json")
	if err != nil {
	    log.Fatalf("load locale %s: %v", lang, err)
	}
	m := make(map[string]string)
	if err := json.Unmarshal(data, &m); err != nil {
	    log.Fatalf("parse locale %s: %v", lang, err)
	}
	locales[lang] = m
    }
}

func tr(lang, key string) string {
    if m, ok := locales[lang]; ok {
	if v, ok := m[key]; ok {
	    return v
	}
    }
    return locales["en"][key]
}

func hasItem(list []string, target string) bool {
    for _, item := range list {
	if item == target {
	    return true
	}
    }
    return false
}

// loadRoles reads custom/roles.json from disk on demand so edits apply without rebuilding Go.
func loadRoles() RolesFileConfig {
    fallback := RolesFileConfig{
	DefaultRole: "accountant",
	Users:       map[string]string{},
	Roles: map[string]RoleConfig{
	    "accountant": {
		Label:   "Account Desk",
		Tabs:    []string{"invoices", "import", "export"},
		Columns: []string{"name", "partner", "date", "due_date", "amount_total", "days_late", "penalty", "payable"},
		Actions: []string{"print"},
	    },
	},
    }

    raw, err := os.ReadFile(rolesFile)
    if err != nil {
	// If roles.json is missing, keep demo working with default full role.
	return fallback
    }
    var cfg RolesFileConfig
    if err := json.Unmarshal(raw, &cfg); err != nil {
	log.Printf("roles.json parse error: %v", err)
	return fallback
    }
    if cfg.Roles == nil {
	cfg.Roles = fallback.Roles
    }
    if cfg.Users == nil {
	cfg.Users = map[string]string{}
    }
    return cfg
}

// resolveRole returns (roleName, roleConfig, allowed).
// If default_role is empty, users map acts as a strict allowlist.
func resolveRole(login string) (string, RoleConfig, bool) {
    cfg := loadRoles()
    key := strings.ToLower(strings.TrimSpace(login))

    roleName := ""
    for u, r := range cfg.Users {
	if strings.ToLower(strings.TrimSpace(u)) == key {
	    roleName = r
	    break
	}
    }
    if roleName == "" {
	roleName = strings.TrimSpace(cfg.DefaultRole)
    }
    if roleName == "" {
	return "", RoleConfig{}, false
    }
    rc, ok := cfg.Roles[roleName]
    if !ok {
	return "", RoleConfig{}, false
    }
    return roleName, rc, true
}

func getLang(r *http.Request, w http.ResponseWriter) string {
    if q := r.URL.Query().Get("lang"); q == "en" || q == "uk" || q == "es" {
	http.SetCookie(w, &http.Cookie{Name: "lb_lang", Value: q, Path: "/"})
	return q
    }
    if c, err := r.Cookie("lb_lang"); err == nil {
	if c.Value == "en" || c.Value == "uk" || c.Value == "es" {
	    return c.Value
	}
    }
    return "en"
}

func newToken() string {
    b := make([]byte, 24)
    _, _ = rand.Read(b)
    return hex.EncodeToString(b)
}

func authenticateWithOdoo(login, password string) (*UserSession, error) {
    payload := map[string]any{
	"jsonrpc": "2.0",
	"method":  "call",
	"params": map[string]any{
	    "db":       odooDB,
	    "login":    login,
	    "password": password,
	},
	"id": 1,
    }
    body, _ := json.Marshal(payload)
    req, err := http.NewRequest("POST", odooURL+"/web/session/authenticate", bytes.NewReader(body))
    if err != nil {
	return nil, err
    }
    req.Header.Set("Content-Type", "application/json")
    resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
    if err != nil {
	return nil, err
    }
    defer resp.Body.Close()

    var rpcResp struct {
	Result struct {
	    UID  any    `json:"uid"`
	    Name string `json:"name"`
	} `json:"result"`
	Error any `json:"error"`
    }
    raw, _ := io.ReadAll(resp.Body)
    if err := json.Unmarshal(raw, &rpcResp); err != nil {
	return nil, err
    }
    uidFloat, ok := rpcResp.Result.UID.(float64)
    if !ok || uidFloat == 0 || rpcResp.Error != nil {
	return nil, fmt.Errorf("invalid credentials")
    }

    var sid string
    for _, c := range resp.Cookies() {
	if c.Name == "session_id" {
	    sid = c.Value
	    break
	}
    }
    return &UserSession{
	OdooSessionID: sid,
	UID:           int(uidFloat),
	Name:          rpcResp.Result.Name,
	Login:         login,
    }, nil
}

func fetchInvoices(odooSID string) ([]Invoice, error) {
    payload := map[string]any{
	"jsonrpc": "2.0",
	"method":  "call",
	"params": map[string]any{
	    "model":  "account.move",
	    "method": "search_read",
	    "args": []any{
		[]any{
		    []any{"move_type", "=", "out_invoice"},
		    []any{"state", "=", "posted"},
		},
	    },
	    "kwargs": map[string]any{
		"fields": []string{
		    "name", "partner_id", "invoice_date", "invoice_date_due",
		    "amount_total", "amount_residual", "state",
		},
		"order": "invoice_date desc",
		"limit": 50,
	    },
	},
	"id": 2,
    }
    body, _ := json.Marshal(payload)
    req, err := http.NewRequest("POST", odooURL+"/web/dataset/call_kw/account.move/search_read", bytes.NewReader(body))
    if err != nil {
	return nil, err
    }
    req.Header.Set("Content-Type", "application/json")
    req.AddCookie(&http.Cookie{Name: "session_id", Value: odooSID})

    resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
    if err != nil {
	return nil, err
    }
    defer resp.Body.Close()

    var rpcResp struct {
	Result []map[string]any `json:"result"`
	Error  any              `json:"error"`
    }
    if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
	return nil, err
    }
    if rpcResp.Error != nil {
	return nil, fmt.Errorf("odoo error fetching invoices")
    }

    today := time.Now().Truncate(24 * time.Hour)
    out := make([]Invoice, 0, len(rpcResp.Result))
    for _, r := range rpcResp.Result {
	inv := Invoice{
	    ID:        int(toFloat(r["id"])),
	    Name:      toStr(r["name"]),
	    Date:      toStr(r["invoice_date"]),
	    DueDate:   toStr(r["invoice_date_due"]),
	    AmountTot: toFloat(r["amount_total"]),
	    AmountDue: toFloat(r["amount_residual"]),
	    State:     toStr(r["state"]),
	}
	if pArr, ok := r["partner_id"].([]any); ok && len(pArr) >= 2 {
	    inv.Partner = toStr(pArr[1])
	}
	if inv.DueDate != "" {
	    if due, err := time.Parse("2006-01-02", inv.DueDate); err == nil {
		diff := int(today.Sub(due).Hours() / 24)
		if diff > 0 {
		    inv.DaysLate = diff
		}
	    }
	}
	applyPenaltyRule(&inv)
	out = append(out, inv)
    }
    return out, nil
}

func loadRuleVM() (*goja.Runtime, func()) {
    src, err := os.ReadFile(rulesFile)
    if err != nil {
	return nil, func() {}
    }
    vm := goja.New()
    timer := time.AfterFunc(150*time.Millisecond, func() {
	vm.Interrupt("rule timeout")
    })
    if _, err := vm.RunString(string(src)); err != nil {
	timer.Stop()
	log.Printf("rules.js error: %v", err)
	return nil, func() {}
    }
    return vm, func() { timer.Stop() }
}

func applyPenaltyRule(inv *Invoice) {
    inv.Penalty = 0
    inv.Payable = inv.AmountDue
    inv.RuleLabel = ""
    vm, stop := loadRuleVM()
    defer stop()
    if vm == nil {
	return
    }
    fn, ok := goja.AssertFunction(vm.Get("calcPenalty"))
    if !ok {
	return
    }
    // Pass invoice date so rules.js can select rules versioned by effective date.
    val, err := fn(goja.Undefined(), vm.ToValue(map[string]any{
	"date":       inv.Date,
	"days_late":  inv.DaysLate,
	"amount_due": inv.AmountDue,
    }))
    if err != nil {
	log.Printf("calcPenalty err: %v", err)
	return
    }
    obj := val.ToObject(vm)
    inv.Penalty = obj.Get("penalty").ToFloat()
    inv.Payable = obj.Get("total_with_penalty").ToFloat()
    if lbl := obj.Get("rule_label"); lbl != nil && !goja.IsUndefined(lbl) && !goja.IsNull(lbl) {
	inv.RuleLabel = lbl.String()
    }
}

func matchLineRule(lineAmt, due float64) (string, float64) {
    vm, stop := loadRuleVM()
    defer stop()
    if vm != nil {
	if fn, ok := goja.AssertFunction(vm.Get("matchBankLine")); ok {
	    if val, err := fn(goja.Undefined(), vm.ToValue(lineAmt), vm.ToValue(due)); err == nil {
		obj := val.ToObject(vm)
		return obj.Get("status").String(), obj.Get("diff").ToFloat()
	    }
	}
    }
    diff := lineAmt - due
    if diff >= -0.01 && diff <= 0.01 {
	return "exact", 0
    }
    return "partial", diff
}

func toStr(v any) string {
    if s, ok := v.(string); ok {
	return s
    }
    return ""
}

func toFloat(v any) float64 {
    if f, ok := v.(float64); ok {
	return f
    }
    return 0
}

func currentSession(r *http.Request) *UserSession {
    c, err := r.Cookie("lb_session")
    if err != nil {
	return nil
    }
    sessionsMu.RLock()
    defer sessionsMu.RUnlock()
    return sessions[c.Value]
}

func main() {
    loadLocales()
    tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"t":   tr,
	"has": hasItem,
	"f2": func(v float64) string {
	    return fmt.Sprintf("%.2f", v)
	},
    }).ParseFS(embedFS, "templates/*.html"))

    http.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
	lang := getLang(r, w)
	if r.Method == http.MethodGet {
	    _ = tmpl.ExecuteTemplate(w, "login.html", map[string]any{"Lang": lang})
	    return
	}
	_ = r.ParseForm()
	login := r.FormValue("login")
	sess, err := authenticateWithOdoo(login, r.FormValue("password"))
	if err != nil {
	    _ = tmpl.ExecuteTemplate(w, "login.html", map[string]any{
		"Lang":  lang,
		"Error": "Invalid Odoo login or password (DB: " + odooDB + ").",
	    })
	    return
	}
	roleName, _, allowed := resolveRole(login)
	if !allowed {
	    _ = tmpl.ExecuteTemplate(w, "login.html", map[string]any{
		"Lang":  lang,
		"Error": "User is not allowed in portal roles.json configuration.",
	    })
	    return
	}
	sess.Role = roleName

	token := newToken()
	sessionsMu.Lock()
	sessions[token] = sess
	sessionsMu.Unlock()
	http.SetCookie(w, &http.Cookie{
	    Name:     "lb_session",
	    Value:    token,
	    Path:     "/",
	    HttpOnly: true,
	    SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
    })

    http.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("lb_session"); err == nil {
	    sessionsMu.Lock()
	    delete(sessions, c.Value)
	    sessionsMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "lb_session", Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
    })

    http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if sess == nil {
	    http.Redirect(w, r, "/login", http.StatusSeeOther)
	    return
	}
	roleName, roleCfg, allowed := resolveRole(sess.Login)
	if !allowed {
	    http.Error(w, "Forbidden: role not assigned in roles.json", http.StatusForbidden)
	    return
	}
	sess.Role = roleName

	lang := getLang(r, w)
	invs, err := fetchInvoices(sess.OdooSessionID)
	if err != nil {
	    log.Printf("fetchInvoices error: %v", err)
	}
	_ = tmpl.ExecuteTemplate(w, "app.html", map[string]any{
	    "Lang":     lang,
	    "User":     sess,
	    "Role":     roleCfg,
	    "RoleName": roleName,
	    "Invoices": invs,
	    "Tab":      "invoices",
	})
    })

    http.HandleFunc("/export.xlsx", func(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if sess == nil {
	    http.Redirect(w, r, "/login", http.StatusSeeOther)
	    return
	}
	_, roleCfg, allowed := resolveRole(sess.Login)
	if !allowed || !hasItem(roleCfg.Tabs, "export") {
	    http.Error(w, "Forbidden for current role", http.StatusForbidden)
	    return
	}

	invs, _ := fetchInvoices(sess.OdooSessionID)
	f := excelize.NewFile()
	sheet := "Invoices"
	f.SetSheetName("Sheet1", sheet)
	headers := []string{"InvoiceNo", "Customer", "Date", "DueDate", "Total", "AmountDue", "DaysLate", "Penalty", "Payable", "Rule"}
	for i, h := range headers {
	    cell, _ := excelize.CoordinatesToCellName(i+1, 1)
	    _ = f.SetCellValue(sheet, cell, h)
	}
	for idx, inv := range invs {
	    row := idx + 2
	    _ = f.SetCellValue(sheet, fmt.Sprintf("A%d", row), inv.Name)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("B%d", row), inv.Partner)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("C%d", row), inv.Date)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("D%d", row), inv.DueDate)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("E%d", row), inv.AmountTot)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("F%d", row), inv.AmountDue)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("G%d", row), inv.DaysLate)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("H%d", row), inv.Penalty)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("I%d", row), inv.Payable)
	    _ = f.SetCellValue(sheet, fmt.Sprintf("J%d", row), inv.RuleLabel)
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="odoo_invoices_export.xlsx"`)
	_ = f.Write(w)
    })

    http.HandleFunc("/sample.xlsx", func(w http.ResponseWriter, r *http.Request) {
	f := excelize.NewFile()
	sheet := "BankStatement"
	f.SetSheetName("Sheet1", sheet)
	_ = f.SetCellValue(sheet, "A1", "InvoiceNo")
	_ = f.SetCellValue(sheet, "B1", "Amount")
	// Realistic test rows matching the 9 Odoo demo invoices
	rows := [][]any{
	    {"INV/2026/00008", 750.00},
	    {"INV/2026/00002", 47800.00},
	    {"INV/2026/00005", 1000.00},
	    {"INV/2026/99999", 500.00},
	}
	for i, rw := range rows {
	    _ = f.SetCellValue(sheet, fmt.Sprintf("A%d", i+2), rw[0])
	    _ = f.SetCellValue(sheet, fmt.Sprintf("B%d", i+2), rw[1])
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="sample_bank_statement.xlsx"`)
	_ = f.Write(w)
    })

    http.HandleFunc("/import", func(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if sess == nil {
	    http.Redirect(w, r, "/login", http.StatusSeeOther)
	    return
	}
	roleName, roleCfg, allowed := resolveRole(sess.Login)
	if !allowed || !hasItem(roleCfg.Tabs, "import") {
	    http.Error(w, "Forbidden for current role", http.StatusForbidden)
	    return
	}
	sess.Role = roleName

	lang := getLang(r, w)
	invs, _ := fetchInvoices(sess.OdooSessionID)
	byNum := make(map[string]Invoice)
	for _, inv := range invs {
	    byNum[strings.TrimSpace(inv.Name)] = inv
	}

	var results []ReconcileRow
	if r.Method == http.MethodPost {
	    file, _, err := r.FormFile("xlsx")
	    if err == nil {
		defer file.Close()
		xf, err := excelize.OpenReader(file)
		if err == nil {
		    defer xf.Close()
		    sheet := xf.GetSheetName(0)
		    rows, _ := xf.GetRows(sheet)
		    for i, rw := range rows {
			if i == 0 || len(rw) < 2 {
			    continue
			}
			no := strings.TrimSpace(rw[0])
			amt, _ := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(rw[1]), ",", ""), 64)
			if inv, ok := byNum[no]; ok {
			    status, diff := matchLineRule(amt, inv.AmountDue)
			    results = append(results, ReconcileRow{
				InvoiceNo: no,
				Partner:   inv.Partner,
				LineAmt:   amt,
				OdooDue:   inv.AmountDue,
				Diff:      diff,
				Status:    status,
			    })
			} else {
			    results = append(results, ReconcileRow{
				InvoiceNo: no,
				Partner:   "—",
				LineAmt:   amt,
				OdooDue:   0,
				Diff:      amt,
				Status:    "not_found",
			    })
			}
		    }
		}
	    }
	}

	_ = tmpl.ExecuteTemplate(w, "app.html", map[string]any{
	    "Lang":      lang,
	    "User":      sess,
	    "Role":      roleCfg,
	    "RoleName":  roleName,
	    "Invoices":  invs,
	    "Reconcile": results,
	    "Tab":       "import",
	})
    })

    http.HandleFunc("/print/", func(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if sess == nil {
	    http.Redirect(w, r, "/login", http.StatusSeeOther)
	    return
	}
	_, roleCfg, allowed := resolveRole(sess.Login)
	if !allowed || !hasItem(roleCfg.Actions, "print") {
	    http.Error(w, "Forbidden for current role", http.StatusForbidden)
	    return
	}

	lang := getLang(r, w)
	idStr := strings.TrimPrefix(r.URL.Path, "/print/")
	id, _ := strconv.Atoi(idStr)
	invs, _ := fetchInvoices(sess.OdooSessionID)
	var found *Invoice
	for i := range invs {
	    if invs[i].ID == id {
		found = &invs[i]
		break
	    }
	}
	if found == nil {
	    http.NotFound(w, r)
	    return
	}
	_ = tmpl.ExecuteTemplate(w, "print.html", map[string]any{
	    "Lang": lang,
	    "Inv":  found,
	})
    })

    log.Printf("portal listening on :%s (ODOO_URL=%s, ODOO_DB=%s, RULES_FILE=%s, ROLES_FILE=%s)",
	listenPort, odooURL, odooDB, rulesFile, rolesFile)
    log.Fatal(http.ListenAndServe(":"+listenPort, nil))
}