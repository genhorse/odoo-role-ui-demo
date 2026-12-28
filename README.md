# odoo-role-ui-demo

A lightweight, role-based Go UI sidecar for **Odoo Community** (`account.move`).

Instead of rewriting Odoo Python/OWL modules for every customer tweak, this portal keeps Odoo's core and accounting engine untouched while moving day-to-day screen layouts and client-specific business rules into two plain, Git-tracked files:

- **`custom/roles.json`** — who sees what (tabs, columns, actions, and strict allowlist or fallback role).
- **`custom/rules.js`** — how things are calculated (date-versioned penalty rules, Excel bank statement tolerances) running inside a sandboxed `goja` JS runtime with a 150 ms timeout.

## Why This Architecture?

- **Odoo stays the source of truth:** Users sign in via `/web/session/authenticate`. No hardcoded admin API keys; Odoo enforces its own access rights and record rules.
- **No journal entry hacks:** All double-entry accounting (`account.move` / `account.move.line`), localization (e.g., P(S)BO, VAT/tax reporting), and posting stay inside Odoo.
- **Live config without rebuilds:** Edit `custom/roles.json` or `custom/rules.js` and refresh the browser (or `git pull` on prod). No Go rebuild, no container restart, no Odoo downtime.
- **Single static binary:** Built with `CGO_ENABLED=0` (~20–30 MB RAM), embedded templates and `i18n` (`EN | UA | ES`) via `go:embed`, native `.xlsx` import/export (`excelize/v2`), and modal-based printing.

## Key Features

- **Role-based screens (`custom/roles.json`):**
  - Example out of the box: `accountant` (full Account Desk: `Invoices`, `Excel Reconciliation`, `Export & Print`) vs. `manager` (read-only view without penalty column or print button).
  - Set `"default_role": ""` to turn `"users"` into a strict allowlist (deny by default even for valid Odoo users).
- **Date-versioned rules (`custom/rules.js`):**
  - Each invoice passes its `date` into `calcPenalty`, so 2026 invoices keep 2026 rates while invoices from `2027-01-01` automatically pick up updated rules and grace periods.
  - Displays the active rule tag (e.g., `2026 rules`) right next to the calculated penalty.
- **Excel reconciliation & export:**
  - Upload an `.xlsx` bank statement (or download `/sample.xlsx`) to match rows against open Odoo invoices using `matchBankLine` tolerance rules in `rules.js`.
  - Export the enriched invoice list (including calculated days late, penalty, payable, and rule label) to `/export.xlsx`.
- **Desktop-first Account Desk:**
  - Built for real accounting workflows on a desktop monitor with clean print popup modals (`@media print`).
  - Built-in `EN | UA | ES` switcher.

## Project Structure

```text
odoo-role-ui-demo/
├── docker-compose.yml
├── custom/
│   ├── roles.json          # Role definitions, tabs, columns, actions, user mapping
│   └── rules.js            # Sandboxed JS rules (date-versioned penalties, Excel matching)
└── portal/
    ├── Dockerfile
    ├── go.mod
    ├── main.go             # Static Go HTTP server, Odoo JSON-RPC auth, goja, excelize
    ├── locales/            # Embedded i18n (en.json, uk.json, es.json)
    └── templates/          # Embedded HTML templates (login.html, app.html, print.html)
```

## Quick Start

### 1. Configure your Odoo connection and files via environment variables (or `docker-compose.yml`):

| Variable | Default | Description |
| :--- | :--- | :--- |
| `ODOO_URL` | `http://web:8069` | Base URL of your Odoo instance |
| `ODOO_DB` | `odoo` | Odoo database name |
| `RULES_FILE` | `/custom/rules.js` | Path to mounted JS rules file |
| `ROLES_FILE` | `/custom/roles.json` | Path to mounted JSON roles file |
| `PORT` | `8098` | HTTP listen port |

### 2. Start the portal with Docker Compose:

```bash
docker compose up -d --build portal
```
### 3. Initialize Odoo database and demo data (first run only)

Because `docker-compose.yml` starts PostgreSQL with only the system `postgres` database, the `odoo` database must be created through Odoo's web UI first:

1. Open `http://localhost:8069` in your browser.
2. Create a database named **`odoo`** (check the **`Demo data`** box so sample invoices and partners are loaded).
3. In **Apps**, activate **Invoicing**.

### 4. Open `http://localhost:8098` and log in with any valid Odoo user.

### Testing Live Role & Rule Changes

- Open `custom/roles.json` and switch `"default_role"` between `"accountant"` and `"manager"`, then press **F5** in the browser—tabs, columns, and the Print action update immediately.
- Edit rates or `graceDays` in `custom/rules.js` and refresh—penalties recalculate on the fly without restarting the container.

## Deployment Notes (Dev / Staging / Prod)

This portal runs as a single static Go binary (`CGO_ENABLED=0`) alongside Odoo, using minimal RAM (~20–30 MB). It fits into standard Odoo Community deployments without changing Odoo's core or database schema:

- **Single VPS (multi-client Docker):** run one `portal` container per client inside the existing `docker-compose.yml`, routed by subdomain with its own mounted `/custom` folder (`roles.json`, `rules.js`).
- **Dedicated VPS per client:** keep `/custom` in the client's Git repo. Test rule and role changes on staging, then run `git pull` in production—no container rebuild or Odoo restart needed.

Need help adapting this architecture, mapping Odoo access groups, or planning a clean Dev → Prod rollout for your clients? Reach out via LinkedIn or email.

## License

MIT
