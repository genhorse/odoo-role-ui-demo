# Stop Rewriting Odoo Modules for Every Customer Screen: A Role-Based Go Sidecar

If you integrate or maintain **Odoo Community** for B2B clients, you know the pattern.

The core accounting works fine. Journal entries (`account.move` / `account.move.line`), taxes, and localization stay untouched inside Odoo. Then a client asks for "just a small tweak":

- "Give our manager a simple read-only invoice screen without the penalty column or print button."
- "Change the overdue penalty rate starting January 1, 2027, without touching 2026 invoices."
- "Let our accountant upload a quick Excel bank statement and see tolerance matches."

Doing this as a custom Python + OWL module inside Odoo means more maintenance debt, stricter upgrade coupling, and restarting Odoo workers whenever a business rule changes.

So I built a small open-source demo to show a cleaner boundary: **`odoo-role-ui-demo`**.

GitHub repository: https://github.com/genhorse/odoo-role-ui-demo

---

## The Idea: Keep Odoo as the Source of Truth, Move UI & Rules Outside

The portal is a single static Go binary (`CGO_ENABLED=0`, ~20–30 MB RAM) that sits next to Odoo inside Docker Compose. It does **not** alter Odoo's database schema, core code, or double-entry accounting.

Instead, it splits responsibilities cleanly:

1. **Odoo handles accounting and auth.** Users sign in with their regular Odoo credentials via `/web/session/authenticate`. There are no hardcoded admin API keys—Odoo enforces its own access rights and record rules.
2. **`custom/roles.json` controls who sees what.** Tabs, table columns, and actions (`print`) are defined in a plain JSON file.
3. **`custom/rules.js` controls how numbers are calculated.** Overdue penalty logic and Excel bank-statement matching tolerances live in a JavaScript file executed inside a sandboxed `goja` runtime with a 150 ms timeout.

![Account Desk full view](docs/account-desk.png)

*Full Account Desk view for the `accountant` role: all three tabs, penalty calculation with active rule tag (`2026 rules`), and modal print action.*

![Manager read-only view](docs/manager-view.png)

*Restricted `manager` view driven by the exact same binary and Odoo data—just a different entry in `custom/roles.json`.*

---

## Live Config Without Rebuilds or Restarts

In most Odoo deployments, changing a column or a penalty formula requires a module upgrade and a restart. Here, both `custom/roles.json` and `custom/rules.js` are read from disk on demand.

- **Two roles out of the box:** `accountant` sees `Invoices`, `Excel Reconciliation`, and `Export & Print`. `manager` sees only `Invoices` with reduced columns and no `Print` button.
- **Strict allowlist mode:** If you set `"default_role": ""` in `roles.json`, the `"users"` map becomes an allowlist—even a valid Odoo user cannot open the portal unless explicitly listed.
- **Date-versioned rules:** The Go backend passes each invoice's `date` into `calcPenalty` inside `rules.js`. That way, 2026 invoices keep 2026 rates while invoices dated `2027-01-01` or later automatically pick up updated rates and grace periods.

```javascript
const RULES_BY_DATE = [
  {
    from: "2027-01-01",
    label: "2027 rules",
    dailyPenaltyRate: 0.008,
    maxPenaltyRate: 0.20,
    graceDays: 3
  },
  {
    from: "2026-01-01",
    label: "2026 rules",
    dailyPenaltyRate: 0.005,
    maxPenaltyRate: 0.15,
    graceDays: 0
  }
];
```

In production, you test changes on staging, run `git pull` on the client's server, and press F5 in the browser. No Go rebuild, no container restart, no Odoo downtime.

---

## Desktop-First, Because Accountants Don't Reconcile on Phones

I intentionally left the HTML templates simple and desktop-first. Accountants reconcile bank statements and review overdue receivables on a proper monitor, not a smartphone screen. Mobile-friendly layouts make sense for warehouse scanners or delivery drivers—when a real project needs a custom UI or brand styling, any frontend developer can skin these same endpoints without touching the Go backend or Odoo.

The demo also includes:
- Native `.xlsx` bank statement reconciliation and export (`excelize/v2`).
- Clean modal-based invoice printing (`@media print`).
- Embedded `EN | UA | ES` localization via `go:embed`.

---

## How It Fits Into Real B2B Odoo Deployments

Odoo Community integrators usually run one of two setups:

- **Single VPS (multi-client Docker):** run one tiny `portal` container per client inside the existing `docker-compose.yml`, routed by subdomain with its own mounted `/custom` folder.
- **Dedicated VPS per client:** keep `/custom` inside the client's Git repo and roll out rule or role changes from staging to production with a simple `git pull`.

Either way, Odoo's accounting engine, localization (P(S)BO, VAT/tax reporting), and upgrades stay much cleaner.

---

## Try It Yourself

Clone the repo and run it next to an Odoo Community instance:

- **GitHub:** https://github.com/genhorse/odoo-role-ui-demo
- **Companion demo (local-LLM NL-to-SQL for Odoo):** check my profile for `lockbox-nl2sql-odoo-demo`.

If you are an Odoo integrator looking to keep custom client UIs and rules outside Odoo's core, or want help planning a clean Dev → Staging → Prod rollout, feel free to reach out on LinkedIn or by email.
